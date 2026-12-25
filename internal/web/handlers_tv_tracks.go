package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"hespera/internal/playback"
	"hespera/internal/video"
)

// Per-show audio and subtitle choice (v0.87.5, Dan 2026-12-24: "subtitles and
// audio settings should persist for a show once set"). A pick in the TV player
// is saved for the file's series (POST /tv/track-choice); when a later episode
// starts with no track pinned, tvPlaybackSession applies it before the Settings
// defaults. Kept on the server so every device agrees and a kiosk browser that
// forgets its storage still gets it. Extras and files with no matched series
// neither save nor apply.

// showTrackChoice is one tv_series_track_prefs row.
type showTrackChoice struct {
	AudioLang, AudioTitle string
	AudioOrd              int
	SubState              string // "" never chosen, "on", "off"
	SubLang, SubTitle     string
	SubOrd                int
	SubText               bool
}

// loadShowTrackChoice returns the saved choice of the series fileID belongs to.
// false when the file has no matched series, is an extra, or nothing is saved.
func (h *Handler) loadShowTrackChoice(ctx context.Context, fileID int64) (showTrackChoice, bool) {
	var c showTrackChoice
	var text int
	err := h.db.QueryRowContext(ctx, `
SELECT p.audio_lang, p.audio_title, p.audio_ord, p.sub_state, p.sub_lang, p.sub_title, p.sub_ord, p.sub_text
FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
JOIN tv_series_track_prefs p ON p.series_id = i.series_id
WHERE i.file_id = ? AND i.status = 'matched' AND i.series_id != '' AND f.is_extra = 0`, fileID,
	).Scan(&c.AudioLang, &c.AudioTitle, &c.AudioOrd, &c.SubState, &c.SubLang, &c.SubTitle, &c.SubOrd, &text)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Debug("tv track choice: lookup failed", "file", fileID, "err", err)
		}
		return showTrackChoice{}, false
	}
	c.SubText = text == 1
	return c, true
}

// audioTrack is the 1-based audio ordinal the saved choice picks in p, 0 = none.
func (c showTrackChoice) audioTrack(p *video.ProbeResult) int {
	if c.AudioOrd <= 0 {
		return 0
	}
	return chosenTrack(p, "audio", c.AudioLang, c.AudioTitle, c.AudioOrd, anyStream)
}

func anyStream(video.ProbeStream) bool { return true }

// subTrack is the 1-based subtitle ordinal a saved "on" picks in p, 0 = none. A
// text track wins over a picture track in the same language: a picture track
// is burned in, which costs a transcode.
func (c showTrackChoice) subTrack(p *video.ProbeResult) int {
	if c.SubState != "on" {
		return 0
	}
	isText := func(s video.ProbeStream) bool { return playback.IsTextSubtitle(s.CodecName) }
	if n := chosenTrack(p, "subtitle", c.SubLang, c.SubTitle, c.SubOrd, isText); n > 0 {
		return n
	}
	return chosenTrack(p, "subtitle", c.SubLang, c.SubTitle, c.SubOrd, anyStream)
}

// chosenTrack finds the saved track among p's streams of codecType that keep
// admits: the same language and track name first (so English SDH stays SDH
// beside a plain English track, and a saved untitled track takes the untitled
// one), then the same language, kind and variant of track, then the same kind
// (trackKind, trackVariant: one release names it "SDH", the next "English
// (SDH)"; one says "Latin American", the next "Spanish (Latin America)" —
// measured on plex 2026-12-24, the names differ between episodes in 91 of 175
// show+language groups with two or more tracks, and in 49 of the 90 groups
// that name a region or a script), then the same language (its
// disposition-default first). A track saved with no language tag is matched
// by position, and only to an untagged track.
func chosenTrack(p *video.ProbeResult, codecType, lang, title string, ord int, keep func(video.ProbeStream) bool) int {
	if p == nil {
		return 0
	}
	kind, variant := trackKind(title), trackVariant(title)
	byVariant, byKind, byLang, byDefault, idx := 0, 0, 0, 0, 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, codecType) {
			continue
		}
		idx++
		if !keep(s) {
			continue
		}
		if lang == "" {
			if idx == ord && s.Language == "" {
				return idx
			}
			continue
		}
		if !langsMatch(lang, s.Language) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(s.Title), strings.TrimSpace(title)) {
			return idx
		}
		if trackKind(s.Title) == kind {
			if byVariant == 0 && trackVariant(s.Title) == variant {
				byVariant = idx
			}
			if byKind == 0 {
				byKind = idx
			}
		}
		if byLang == 0 {
			byLang = idx
		}
		if s.IsDefault && byDefault == 0 {
			byDefault = idx
		}
	}
	if byVariant > 0 {
		return byVariant
	}
	if byKind > 0 {
		return byKind
	}
	if byDefault > 0 {
		return byDefault
	}
	return byLang
}

// trackKind reads what kind of track a name says it is, ignoring the rest of
// the name (language, release group): "forced" (only foreign-language lines),
// "sdh" (for the deaf and hard of hearing, closed captions), "commentary", or ""
// for a plain track.
func trackKind(title string) string {
	t := strings.ToLower(title)
	switch {
	case strings.Contains(t, "forced"):
		return "forced"
	case strings.Contains(t, "sdh") || strings.Contains(t, "hearing") || ccWord.MatchString(t):
		return "sdh"
	case strings.Contains(t, "commentary"):
		return "commentary"
	}
	return ""
}

var ccWord = regexp.MustCompile(`\bcc\b`)

// trackVariant reads which regional variety or script a name says a track is,
// within its language: "europe" (Spain, Portugal, France), "latam", "brazil",
// "canada", "yue" (Cantonese), "trad" or "simp" (Chinese script), or "" when
// the name says none. Only ever compared between tracks of one language, so
// "European" means European Spanish beside Spanish tracks and European
// Portuguese beside Portuguese ones. Cantonese is read before the script: a
// Cantonese track stays Cantonese whether or not its name adds the script.
func trackVariant(title string) string {
	t := strings.ToLower(title)
	for _, v := range trackVariants {
		for _, w := range v.words {
			if strings.Contains(t, w) {
				return v.name
			}
		}
	}
	return ""
}

var trackVariants = []struct {
	name  string
	words []string
}{
	{"latam", []string{"latin"}},
	{"brazil", []string{"brazil", "brasil"}},
	{"canada", []string{"canad", "québec", "quebec"}},
	{"europe", []string{"europe", "spain", "españa", "castil", "portugal", "france"}},
	{"yue", []string{"cantonese"}},
	{"trad", []string{"traditional"}},
	{"simp", []string{"simplified"}},
}

// nthStream returns the ord-th (1-based) stream of codecType.
func nthStream(p *video.ProbeResult, codecType string, ord int) (video.ProbeStream, bool) {
	idx := 0
	for _, s := range p.Streams {
		if !strings.EqualFold(s.CodecType, codecType) {
			continue
		}
		idx++
		if idx == ord {
			return s, true
		}
	}
	return video.ProbeStream{}, false
}

// tvTrackChoice saves a pick for the file's series. Form: file, kind
// (audio|sub), ord (the 1-based track; for sub, 0 = Off), or for a subtitle
// downloaded from OpenSubtitles kind=sub&external=1&lang=<code>. The language
// and track name come from the file's own probe, never from the request.
// 204 when saved or when the file has nothing to save it under (an extra, no
// matched series). POST only; csrfGuard refuses another site's form.
func (h *Handler) tvTrackChoice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("file")), 10, 64)
	if err != nil || fileID <= 0 {
		http.Error(w, "invalid file id", http.StatusBadRequest)
		return
	}
	var streamJSON, status, seriesID string
	var isExtra int
	err = h.db.QueryRowContext(r.Context(), `
SELECT COALESCE(f.stream_info_json,'{}'), f.is_extra, COALESCE(i.status,''), COALESCE(i.series_id,'')
FROM tv_series_files f LEFT JOIN tv_series_identities i ON i.file_id = f.id
WHERE f.id = ?`, fileID).Scan(&streamJSON, &isExtra, &status, &seriesID)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return
	}
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(streamJSON), &probe)

	kind := r.FormValue("kind")
	ord := atoiDefault(r.FormValue("ord"), -1)
	var set string
	var args []any
	switch {
	case kind == "audio":
		s, ok := nthStream(&probe, "audio", ord)
		if !ok {
			http.Error(w, "no such audio track", http.StatusBadRequest)
			return
		}
		set = "audio_lang=excluded.audio_lang, audio_title=excluded.audio_title, audio_ord=excluded.audio_ord"
		args = []any{s.Language, strings.TrimSpace(s.Title), ord, "", "", "", 0, 0}
	case kind == "sub" && r.FormValue("external") == "1":
		lang := sanitizeLangSetting(r.FormValue("lang"))
		if lang == "" {
			http.Error(w, "invalid language", http.StatusBadRequest)
			return
		}
		set = subChoiceSet
		args = []any{"", "", 0, "on", lang, "", 0, 1}
	case kind == "sub" && ord == 0:
		set = subChoiceSet
		args = []any{"", "", 0, "off", "", "", 0, 0}
	case kind == "sub":
		s, ok := nthStream(&probe, "subtitle", ord)
		if !ok {
			http.Error(w, "no such subtitle track", http.StatusBadRequest)
			return
		}
		text := 0
		if playback.IsTextSubtitle(s.CodecName) {
			text = 1
		}
		set = subChoiceSet
		args = []any{"", "", 0, "on", s.Language, strings.TrimSpace(s.Title), ord, text}
	default:
		http.Error(w, "kind must be audio or sub", http.StatusBadRequest)
		return
	}
	if isExtra == 1 || status != "matched" || seriesID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_, err = h.db.ExecContext(r.Context(), `
INSERT INTO tv_series_track_prefs(series_id, audio_lang, audio_title, audio_ord, sub_state, sub_lang, sub_title, sub_ord, sub_text)
VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(series_id) DO UPDATE SET `+set+`, updated_at=datetime('now')`, append([]any{seriesID}, args...)...)
	if err != nil {
		slog.Warn("tv track choice: save failed", "series", seriesID, "err", err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	slog.Debug("tv track choice saved", "series", seriesID, "kind", kind, "ord", ord)
	w.WriteHeader(http.StatusNoContent)
}

const subChoiceSet = "sub_state=excluded.sub_state, sub_lang=excluded.sub_lang, sub_title=excluded.sub_title, sub_ord=excluded.sub_ord, sub_text=excluded.sub_text"
