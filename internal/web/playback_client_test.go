package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/video"
)

// A set-top box's UA names no browser, so UA inference alone plans it as the
// default (web-chrome). web-safari is a known profile that is not the default.
const (
	nonBrowserUA = "Roku/DVP-12.0 (12.0.0.4182-88)"
	sessionChrUA = "Mozilla/5.0 Chrome/120 Safari/537"
	hintKey      = "web-safari"
)

var videoRowSeq int

// insertVideoRow seeds one playable video row for a media kind and returns its id.
func insertVideoRow(t *testing.T, db *sql.DB, kind, container string, probe video.ProbeResult) int64 {
	t.Helper()
	if kind == "tv" {
		return insertTVFileWithProbe(t, db, container, probe, 100<<20)
	}
	b, err := json.Marshal(probe)
	if err != nil {
		t.Fatal(err)
	}
	videoRowSeq++
	n := strconv.Itoa(videoRowSeq)
	libType, table := "movies", "movie_files"
	if kind == "photo" {
		libType, table = "home_media", "photos"
	}
	lib, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES(?,?,'/m')", kind+n, libType)
	if err != nil {
		t.Fatalf("insert library: %v", err)
	}
	libID, _ := lib.LastInsertId()
	q := "INSERT INTO " + table + "(library_id,abs_path,container,file_size_bytes,stream_info_json) VALUES(?,?,?,?,?)"
	if kind == "photo" {
		q = "INSERT INTO photos(library_id,abs_path,kind,container,file_size_bytes,stream_info_json) VALUES(?,?,'video',?,?,?)"
	}
	res, err := db.Exec(q, libID, "/m/"+kind+n+"."+container, container, int64(100<<20), string(b))
	if err != nil {
		t.Fatalf("insert %s row: %v", kind, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// sessionURLFor runs a media kind's playback-session handler and returns the
// stream URL it emitted.
func sessionURLFor(t *testing.T, h *Handler, kind string, id int64, ua, query string) string {
	t.Helper()
	handlers := map[string]http.HandlerFunc{
		"tv": h.tvPlaybackSession, "movie": h.moviePlaybackSession,
		"photo": h.photoPlaybackSession, "audiobook": h.audiobookPlaybackSession,
	}
	req := httptest.NewRequest(http.MethodGet, "/"+kind+"/playback-session?file="+strconv.FormatInt(id, 10)+query, nil)
	req.Header.Set("User-Agent", ua)
	rr := httptest.NewRecorder()
	handlers[kind](rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("%s session status = %d (body: %s)", kind, rr.Code, rr.Body.String())
	}
	var resp playbackSessionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.URL
}

// A session that was told ?client=<known key> must put that key on every stream
// URL form it emits, so the stream request plans for the same client; a session
// with no hint emits exactly today's URL.
func TestSessionStreamURLCarriesClientHint(t *testing.T) {
	h, db := newTestHandler(t)

	direct := video.ProbeResult{Format: video.ProbeFormat{Duration: "120.0"}, Streams: []video.ProbeStream{
		{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
		{CodecType: "audio", CodecName: "aac", IsDefault: true},
	}}
	remux := video.ProbeResult{Streams: []video.ProbeStream{
		{CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080},
		{CodecType: "audio", CodecName: "aac"},
	}}
	// mpeg2 video is in no profile's remux target, so every profile transcodes.
	hls := video.ProbeResult{Format: video.ProbeFormat{Duration: "1500"}, Streams: []video.ProbeStream{
		{CodecType: "video", CodecName: "mpeg2video", Width: 720, Height: 480},
		{CodecType: "audio", CodecName: "aac"},
	}}
	burn := video.ProbeResult{Streams: []video.ProbeStream{
		{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
		{CodecType: "audio", CodecName: "aac"},
		{CodecType: "subtitle", CodecName: "dvd_subtitle"},
	}}

	type form struct {
		name      string
		container string
		probe     video.ProbeResult
		query     string
		bare      func(kind, id string) string // today's URL, with no hint
	}
	forms := []form{
		{"direct play", "mp4", direct, "", func(k, id string) string { return "/stream/" + k + "/" + id }},
		{"remux", "mkv", remux, "", func(k, id string) string { return "/stream/" + k + "-remux/" + id + "?aud=0" }},
		{"hls", "mkv", hls, "", func(k, id string) string { return "/stream/" + k + "-hls/" + id + "/index.m3u8" }},
		{"burn-in", "mp4", burn, "&sub=1", func(k, id string) string { return "/stream/" + k + "-burnin/" + id + "?sub=1&aud=0" }},
	}
	for _, kind := range []string{"tv", "movie", "photo"} {
		for _, f := range forms {
			t.Run(kind+"/"+f.name, func(t *testing.T) {
				id := insertVideoRow(t, db, kind, f.container, f.probe)
				bare := f.bare(kind, strconv.FormatInt(id, 10))

				if got := sessionURLFor(t, h, kind, id, sessionChrUA, f.query); got != bare {
					t.Fatalf("no hint: url = %q, want byte-identical %q", got, bare)
				}
				sep := "?"
				if strings.Contains(bare, "?") {
					sep = "&"
				}
				want := bare + sep + "client=" + hintKey
				if got := sessionURLFor(t, h, kind, id, nonBrowserUA, f.query+"&client="+hintKey); got != want {
					t.Fatalf("hint: url = %q, want %q", got, want)
				}
				// An unknown hint names no profile, so there is nothing to carry.
				if got := sessionURLFor(t, h, kind, id, nonBrowserUA, f.query+"&client=toaster"); got != bare {
					t.Fatalf("unknown hint: url = %q, want %q", got, bare)
				}
			})
		}
	}

	t.Run("audiobook", func(t *testing.T) {
		for _, c := range []struct{ codec, bare string }{
			{"aac", "/stream/audiobook/%d"},
			{"wmav2", "/stream/audiobook-remux/%d?aud=0"},
		} {
			id := insertAudiobook(t, db, "m4b", c.codec, false)
			bare := strings.Replace(c.bare, "%d", strconv.FormatInt(id, 10), 1)
			if got := sessionURLFor(t, h, "audiobook", id, sessionChrUA, ""); got != bare {
				t.Fatalf("%s no hint: url = %q, want %q", c.codec, got, bare)
			}
			sep := "?"
			if strings.Contains(bare, "?") {
				sep = "&"
			}
			if got, want := sessionURLFor(t, h, "audiobook", id, nonBrowserUA, "&client="+hintKey), bare+sep+"client="+hintKey; got != want {
				t.Fatalf("%s hint: url = %q, want %q", c.codec, got, want)
			}
		}
	})
}

// The stream side of the hint: a non-browser UA on a session-emitted remux URL
// plans for the hinted profile, not the web-chrome fallback.
func TestStreamRequestProfileFollowsSessionHint(t *testing.T) {
	h, db := newTestHandler(t)
	id := insertTVFileWithProbe(t, db, "mkv", video.ProbeResult{Streams: []video.ProbeStream{
		{CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080},
		{CodecType: "audio", CodecName: "aac"},
	}}, 100<<20)

	u := sessionURLFor(t, h, "tv", id, nonBrowserUA, "&client="+hintKey)
	if !strings.HasPrefix(u, "/stream/tv-remux/") {
		t.Fatalf("session url = %q, want a remux url", u)
	}
	req := httptest.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", nonBrowserUA)
	if got := streamRequestProfile(req).Name; got != hintKey {
		t.Fatalf("stream profile = %q, want %q (the session's hint)", got, hintKey)
	}

	// Without the hint the same UA falls back to the default — the gap the hint closes.
	req = httptest.NewRequest(http.MethodGet, "/stream/tv-remux/"+strconv.FormatInt(id, 10)+"?aud=0", nil)
	req.Header.Set("User-Agent", nonBrowserUA)
	if got := streamRequestProfile(req).Name; got != "web-chrome" {
		t.Fatalf("hint-less stream profile = %q, want web-chrome", got)
	}
}
