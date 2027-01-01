package web

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/playback"
	"hespera/internal/video"
)

// seedRokuShow makes one matched show, 849: season 1 has files for episodes 1
// (watched), 2 (half watched) and 3, episode 4 aired and isn't here, season 2
// isn't here at all. Dates are long past, so the answers don't age.
func seedRokuShow(t *testing.T, db *sql.DB) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO libraries (id, name, type, root_path) VALUES (60, 'Shows', 'tv', '/shows'), (61, 'Kids', 'tv', '/kids')`)
	probe := `{"format":{"duration":"1800"},"streams":[{"codec_type":"video","codec_name":"h264","width":1280,"height":720},{"codec_type":"audio","codec_name":"aac"},{"codec_type":"subtitle","codec_name":"subrip","language":"en"}]}`
	for ep := 1; ep <= 3; ep++ {
		exec(`INSERT INTO tv_series_files (id, library_id, abs_path, container, stream_info_json, thumb_path) VALUES (?, 60, ?, 'mkv', ?, ?)`,
			ep, fmt.Sprintf("/shows/Test Show/Season 1/e%d.mkv", ep), probe, map[bool]string{true: "/t/e1.jpg"}[ep == 1])
		exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv, guessed_title) VALUES (?, 'matched', 'tmdb', '849', 1, ?, 'Test Show')`, ep, fmt.Sprint(ep))
	}
	exec(`INSERT INTO tv_series_files (id, library_id, abs_path, container, is_extra, extra_category, extra_title, stream_info_json) VALUES (9, 60, '/shows/Test Show/Trailers/t.mkv', 'mkv', 1, 'Trailer', 'First Look', ?)`, probe)
	exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id) VALUES (9, 'skipped', '', '')`)
	exec(`INSERT INTO tv_playback_progress (file_id, position_seconds, duration_seconds, completed, updated_at) VALUES (1, 0, 1800, 1, '2020-01-01 00:00:00'), (2, 900, 1800, 0, '2020-01-02 00:00:00')`)
	meta := func(key, payload string) {
		exec(`INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json) VALUES (?, 'en', ?)`, key, payload)
	}
	meta("show:849", `{"id":849,"name":"Test Show","first_air_date":"1969-10-05","status":"Ended","overview":"People do things.","poster_path":"/p.jpg","backdrop_path":"/b.jpg","genres":[{"name":"Comedy"}],"seasons":[{"season_number":1,"name":"Season 1","episode_count":4,"air_date":"1969-10-05"},{"season_number":2,"name":"Season 2","episode_count":2,"air_date":"1970-10-05"}]}`)
	meta("show:849:season:1", `{"season_number":1,"name":"Season 1","overview":"How it starts.","air_date":"1969-10-05","episodes":[{"episode_number":1,"name":"One","air_date":"1969-10-05","overview":"The first."},{"episode_number":2,"name":"Two","air_date":"1969-10-12"},{"episode_number":3,"name":"Three","air_date":"1969-10-19"},{"episode_number":4,"name":"Four","air_date":"1969-10-26"}]}`)
	meta("show:849:season:1:episode:1", `{"episode_number":1,"name":"One"}`)
	meta("show:849:cast", `{}`)
	meta("show:849:backdrop_hires", `{}`)
	meta("show:849:similar", `[{"id":849,"title":"Test Show","year":"1969","poster_path":"/p.jpg"},{"id":5,"title":"Elsewhere","year":"1990","poster_path":"/e.jpg"}]`)
	exec(`INSERT INTO people (tmdb_id, name, art_path) VALUES (7, 'Jane Doe', '/x/7.jpg'), (8, 'John Roe', '')`)
	exec(`INSERT INTO credits (person_id, media_type, media_id, character_name, billing_order) VALUES (7, 'tv', 849, 'Anna', 0), (8, 'tv', 849, '', 1)`)
}

// Rewrite the files with UPDATE_ROKU_DATA=1 go test ./internal/web -run JSONContract
func TestTVJSONContract(t *testing.T) {
	h, db := newTestHandler(t)
	seedRokuShow(t, db)
	checkRokuData(t, h, map[string]string{
		"frontshows": "/",
		"tv":         "/tv",
		"shows":      "/tv?grid=1&page=1",
		"show":       "/tv/series/849",
		"status":     "/tv/status?series=849",
		"season":     "/tv/season/?series=849&season=1",
		"tvplayer":   "/tv/player?file=1",
		"tvextra":    "/tv/player?file=9",
		"session":    "/tv/playback-session?file=2&client=roku&sub=1",
	})
}

// The session's answer for each kind of file and each thing the TV says it can
// play. The Roku never gets the remux: it can't be seeked there.
func TestRokuSession(t *testing.T) {
	h, db := newTestHandler(t)
	file := func(container, vcodec, acodec string) int64 {
		return insertVideoRow(t, db, "tv", container, video.ProbeResult{
			Format:  video.ProbeFormat{Duration: "600"},
			Streams: []video.ProbeStream{{CodecType: "video", CodecName: vcodec, Width: 1280, Height: 720}, {CodecType: "audio", CodecName: acodec}},
		})
	}
	for _, c := range []struct{ container, v, a, can, mode, want string }{
		{"mkv", "h264", "vorbis", "", "", "direct_play"},
		{"mp4", "h264", "aac", "", "", "direct_play"},
		{"mkv", "h264", "ac3", "", "", "transcode"},
		{"mkv", "h264", "ac3", "ac3", "", "direct_play"},
		{"mkv", "h264", "dts", "ac3,dts", "", "direct_play"},
		{"mp4", "h264", "dts", "dts", "", "transcode"},
		{"mkv", "hevc", "aac", "ac3,eac3", "", "transcode"},
		{"mkv", "hevc", "aac", "ac3, HEVC", "", "direct_play"},
		{"mkv", "mpeg4", "aac", "mpeg4,hevc", "", "transcode"},
		{"avi", "h264", "aac", "hevc", "", "transcode"},
		{"mp4", "h264", "aac", "", "transcode", "transcode"},
	} {
		id := file(c.container, c.v, c.a)
		rec := getMusic(t, h, fmt.Sprintf("/tv/playback-session?file=%d&client=roku&can=%s&mode=%s", id, url.QueryEscape(c.can), c.mode), "User-Agent", nonBrowserUA)
		var got playbackSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Decision != c.want {
			t.Errorf("%+v: %s (%v)", c, got.Decision, got.Reasons)
		}
		if want := map[string]string{"direct_play": "file", "transcode": "hls"}[c.want]; got.Protocol != want {
			t.Errorf("%+v: protocol %q, want %q", c, got.Protocol, want)
		}
	}
	// What one TV can play must not leak into the shared table, or into a browser.
	if p, _ := playback.Profile("roku", ""); p.Containers["mkv"].Video["hevc"] {
		t.Error("?can= changed the shared profile")
	}
	web, _ := playback.Profile("web-chrome", "")
	if web.WithCodecs("hevc").Containers["mp4"].Video["hevc"] {
		t.Error("?can= widened a browser's profile")
	}
}

// A Roku's conversion is 720 lines tall in the playlist and in the segments; a
// browser's playlist is what it always was.
func TestRokuConversionHeight(t *testing.T) {
	req := func(q string) *http.Request {
		return httptest.NewRequest(http.MethodGet, "/stream/tv-hls/1/index.m3u8"+q, nil)
	}
	for q, want := range map[string]int{"": 1080, "?client=web-chrome": 1080, "?client=nonsense": 1080, "?client=roku": 720, "?aud=2&client=roku": 720} {
		if got := hlsHeight(req(q)); got != want {
			t.Errorf("%q: %d lines, want %d", q, got, want)
		}
	}
	list := "#EXTM3U\nseg00000.ts?aud=2&v=abc\nseg00001.ts?aud=2&v=abc\n"
	for _, q := range []string{"", "?client=web-chrome", "?client=nonsense"} {
		if got := segmentsForClient(list, req(q)); got != list {
			t.Errorf("%q changed a browser's playlist:\n%s", q, got)
		}
	}
	got := segmentsForClient(list, req("?client=roku"))
	if strings.Count(got, ".ts?client=roku&aud=2&v=abc") != 2 {
		t.Errorf("segments don't name the client:\n%s", got)
	}
}

// The same, as the TV meets it: the first segment of each playlist, converted
// and measured.
func TestRokuSegmentsAreMadeAt720(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	h, db := newTestHandler(t)
	seedRokuShow(t, db)
	clip := filepath.Join(h.cfg.MediaRoot, "e1.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=1920x1080:r=5:d=1", "-c:v", "libx264", "-preset", "ultrafast", clip).CombinedOutput(); err != nil {
		t.Skipf("can't make a clip: %v %s", err, out)
	}
	if _, err := db.Exec(`UPDATE tv_series_files SET abs_path = ?, stream_info_json = ? WHERE id = 1`, clip,
		`{"format":{"duration":"1"},"streams":[{"codec_type":"video","codec_name":"h264","width":1920,"height":1080}]}`); err != nil {
		t.Fatal(err)
	}
	get := func(path string) []byte {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}
	for q, want := range map[string]string{"": "1080", "?client=roku": "720"} {
		segment := regexp.MustCompile(`(?m)^seg\S+`).Find(get("/stream/tv-hls/1/index.m3u8" + q))
		made := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=height", "-of", "csv=p=0", "-")
		made.Stdin = strings.NewReader(string(get("/stream/tv-hls/1/" + string(segment))))
		out, err := made.Output()
		if got := strings.Trim(strings.TrimSpace(strings.Split(string(out), "\n")[0]), ","); err != nil || got != want {
			t.Errorf("%q: a segment %s lines tall (%v), want %s", q, got, err, want)
		}
	}
}

func TestMarkWatchedAnswersJSON(t *testing.T) {
	h, db := newTestHandler(t)
	seedRokuShow(t, db)
	post := func(accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/tv/mark-watched", strings.NewReader("series=849&season=1&watched=1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, r)
		return rec
	}
	if rec := post("application/json"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("the app got %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tv_playback_progress WHERE completed=1`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d episodes watched, want 3 (%v)", n, err)
	}
	if rec := post("text/html"); rec.Code != http.StatusSeeOther {
		t.Fatalf("a browser got %d, want the redirect", rec.Code)
	}
}
