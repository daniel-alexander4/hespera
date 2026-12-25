package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/video"
)

// seedProbedFilm adds a movie file with a probe of streams.
func seedProbedFilm(t *testing.T, db *sql.DB, name string, streams ...video.ProbeStream) int64 {
	t.Helper()
	probe := video.ProbeResult{
		Format:  video.ProbeFormat{Duration: "5400.0"},
		Streams: append([]video.ProbeStream{{CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080}}, streams...),
	}
	b, err := json.Marshal(probe)
	if err != nil {
		t.Fatalf("marshal probe: %v", err)
	}
	var lib int64
	if err := db.QueryRow("SELECT id FROM libraries WHERE type='movies'").Scan(&lib); err != nil {
		res, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Movies','movies','/m')")
		if err != nil {
			t.Fatalf("insert library: %v", err)
		}
		lib, _ = res.LastInsertId()
	}
	res, err := db.Exec("INSERT INTO movie_files(library_id,abs_path,container,file_size_bytes,stream_info_json) VALUES(?,?,'mp4',?,?)",
		lib, "/m/"+name+".mp4", 100<<20, string(b))
	if err != nil {
		t.Fatalf("insert movie file: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func postFilmChoice(t *testing.T, h *Handler, form url.Values) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/movie/track-choice", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)
	return rr.Code
}

func pickFilm(t *testing.T, h *Handler, file int64, kind string, ord int) {
	t.Helper()
	if code := postFilmChoice(t, h, url.Values{"file": {strconv.FormatInt(file, 10)}, "kind": {kind}, "ord": {strconv.Itoa(ord)}}); code != http.StatusNoContent {
		t.Fatalf("pick %s %d on film %d: status %d, want 204", kind, ord, file, code)
	}
}

func getFilmSession(t *testing.T, h *Handler, fileID int64, query string) playbackSessionResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/movie/playback-session?file="+strconv.FormatInt(fileID, 10)+query, nil)
	req.Header.Set("User-Agent", tracksUA)
	rr := httptest.NewRecorder()
	h.moviePlaybackSession(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rr.Code, rr.Body.String())
	}
	var resp playbackSessionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

// A pick in the movie player is what the film starts with next time, before
// the Settings defaults; another film and a pinned request are untouched, a
// saved Off beats subtitles-on, and an audio pick leaves the subtitle half.
func TestMovieTrackChoiceCarriesToNextStart(t *testing.T) {
	h, db := newTestHandler(t)
	for k, v := range map[string]string{"subtitles_default_on": "1", "default_subtitle_lang": "en", "default_audio_lang": "en"} {
		if _, err := db.Exec("INSERT INTO app_settings(key,value) VALUES(?,?)", k, v); err != nil {
			t.Fatalf("seed setting: %v", err)
		}
	}
	film := seedProbedFilm(t, db, "Film", aud("eng", "", true), aud("jpn", "", false), txt("eng", "", true), txt("eng", "SDH", false))
	other := seedProbedFilm(t, db, "Other", aud("eng", "", true), aud("jpn", "", false), txt("eng", "", true), txt("eng", "SDH", false))

	if r := getFilmSession(t, h, film, ""); r.AppliedAudio != 1 || r.AppliedAudioFrom != "settings" || r.AppliedSubtitle != 1 || r.AppliedSubtitleFrom != "settings" {
		t.Fatalf("before a pick = audio %d from %q, sub %d from %q; want 1 and 1 from settings",
			r.AppliedAudio, r.AppliedAudioFrom, r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}
	pickFilm(t, h, film, "audio", 2) // Japanese
	pickFilm(t, h, film, "sub", 2)   // English SDH
	r := getFilmSession(t, h, film, "")
	if r.AppliedAudio != 2 || r.AppliedAudioFrom != "film" {
		t.Errorf("audio = %d from %q, want 2 (jpn) from film", r.AppliedAudio, r.AppliedAudioFrom)
	}
	if r.AppliedSubtitle != 2 || r.AppliedSubtitleFrom != "film" {
		t.Errorf("subtitle = %d from %q, want 2 (SDH) from film", r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}
	if r := getFilmSession(t, h, other, ""); r.AppliedAudio != 1 || r.AppliedAudioFrom != "settings" || r.AppliedSubtitle != 1 {
		t.Errorf("other film = audio %d from %q, sub %d; want its settings (1, 1)", r.AppliedAudio, r.AppliedAudioFrom, r.AppliedSubtitle)
	}
	if r := getFilmSession(t, h, film, "&aud=1&sub=-1"); r.AppliedAudio != 1 || r.AppliedSubtitle != 0 || r.AppliedAudioFrom != "request" || r.AppliedSubtitleFrom != "request" {
		t.Errorf("pinned = audio %d from %q, sub %d from %q; want the request's (1, 0)",
			r.AppliedAudio, r.AppliedAudioFrom, r.AppliedSubtitle, r.AppliedSubtitleFrom)
	}

	pickFilm(t, h, film, "sub", 0)
	r = getFilmSession(t, h, film, "")
	if r.AppliedSubtitle != 0 || r.AppliedSubtitleFrom != "film" || r.SubtitleURL != "" {
		t.Errorf("after Off = sub %d from %q url %q; want 0 from film over subtitles-on", r.AppliedSubtitle, r.AppliedSubtitleFrom, r.SubtitleURL)
	}
	if r.AppliedAudio != 2 {
		t.Errorf("after a subtitle-only pick = audio %d, want still 2 (jpn)", r.AppliedAudio)
	}

	// The choice goes with its file.
	if _, err := db.Exec("DELETE FROM movie_files WHERE id=?", film); err != nil {
		t.Fatalf("delete film: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM movie_track_prefs WHERE file_id=?", film).Scan(&n); err != nil || n != 0 {
		t.Errorf("deleted film's choice rows = %d (err %v), want 0", n, err)
	}
}

// Bad film picks are refused; a downloaded-subtitle pick has no meaning for a
// film; nothing is saved by a refusal or a cross-site post.
func TestMovieTrackChoiceRefusals(t *testing.T) {
	h, db := newTestHandler(t)
	film := seedProbedFilm(t, db, "Film", aud("eng", "", true), aud("jpn", "", false))
	id := strconv.FormatInt(film, 10)
	for name, tc := range map[string]struct {
		form url.Values
		want int
	}{
		"no such track": {url.Values{"file": {id}, "kind": {"audio"}, "ord": {"3"}}, http.StatusBadRequest},
		"bad kind":      {url.Values{"file": {id}, "kind": {"video"}, "ord": {"1"}}, http.StatusBadRequest},
		"external":      {url.Values{"file": {id}, "kind": {"sub"}, "external": {"1"}, "lang": {"en"}}, http.StatusBadRequest},
		"unknown file":  {url.Values{"file": {"99999"}, "kind": {"audio"}, "ord": {"1"}}, http.StatusNotFound},
		"bad file":      {url.Values{"file": {"x"}, "kind": {"audio"}, "ord": {"1"}}, http.StatusBadRequest},
	} {
		if code := postFilmChoice(t, h, tc.form); code != tc.want {
			t.Errorf("%s: status %d, want %d", name, code, tc.want)
		}
	}
	get := httptest.NewRecorder()
	h.Router().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/movie/track-choice?file="+id+"&kind=audio&ord=2", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d, want 405", get.Code)
	}
	form := url.Values{"file": {id}, "kind": {"audio"}, "ord": {"2"}}
	cross := httptest.NewRequest(http.MethodPost, "/movie/track-choice", strings.NewReader(form.Encode()))
	cross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cross.Header.Set("Origin", "http://evil.example")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, cross)
	if rr.Code != http.StatusForbidden {
		t.Errorf("cross-site: status %d, want 403", rr.Code)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM movie_track_prefs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("refusals saved %d rows (err %v), want 0", n, err)
	}
	pickFilm(t, h, film, "audio", 2) // the paired positive: a good same-site pick saves
	if err := db.QueryRow("SELECT COUNT(*) FROM movie_track_prefs").Scan(&n); err != nil || n != 1 {
		t.Fatalf("good pick saved %d rows (err %v), want 1", n, err)
	}
}
