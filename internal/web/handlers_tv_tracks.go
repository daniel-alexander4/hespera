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

// Per-show and per-film audio and subtitle choice (v0.87.5 shows, v0.88.6
// films; Dan 2026-12-24: "subtitles and audio settings should persist for a
// show once set"). A pick in the TV player is saved for the file's series
// (POST /tv/track-choice), one in the movie player for the film's file (POST
// /movie/track-choice); when the next episode, or the film again, starts with no
// track pinned, the playback session applies it before the Settings defaults
// (pickTracks). Kept on the server so every device agrees and a kiosk browser
// that forgets its storage still gets it. TV extras and files with no matched
// series neither save nor apply.

// trackChoice is one saved choice: a tv_series_track_prefs row (a show's) or a
// movie_track_prefs row (a film's).
type trackChoice struct {
	AudioLang, AudioTitle string
	AudioOrd              int
	SubState              string // "" never chosen, "on", "off"
	SubLang, SubTitle     string
	SubOrd                int
	SubText               bool
}

// loadShowTrackChoice returns the saved choice of the series fileID belongs to.
// false when the file has no matched series, is an extra, or nothing is saved.
func (h *Handler) loadShowTrackChoice(ctx context.Context, fileID int64) (trackChoice, bool) {
	return scanTrackChoice(h.db.QueryRowContext(ctx, `
SELECT p.audio_lang, p.audio_title, p.audio_ord, p.sub_state, p.sub_lang, p.sub_title, p.sub_ord, p.sub_text
FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
JOIN tv_series_track_prefs p ON p.series_id = i.series_id
WHERE i.file_id = ? AND i.status = 'matched' AND i.series_id != '' AND f.is_extra = 0`, fileID), "tv", fileID)
}

// loadFilmTrackChoice returns the choice saved for the movie file fileID, one
// primary-key read.
func (h *Handler) loadFilmTrackChoice(ctx context.Context, fileID int64) (trackChoice, bool) {
	return scanTrackChoice(h.db.QueryRowContext(ctx, `
SELECT audio_lang, audio_title, audio_ord, sub_state, sub_lang, sub_title, sub_ord, sub_text
FROM movie_track_prefs WHERE file_id = ?`, fileID), "movie", fileID)
}

func scanTrackChoice(row *sql.Row, what string, fileID int64) (trackChoice, bool) {
	var c trackChoice
	var text int
	if err := row.Scan(&c.AudioLang, &c.AudioTitle, &c.AudioOrd, &c.SubState, &c.SubLang, &c.SubTitle, &c.SubOrd, &text); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Debug("track choice: lookup failed", "media", what, "file", fileID, "err", err)
		}
		return trackChoice{}, false
	}
	c.SubText = text == 1
	return c, true
}

// trackPick is what a playback session plays: the 1-based audio and subtitle
// ordinals (0 = none), whether the subtitle is the subtitles-on default (which
// must never cost a transcode), and where each came from for
// applied_audio_from / applied_subtitle_from: request, the saved choice's
// source (show or film), settings, or file.
type trackPick struct {
	aud, sub         int
	autoSub          bool
	audFrom, subFrom string
}

// pickTracks resolves the tracks of a playback session from the request's aud
// and sub (subOff = the client's explicit Off, sent as sub=-1). An unpinned track takes the
// saved choice first (load, called only when a track is unpinned, so a pinned
// start costs no lookup), then the Settings defaults; unpinned audio with
// neither takes the file's disposition default when that is not the first
// track, so the decision (FromProbe→pickStream) and the served track
// (audioMap→0:a:(N-1)) agree. Shared by the TV and movie sessions.
func (h *Handler) pickTracks(ctx context.Context, probe *video.ProbeResult, aud, sub int, subOff bool, saved string, load func() (trackChoice, bool)) trackPick {
	t := trackPick{aud: aud, sub: sub, audFrom: "request", subFrom: "request"}
	subUnpinned := sub == 0 && !subOff
	var choice trackChoice
	if t.aud == 0 || subUnpinned {
		choice, _ = load()
	}
	if t.aud == 0 {
		t.audFrom = "file"
		if n := choice.audioTrack(probe); n > 0 {
			t.aud, t.audFrom = n, saved
		} else if n := preferredAudioOrdinal(probe, h.effectiveDefaultAudioLang(ctx)); n > 0 {
			t.aud, t.audFrom = n, "settings"
		} else if n := defaultAudioOrdinal(probe); n > 1 {
			t.aud = n
		}
	}
	// Subtitles: the saved on (its track) or off, else the subtitles-on default
	// auto-enables a text subtitle.
	if subUnpinned {
		t.subFrom = "file"
		if choice.SubState == "off" {
			t.subFrom = saved
		} else if n := choice.subTrack(probe); n > 0 {
			t.sub, t.subFrom = n, saved
		} else if h.effectiveSubtitlesDefaultOn(ctx) {
			if n := preferredTextSubOrdinal(probe, h.effectiveDefaultSubtitleLang(ctx)); n > 0 {
				t.sub, t.subFrom, t.autoSub = n, "settings", true
			}
		}
	}
	return t
}

// audioTrack is the 1-based audio ordinal the saved choice picks in p, 0 = none.
func (c trackChoice) audioTrack(p *video.ProbeResult) int {
	if c.AudioOrd <= 0 {
		return 0
	}
	return chosenTrack(p, "audio", c.AudioLang, c.AudioTitle, c.AudioOrd, anyStream)
}

func anyStream(video.ProbeStream) bool { return true }

// subTrack is the 1-based subtitle ordinal a saved "on" picks in p, 0 = none. A
// text track wins over a picture track in the same language: a picture track
// is burned in, which costs a transcode.
func (c trackChoice) subTrack(p *video.ProbeResult) int {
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
	fileID, ok := trackChoiceFile(w, r)
	if !ok {
		return
	}
	var streamJSON, status, seriesID string
	var isExtra int
	err := h.db.QueryRowContext(r.Context(), `
SELECT COALESCE(f.stream_info_json,'{}'), f.is_extra, COALESCE(i.status,''), COALESCE(i.series_id,'')
FROM tv_series_files f LEFT JOIN tv_series_identities i ON i.file_id = f.id
WHERE f.id = ?`, fileID).Scan(&streamJSON, &isExtra, &status, &seriesID)
	if !trackChoiceFound(w, r, err) {
		return
	}
	set, args, ok := choiceFromForm(w, r, streamJSON, true)
	if !ok {
		return
	}
	if isExtra == 1 || status != "matched" || seriesID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.saveTrackChoice(w, r, "tv_series_track_prefs", "series_id", seriesID, set, args)
}

// movieTrackChoice saves a pick for the film's file: the same form as
// tvTrackChoice, less external (films have no downloaded subtitles).
func (h *Handler) movieTrackChoice(w http.ResponseWriter, r *http.Request) {
	fileID, ok := trackChoiceFile(w, r)
	if !ok {
		return
	}
	var streamJSON string
	err := h.db.QueryRowContext(r.Context(),
		`SELECT COALESCE(stream_info_json,'{}') FROM movie_files WHERE id = ?`, fileID).Scan(&streamJSON)
	if !trackChoiceFound(w, r, err) {
		return
	}
	set, args, ok := choiceFromForm(w, r, streamJSON, false)
	if !ok {
		return
	}
	h.saveTrackChoice(w, r, "movie_track_prefs", "file_id", fileID, set, args)
}

// trackChoiceFile checks the method and reads the file id; false = refused.
func trackChoiceFile(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return 0, false
	}
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("file")), 10, 64)
	if err != nil || fileID <= 0 {
		http.Error(w, "invalid file id", http.StatusBadRequest)
		return 0, false
	}
	return fileID, true
}

func trackChoiceFound(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return false
	}
	if err != nil {
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return false
	}
	return true
}

// choiceFromForm reads the pick against the file's stored probe: the columns it
// sets (an audio pick leaves the subtitle half alone and the reverse) and the
// eight column values. false = refused with 400.
func choiceFromForm(w http.ResponseWriter, r *http.Request, streamJSON string, external bool) (string, []any, bool) {
	var probe video.ProbeResult
	_ = json.Unmarshal([]byte(streamJSON), &probe)
	kind := r.FormValue("kind")
	ord := atoiDefault(r.FormValue("ord"), -1)
	refuse := func(msg string) (string, []any, bool) {
		http.Error(w, msg, http.StatusBadRequest)
		return "", nil, false
	}
	switch {
	case kind == "audio":
		s, ok := nthStream(&probe, "audio", ord)
		if !ok {
			return refuse("no such audio track")
		}
		return "audio_lang=excluded.audio_lang, audio_title=excluded.audio_title, audio_ord=excluded.audio_ord",
			[]any{s.Language, strings.TrimSpace(s.Title), ord, "", "", "", 0, 0}, true
	case kind == "sub" && r.FormValue("external") == "1":
		if !external {
			return refuse("no downloaded subtitles here")
		}
		lang := sanitizeLangSetting(r.FormValue("lang"))
		if lang == "" {
			return refuse("invalid language")
		}
		return subChoiceSet, []any{"", "", 0, "on", lang, "", 0, 1}, true
	case kind == "sub" && ord == 0:
		return subChoiceSet, []any{"", "", 0, "off", "", "", 0, 0}, true
	case kind == "sub":
		s, ok := nthStream(&probe, "subtitle", ord)
		if !ok {
			return refuse("no such subtitle track")
		}
		text := 0
		if playback.IsTextSubtitle(s.CodecName) {
			text = 1
		}
		return subChoiceSet, []any{"", "", 0, "on", s.Language, strings.TrimSpace(s.Title), ord, text}, true
	}
	return refuse("kind must be audio or sub")
}

const subChoiceSet = "sub_state=excluded.sub_state, sub_lang=excluded.sub_lang, sub_title=excluded.sub_title, sub_ord=excluded.sub_ord, sub_text=excluded.sub_text"

// saveTrackChoice upserts the pick under key in table (the two prefs tables,
// fixed strings from the handlers above, never the request).
func (h *Handler) saveTrackChoice(w http.ResponseWriter, r *http.Request, table, keyCol string, key any, set string, args []any) {
	_, err := h.db.ExecContext(r.Context(), `
INSERT INTO `+table+`(`+keyCol+`, audio_lang, audio_title, audio_ord, sub_state, sub_lang, sub_title, sub_ord, sub_text)
VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(`+keyCol+`) DO UPDATE SET `+set+`, updated_at=datetime('now')`, append([]any{key}, args...)...)
	if err != nil {
		slog.Warn("track choice: save failed", "table", table, "key", key, "err", err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	slog.Debug("track choice saved", "table", table, "key", key, "kind", r.FormValue("kind"), "ord", r.FormValue("ord"))
	w.WriteHeader(http.StatusNoContent)
}
