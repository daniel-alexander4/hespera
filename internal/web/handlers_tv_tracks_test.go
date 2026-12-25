package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/video"
)

const tracksUA = "Mozilla/5.0 Chrome/120 Safari/537"

// seedEpisode adds a TV file with probe, matched to series (an extra when extra).
func seedEpisode(t *testing.T, db *sql.DB, series string, extra bool, streams ...video.ProbeStream) int64 {
	t.Helper()
	probe := video.ProbeResult{
		Format:  video.ProbeFormat{Duration: "120.0"},
		Streams: append([]video.ProbeStream{{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720}}, streams...),
	}
	id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
	if extra {
		if _, err := db.Exec("UPDATE tv_series_files SET is_extra=1 WHERE id=?", id); err != nil {
			t.Fatalf("mark extra: %v", err)
		}
	}
	status := "matched"
	if series == "" {
		status = "unmatched"
	}
	if _, err := db.Exec(`INSERT INTO tv_series_identities(file_id,status,provider,series_id,season_number,episode_numbers_csv)
VALUES(?,?,'tmdb',?,1,'1')`, id, status, series); err != nil {
		t.Fatalf("insert identity: %v", err)
	}
	return id
}

func postChoice(t *testing.T, h *Handler, form url.Values) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/tv/track-choice", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)
	return rr.Code
}

func pick(t *testing.T, h *Handler, file int64, kind string, ord int) {
	t.Helper()
	if code := postChoice(t, h, url.Values{"file": {strconv.FormatInt(file, 10)}, "kind": {kind}, "ord": {strconv.Itoa(ord)}}); code != http.StatusNoContent {
		t.Fatalf("pick %s %d on file %d: status %d, want 204", kind, ord, file, code)
	}
}

func prefRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM tv_series_track_prefs").Scan(&n); err != nil {
		t.Fatalf("count prefs: %v", err)
	}
	return n
}

func aud(lang, title string, def bool) video.ProbeStream {
	return video.ProbeStream{CodecType: "audio", CodecName: "aac", Language: lang, Title: title, IsDefault: def}
}

func txt(lang, title string, def bool) video.ProbeStream {
	return video.ProbeStream{CodecType: "subtitle", CodecName: "subrip", Language: lang, Title: title, IsDefault: def}
}

func pgs(lang, title string) video.ProbeStream {
	return video.ProbeStream{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle", Language: lang, Title: title}
}

// A pick on one episode is what the next episode of the show starts with, found
// by language and track name even when the tracks are in another order; another
// show and a pinned request are untouched.
func TestTVTrackChoiceCarriesToNextEpisode(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true), aud("jpn", "", false), txt("eng", "", true), txt("eng", "SDH", false))
	ep2 := seedEpisode(t, db, "100", false, aud("jpn", "", false), aud("eng", "", true), txt("spa", "", false), txt("eng", "SDH", false), txt("eng", "", true))
	other := seedEpisode(t, db, "200", false, aud("jpn", "", false), aud("eng", "", true), txt("eng", "SDH", false), txt("eng", "", true))

	pick(t, h, ep1, "audio", 2) // Japanese
	pick(t, h, ep1, "sub", 2)   // English SDH

	r := getSession(t, h, ep2, tracksUA, "")
	if r.AppliedAudio != 1 || r.AppliedAudioFrom != "show" {
		t.Errorf("ep2 audio = %d from %q, want 1 (jpn) from show", r.AppliedAudio, r.AppliedAudioFrom)
	}
	if r.AppliedSubtitle != 2 || r.AppliedSubtitleFrom != "show" {
		t.Errorf("ep2 subtitle = %d from %q, want 2 (eng SDH, not the default plain eng) from show", r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}

	r = getSession(t, h, other, tracksUA, "")
	if r.AppliedAudio != 2 || r.AppliedAudioFrom != "file" || r.AppliedSubtitle != 0 || r.AppliedSubtitleFrom != "file" {
		t.Errorf("other show = audio %d from %q, sub %d from %q; want its own default (2, file) and no subtitles",
			r.AppliedAudio, r.AppliedAudioFrom, r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}

	r = getSession(t, h, ep2, tracksUA, "&aud=2&sub=-1")
	if r.AppliedAudio != 2 || r.AppliedSubtitle != 0 || r.AppliedAudioFrom != "request" || r.AppliedSubtitleFrom != "request" {
		t.Errorf("pinned = audio %d from %q, sub %d from %q; want the request's (2, 0)",
			r.AppliedAudio, r.AppliedAudioFrom, r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}

	// Saving subtitles left the audio half alone, and a later audio pick leaves
	// the subtitles.
	pick(t, h, ep1, "audio", 1)
	r = getSession(t, h, ep2, tracksUA, "")
	if r.AppliedAudio != 2 || r.AppliedSubtitle != 2 {
		t.Errorf("after an audio-only pick = audio %d, sub %d; want 2 (eng) and still 2 (SDH)", r.AppliedAudio, r.AppliedSubtitle)
	}
}

// A saved untitled track takes the untitled one, not a titled one in the same
// language that the file marks default.
func TestTVTrackChoiceUntitledStaysUntitled(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "", false), txt("eng", "SDH", true))
	ep2 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "SDH", true), txt("eng", "", false))
	ep3 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "Forced", false), txt("eng", "Full", true))
	pick(t, h, ep1, "sub", 1)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("subtitle = %d, want 2 (the untitled eng)", r.AppliedSubtitle)
	}
	// No track of that name: the language's default track, not its first.
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("no name match: subtitle = %d, want 2 (the default eng)", r.AppliedSubtitle)
	}
}

// A track named differently by another release is found by its kind: a saved
// "SDH" takes "English (SDH)" over the default "English (forced)", and a saved
// plain track takes the plain one over SDH and forced.
func TestTVTrackChoiceMatchesKindAcrossReleases(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "GalaxyTV", true), txt("eng", "SDH", false))
	ep2 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "English (forced)", true), txt("eng", "English (SDH)", false), txt("eng", "English", false))
	pick(t, h, ep1, "sub", 2)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("saved SDH: subtitle = %d, want 2 (English (SDH))", r.AppliedSubtitle)
	}
	pick(t, h, ep1, "sub", 1)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 3 {
		t.Errorf("saved plain: subtitle = %d, want 3 (English, not forced or SDH)", r.AppliedSubtitle)
	}
	// The exact name beats another track of the same kind.
	ep3 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "", true), txt("eng", "GalaxyTV", false))
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("exact name: subtitle = %d, want 2 (GalaxyTV over the untitled plain track)", r.AppliedSubtitle)
	}
	// No track of the saved kind: the language's default, not its first.
	pick(t, h, ep1, "sub", 2) // SDH
	ep4 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "Forced", false), txt("eng", "English", true))
	if r := getSession(t, h, ep4, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("no kind match: subtitle = %d, want 2 (the default eng)", r.AppliedSubtitle)
	}
}

// A regional variety or script named differently by another release is found
// too (49 of plex's 90 show+language groups that name one differ between
// episodes): a saved "Latin American" takes "Spanish (Latin America)" over the
// default "Spanish (Spain)". The kind still comes first: a plain Latin American
// pick takes the plain one, not the Latin American SDH.
func TestTVTrackChoiceMatchesVariantAcrossReleases(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("spa", "", true), txt("spa", "European Spanish", true), txt("spa", "Latin American", false))
	ep2 := seedEpisode(t, db, "100", false, aud("spa", "", true), txt("spa", "Spanish (Spain)", true), txt("spa", "Spanish (Latin America)", false))
	ep3 := seedEpisode(t, db, "100", false, aud("spa", "", true), txt("spa", "Spanish (Latin America) (SDH)", false), txt("spa", "Spanish (Spain)", true), txt("spa", "Español (Latinoamérica)", false))
	pick(t, h, ep1, "sub", 2)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("saved Latin American: subtitle = %d, want 2 (Spanish (Latin America))", r.AppliedSubtitle)
	}
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 3 {
		t.Errorf("saved Latin American: subtitle = %d, want 3 (plain Latin American, not its SDH or Spain)", r.AppliedSubtitle)
	}
	pick(t, h, ep1, "sub", 1)
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("saved European: subtitle = %d, want 2 (Spanish (Spain))", r.AppliedSubtitle)
	}
}

func TestTrackVariant(t *testing.T) {
	for title, want := range map[string]string{
		"": "", "Spanish": "", "English (SDH)": "", "Portuguese": "",
		"Latin American": "latam", "Español (Latinoamérica)": "latam", "Spanish (Latin America) (SDH)": "latam",
		"European Spanish": "europe", "Spanish (Spain)": "europe", "Español (España)": "europe", "Castilian": "europe",
		"Portuguese (Portugal)": "europe", "French (France)": "europe", "Français (France)": "europe",
		"Brazilian": "brazil", "Português (Brasil)": "brazil",
		"French (Canada)": "canada", "French Canadian": "canada", "Français (Canada)": "canada",
		"Cantonese": "yue", "Cantonese (Traditional)": "yue",
		"Chinese (Traditional)": "trad", "Mandarin (Traditional)": "trad", "Simplified": "simp", "Chinese Simplified": "simp",
	} {
		if got := trackVariant(title); got != want {
			t.Errorf("trackVariant(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestTrackKind(t *testing.T) {
	for title, want := range map[string]string{
		"": "", "English": "", "GalaxyTV - small excellence!": "", "Picc": "",
		"SDH": "sdh", "English (SDH)": "sdh", "English CC": "sdh", "Hearing Impaired": "sdh",
		"English (forced)": "forced", "Forced": "forced", "Director's Commentary": "commentary",
	} {
		if got := trackKind(title); got != want {
			t.Errorf("trackKind(%q) = %q, want %q", title, got, want)
		}
	}
}

// Off for the show beats the subtitles-on setting, which applies until then.
func TestTVTrackChoiceOffBeatsSubtitlesOnSetting(t *testing.T) {
	h, db := newTestHandler(t)
	for k, v := range map[string]string{"subtitles_default_on": "1", "default_subtitle_lang": "en"} {
		if _, err := db.Exec("INSERT INTO app_settings(key,value) VALUES(?,?)", k, v); err != nil {
			t.Fatalf("seed setting: %v", err)
		}
	}
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "", false))
	ep2 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("eng", "", false))
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 1 || r.AppliedSubtitleFrom != "settings" {
		t.Fatalf("before a pick: subtitle %d from %q, want 1 from settings", r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}
	pick(t, h, ep1, "sub", 0)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 0 || r.AppliedSubtitleFrom != "show" || r.SubtitleURL != "" {
		t.Errorf("after Off: subtitle %d from %q url %q, want 0 from show", r.AppliedSubtitle, r.AppliedSubtitleFrom, r.SubtitleURL)
	}
}

// An untagged track is found by position, and only on an untagged track.
func TestTVTrackChoiceUntaggedByPosition(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("", "", true), txt("", "", false), txt("", "", false))
	ep2 := seedEpisode(t, db, "100", false, aud("", "", true), txt("", "", false), txt("", "", false))
	ep3 := seedEpisode(t, db, "100", false, aud("", "", true), txt("", "", false), txt("fre", "", false))
	pick(t, h, ep1, "sub", 2)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("untagged: subtitle %d, want 2", r.AppliedSubtitle)
	}
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 0 {
		t.Errorf("tagged at that position: subtitle %d, want 0 (no match)", r.AppliedSubtitle)
	}
}

// A picture subtitle saved for the show gives way to a text track in the same
// language; with no text track it is used.
func TestTVTrackChoiceTextBeatsPicture(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true), pgs("eng", ""))
	ep2 := seedEpisode(t, db, "100", false, aud("eng", "", true), pgs("eng", ""), txt("eng", "", false))
	ep3 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("spa", "", false), pgs("eng", ""))
	pick(t, h, ep1, "sub", 1)
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("with a text track: subtitle %d, want 2 (subrip)", r.AppliedSubtitle)
	}
	if r := getSession(t, h, ep3, tracksUA, ""); r.AppliedSubtitle != 2 {
		t.Errorf("picture only: subtitle %d, want 2 (pgs)", r.AppliedSubtitle)
	}
}

// A downloaded subtitle saves its language; the next episode turns on its own
// text track in that language.
func TestTVTrackChoiceDownloadedSubtitle(t *testing.T) {
	h, db := newTestHandler(t)
	ep1 := seedEpisode(t, db, "100", false, aud("eng", "", true))
	ep2 := seedEpisode(t, db, "100", false, aud("eng", "", true), txt("spa", "", false), txt("eng", "", false))
	if code := postChoice(t, h, url.Values{"file": {strconv.FormatInt(ep1, 10)}, "kind": {"sub"}, "external": {"1"}, "lang": {"en"}}); code != http.StatusNoContent {
		t.Fatalf("external save: %d", code)
	}
	if r := getSession(t, h, ep2, tracksUA, ""); r.AppliedSubtitle != 2 || r.AppliedSubtitleFrom != "show" {
		t.Errorf("subtitle %d from %q, want 2 from show", r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}
}

// Extras and unmatched files save nothing; bad requests are refused, and a
// same-origin post saves where a cross-origin one is refused.
func TestTVTrackChoiceRefusals(t *testing.T) {
	h, db := newTestHandler(t)
	ep := seedEpisode(t, db, "100", false, aud("eng", "", true), aud("jpn", "", false))
	extra := seedEpisode(t, db, "100", true, aud("eng", "", true), aud("jpn", "", false))
	loose := seedEpisode(t, db, "", false, aud("eng", "", true), aud("jpn", "", false))

	pick(t, h, extra, "audio", 2)
	pick(t, h, loose, "audio", 2)
	if n := prefRows(t, db); n != 0 {
		t.Fatalf("extra/unmatched saved %d rows, want 0", n)
	}

	id := strconv.FormatInt(ep, 10)
	for name, tc := range map[string]struct {
		form url.Values
		want int
	}{
		"no such track": {url.Values{"file": {id}, "kind": {"audio"}, "ord": {"3"}}, http.StatusBadRequest},
		"audio ord 0":   {url.Values{"file": {id}, "kind": {"audio"}, "ord": {"0"}}, http.StatusBadRequest},
		"bad kind":      {url.Values{"file": {id}, "kind": {"video"}, "ord": {"1"}}, http.StatusBadRequest},
		"bad lang":      {url.Values{"file": {id}, "kind": {"sub"}, "external": {"1"}, "lang": {"<x>"}}, http.StatusBadRequest},
		"unknown file":  {url.Values{"file": {"99999"}, "kind": {"audio"}, "ord": {"1"}}, http.StatusNotFound},
		"bad file":      {url.Values{"file": {"x"}, "kind": {"audio"}, "ord": {"1"}}, http.StatusBadRequest},
	} {
		if code := postChoice(t, h, tc.form); code != tc.want {
			t.Errorf("%s: status %d, want %d", name, code, tc.want)
		}
	}

	get := httptest.NewRecorder()
	h.Router().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/tv/track-choice?file="+id+"&kind=audio&ord=2", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d, want 405", get.Code)
	}

	form := url.Values{"file": {id}, "kind": {"audio"}, "ord": {"2"}}
	cross := httptest.NewRequest(http.MethodPost, "/tv/track-choice", strings.NewReader(form.Encode()))
	cross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cross.Header.Set("Origin", "https://evil.example")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, cross)
	if rr.Code != http.StatusForbidden || prefRows(t, db) != 0 {
		t.Errorf("cross-origin: status %d, rows %d; want 403 and nothing saved", rr.Code, prefRows(t, db))
	}
	pick(t, h, ep, "audio", 2)
	if n := prefRows(t, db); n != 1 {
		t.Errorf("same-origin pick saved %d rows, want 1", n)
	}
	// The show now has a choice; its extra still starts from its own default.
	if r := getSession(t, h, extra, tracksUA, ""); r.AppliedAudio != 0 || r.AppliedAudioFrom != "file" {
		t.Errorf("extra = audio %d from %q, want its own default (0, file)", r.AppliedAudio, r.AppliedAudioFrom)
	}
}
