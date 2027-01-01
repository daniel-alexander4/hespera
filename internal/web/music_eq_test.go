package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hespera/internal/video"
)

func TestTrackEqualizer(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	h, db := newTestHandler(t)
	_, _, _, trackID := seedMusicData(t, db)
	song := filepath.Join(h.cfg.MediaRoot, "a.flac")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=d=2", song).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := db.Exec("UPDATE music_tracks SET abs_path=?, mime_type='audio/flac' WHERE id=?", song, trackID); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(song)
	prepare := func(method, id, eq string) int {
		r := httptest.NewRequest(method, "/music/eq/prepare", strings.NewReader(url.Values{"track_id": {id}, "eq": {eq}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, r)
		return rec.Code
	}
	stream := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/stream/track/%d%s", trackID, q), nil))
		return rec
	}
	copies := func() []string {
		m, _ := filepath.Glob(filepath.Join(h.musicEQCacheRoot(), "*", "song.mp3"))
		return m
	}
	id := fmt.Sprint(trackID)
	const rock, flat = "4,3,1,-1,-2,0,2,3,4,4", "0,0,0,0,0,0,0,0,0,0"

	for _, q := range []string{"", "?eq=" + flat} {
		if rec := stream(q); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), original) || rec.Header().Get("Content-Type") != "audio/flac" {
			t.Errorf("%q: not the file itself (%d, %s)", q, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if code := prepare("POST", id, flat); code != 204 || len(copies()) != 0 {
		t.Errorf("flat: %d, %d copies", code, len(copies()))
	}
	if code := prepare("POST", id, rock); code != 204 || len(copies()) != 1 {
		t.Fatalf("prepare: %d, %d copies", code, len(copies()))
	}
	made, _ := os.ReadFile(copies()[0])
	if rec := stream("?eq=" + rock); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), made) || rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Errorf("the copy isn't what is sent: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	// The song's own leveling gain is in the copy: measured anew, it is another copy.
	if _, err := db.Exec("UPDATE music_tracks SET loudness_lufs=-8, loudness_tp=-1 WHERE id=?", trackID); err != nil {
		t.Fatal(err)
	}
	if code := prepare("POST", id, rock); code != 204 || len(copies()) != 2 {
		t.Errorf("after measuring: %d, %d copies", code, len(copies()))
	}
	for _, c := range []struct {
		method, id, eq string
		want           int
	}{{"GET", id, rock, 405}, {"POST", "x", rock, 400}, {"POST", id, "1,2", 400}, {"POST", "99999", rock, 404}} {
		if got := prepare(c.method, c.id, c.eq); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
	if rec := stream("?eq=99"); rec.Code != 400 {
		t.Errorf("a bad setting: %d", rec.Code)
	}
	if err := os.WriteFile(song, []byte("not music"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := prepare("POST", id, rock); code != 500 {
		t.Errorf("a broken song: %d, want 500", code)
	}
}

func TestEqualizerCopiesArePruned(t *testing.T) {
	h, _ := newTestHandler(t)
	dir := func(name string, age time.Duration) string {
		d := filepath.Join(h.musicEQCacheRoot(), name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(d, "song.mp3")
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(f, 1500<<20); err != nil { // takes no room on the disk
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		for _, p := range []string{f, d} {
			if err := os.Chtimes(p, when, when); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	old, recent := dir("old", 48*time.Hour), dir("recent", time.Hour)
	h.pruneTVCacheOnce()
	if _, err := os.Stat(old); err == nil {
		t.Error("the oldest copy stayed past 2 GiB")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("the recent copy went too")
	}
}

func TestSessionBoost(t *testing.T) {
	h, db := newTestHandler(t)
	file := func(streams ...video.ProbeStream) int64 {
		return insertVideoRow(t, db, "tv", "mkv", video.ProbeResult{Format: video.ProbeFormat{Duration: "600"},
			Streams: append([]video.ProbeStream{{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720}}, streams...)})
	}
	sound := video.ProbeStream{CodecType: "audio", CodecName: "aac"}
	plain, silent := file(sound), file()
	picture := file(sound, video.ProbeStream{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle"})
	two := file(sound, sound)
	for _, c := range []struct {
		id    int64
		q     string
		url   string
		boost bool
	}{
		{plain, "&client=roku", "/stream/tv/%d?client=roku", false},
		{plain, "&client=roku&boost=0", "/stream/tv/%d?client=roku", false},
		{plain, "&client=roku&boost=1", "/stream/tv-hls/%d/index.m3u8?client=roku&boost=1", true},
		{two, "&client=roku&aud=2&boost=1", "/stream/tv-hls/%d/index.m3u8?aud=2&client=roku&boost=1", true},
		{plain, "&boost=1", "/stream/tv-hls/%d/index.m3u8?boost=1", true},
		{silent, "&client=roku&boost=1", "/stream/tv/%d?client=roku", false},
		{picture, "&client=roku&sub=1&boost=1", "/stream/tv-burnin/%d?sub=1&aud=0&client=roku", false},
	} {
		rec := getMusic(t, h, fmt.Sprintf("/tv/playback-session?file=%d%s", c.id, c.q), "User-Agent", nonBrowserUA)
		var got playbackSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(c.url, c.id); got.URL != want || got.Boost != c.boost {
			t.Errorf("%s: %s boost %v, want %s %v", c.q, got.URL, got.Boost, want, c.boost)
		}
	}
}

// The playlist's addresses lead to boosted segments, at the client's height.
func TestBoostReachesTheSegments(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	h, db := newTestHandler(t)
	seedRokuShow(t, db)
	clip := filepath.Join(h.cfg.MediaRoot, "e1.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x64:r=5:d=2", "-f", "lavfi", "-i", "sine=d=2", clip).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := db.Exec(`UPDATE tv_series_files SET abs_path = ?, stream_info_json = ? WHERE id = 1`, clip,
		`{"format":{"duration":"2"},"streams":[{"codec_type":"video","codec_name":"h264"},{"codec_type":"audio","codec_name":"vorbis"}]}`); err != nil {
		t.Fatal(err)
	}
	var loud [2]float64
	for i, q := range []string{"?client=roku", "?client=roku&boost=1"} {
		list := getMusic(t, h, "/stream/tv-hls/1/index.m3u8"+q).Body.Bytes()
		segment := string(regexp.MustCompile(`(?m)^seg\S+`).Find(list))
		if !strings.Contains(segment, "client=roku") {
			t.Errorf("no client in %s", segment)
		}
		f := filepath.Join(t.TempDir(), "s.ts")
		if err := os.WriteFile(f, getMusic(t, h, "/stream/tv-hls/1/"+segment).Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command("ffmpeg", "-hide_banner", "-i", f, "-vn", "-af", "volumedetect", "-f", "null", "-").CombinedOutput()
		if _, err := fmt.Sscanf(string(regexp.MustCompile(`mean_volume: \S+`).Find(out)), "mean_volume: %f", &loud[i]); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if got := loud[1] - loud[0]; got < 6 || got > 9.5 {
		t.Errorf("the boosted segment is %+.1f dB", got)
	}
}
