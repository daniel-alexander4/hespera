package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"hespera/internal/video"
)

func insertTVFileWithProbe(t *testing.T, db *sql.DB, container string, probe video.ProbeResult, size int64) int64 {
	t.Helper()
	b, err := json.Marshal(probe)
	if err != nil {
		t.Fatalf("marshal probe: %v", err)
	}
	lib, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('TV','tv','/m')")
	if err != nil {
		t.Fatalf("insert library: %v", err)
	}
	libID, _ := lib.LastInsertId()
	res, err := db.Exec(
		"INSERT INTO tv_series_files(library_id,abs_path,container,file_size_bytes,stream_info_json) VALUES(?,?,?,?,?)",
		libID, "/m/ep."+container, container, size, string(b),
	)
	if err != nil {
		t.Fatalf("insert tv file: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func getSession(t *testing.T, h *Handler, fileID int64, ua, query string) playbackSessionResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/tv/playback-session?file="+strconv.FormatInt(fileID, 10)+query, nil)
	req.Header.Set("User-Agent", ua)
	rr := httptest.NewRecorder()
	h.tvPlaybackSession(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rr.Code, rr.Body.String())
	}
	var resp playbackSessionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (body: %s)", err, rr.Body.String())
	}
	return resp
}

func TestTVPlaybackSessionDecisions(t *testing.T) {
	h, db := newTestHandler(t)
	const chromeUA = "Mozilla/5.0 Chrome/120 Safari/537"

	t.Run("compatible mp4 direct-plays", func(t *testing.T) {
		probe := video.ProbeResult{
			Format: video.ProbeFormat{Duration: "120.0"},
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
				{CodecType: "audio", CodecName: "aac", IsDefault: true},
			},
		}
		id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "direct_play" {
			t.Fatalf("decision = %q, want direct_play (reasons %v)", resp.Decision, resp.Reasons)
		}
		if resp.URL != "/stream/tv/"+strconv.FormatInt(id, 10) {
			t.Fatalf("url = %q", resp.URL)
		}
		if resp.DurationSecs != 120.0 {
			t.Fatalf("duration = %v, want 120", resp.DurationSecs)
		}
		if len(resp.AudioTracks) != 1 || resp.AudioTracks[0].Codec != "aac" {
			t.Fatalf("audio tracks = %+v", resp.AudioTracks)
		}
	})

	t.Run("incompatible mkv transcodes to hls", func(t *testing.T) {
		probe := video.ProbeResult{
			Format: video.ProbeFormat{Duration: "1500"},
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "hevc", Width: 3840, Height: 2160},
				{CodecType: "audio", CodecName: "ac3"},
				{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle"},
			},
		}
		id := insertTVFileWithProbe(t, db, "mkv", probe, 4<<30)
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "transcode" || resp.Protocol != "hls" {
			t.Fatalf("decision/protocol = %q/%q, want transcode/hls", resp.Decision, resp.Protocol)
		}
		if resp.URL != "/stream/tv-hls/"+strconv.FormatInt(id, 10)+"/index.m3u8" {
			t.Fatalf("url = %q", resp.URL)
		}
		if len(resp.SubtitleTracks) != 1 || resp.SubtitleTracks[0].Text {
			t.Fatalf("subtitle tracks = %+v, want one non-text (bitmap) track", resp.SubtitleTracks)
		}
	})

	t.Run("h264/aac in mkv remuxes", func(t *testing.T) {
		probe := video.ProbeResult{
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080},
				{CodecType: "audio", CodecName: "aac"},
			},
		}
		id := insertTVFileWithProbe(t, db, "mkv", probe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "direct_stream" {
			t.Fatalf("decision = %q, want direct_stream (reasons %v)", resp.Decision, resp.Reasons)
		}
		if resp.URL != "/stream/tv-remux/"+strconv.FormatInt(id, 10)+"?aud=0" {
			t.Fatalf("url = %q", resp.URL)
		}
	})

	t.Run("default audio not index 0 pins aud to its ordinal", func(t *testing.T) {
		// audio[0]=ac3 (chrome can't play in mp4), audio[1]=aac is the default.
		// The decision evaluates the default (aac→remux), so the served track must
		// be the default too — the URL pins aud=2 (audioMap→0:a:1) instead of
		// defaulting to the incompatible index-0 ac3.
		probe := video.ProbeResult{
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "h264", Width: 1920, Height: 1080},
				{CodecType: "audio", CodecName: "ac3"},
				{CodecType: "audio", CodecName: "aac", IsDefault: true},
			},
		}
		id := insertTVFileWithProbe(t, db, "mkv", probe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "direct_stream" {
			t.Fatalf("decision = %q, want direct_stream (reasons %v)", resp.Decision, resp.Reasons)
		}
		if resp.URL != "/stream/tv-remux/"+strconv.FormatInt(id, 10)+"?aud=2" {
			t.Fatalf("url = %q, want the remux URL pinned to aud=2 (the default audio)", resp.URL)
		}
	})

	t.Run("text subtitle yields a sidecar url", func(t *testing.T) {
		probe := video.ProbeResult{
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
				{CodecType: "audio", CodecName: "aac"},
				{CodecType: "subtitle", CodecName: "subrip"},
			},
		}
		id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "&sub=1")
		if resp.Decision != "direct_play" {
			t.Fatalf("decision = %q, want direct_play (text sub must not force transcode)", resp.Decision)
		}
		if resp.SubtitleURL != "/stream/tv-subtitles/"+strconv.FormatInt(id, 10)+"?track=1" {
			t.Fatalf("subtitle url = %q", resp.SubtitleURL)
		}
	})

	t.Run("bitmap subtitle yields a burn-in url", func(t *testing.T) {
		probe := video.ProbeResult{
			Streams: []video.ProbeStream{
				{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
				{CodecType: "audio", CodecName: "aac"},
				{CodecType: "subtitle", CodecName: "dvd_subtitle"},
			},
		}
		id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "&sub=1")
		// An otherwise direct-play file must transcode once a bitmap sub is selected.
		if resp.Decision != "transcode" {
			t.Fatalf("decision = %q, want transcode (bitmap sub forces burn-in)", resp.Decision)
		}
		if resp.Protocol != "file" {
			t.Fatalf("protocol = %q, want file (progressive burn-in plays as a direct src)", resp.Protocol)
		}
		want := "/stream/tv-burnin/" + strconv.FormatInt(id, 10) + "?sub=1&aud=0"
		if resp.URL != want {
			t.Fatalf("url = %q, want %q", resp.URL, want)
		}
		if resp.SubtitleURL != "" {
			t.Fatalf("burn-in must not also set a sidecar url, got %q", resp.SubtitleURL)
		}
	})
}

// Burn-in is only for bitmap subs; a text or out-of-range track must 404 (text
// goes via the sidecar path). Track 1 is bitmap (DVD), track 2 is text (subrip).
func TestStreamTVBurnInRejectsTextOrOutOfRange(t *testing.T) {
	h, db := newTestHandler(t)
	probe := video.ProbeResult{
		Streams: []video.ProbeStream{
			{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
			{CodecType: "subtitle", CodecName: "dvd_subtitle"},
			{CodecType: "subtitle", CodecName: "subrip"},
		},
	}
	id := insertTVFileWithProbe(t, db, "mkv", probe, 100<<20)
	for _, sub := range []string{"2", "0", "9"} { // text, below-range, above-range
		req := httptest.NewRequest(http.MethodGet, "/stream/tv-burnin/"+strconv.FormatInt(id, 10)+"?sub="+sub, nil)
		rr := httptest.NewRecorder()
		h.streamTVBurnIn(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("sub=%s: status = %d, want 404", sub, rr.Code)
		}
	}
}

func TestTVPlaybackSessionResumePosition(t *testing.T) {
	h, db := newTestHandler(t)
	probe := video.ProbeResult{
		Format:  video.ProbeFormat{Duration: "1000"},
		Streams: []video.ProbeStream{{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720}, {CodecType: "audio", CodecName: "aac"}},
	}
	id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
	if _, err := db.Exec(
		"INSERT INTO tv_playback_progress(file_id,position_seconds,duration_seconds,completed) VALUES(?,?,?,0)",
		id, 333.0, 1000.0,
	); err != nil {
		t.Fatalf("insert progress: %v", err)
	}
	resp := getSession(t, h, id, "Chrome/120", "")
	if resp.ResumePosition != 333.0 {
		t.Fatalf("resume = %v, want 333", resp.ResumePosition)
	}
	if resp.Completed {
		t.Fatal("completed should be false")
	}
}

func TestTVPlaybackSessionBadFile(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/tv/playback-session?file=999999", nil)
	rr := httptest.NewRecorder()
	h.tvPlaybackSession(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
}

// stream_start_seconds: the fixture files don't exist on disk, so the keyframe
// lookup always falls back — these tests pin the PLUMBING (which position the
// server answers for, and that every non-correctable case echoes it exactly).
// The actual keyframe-snap value is pinned by TestSeekLandingRealClip in
// internal/video against a real ffmpeg.
func TestTVPlaybackSessionStreamStart(t *testing.T) {
	h, db := newTestHandler(t)
	const chromeUA = "Mozilla/5.0 Chrome/120 Safari/537"
	remuxProbe := video.ProbeResult{
		Format:  video.ProbeFormat{Duration: "1000"},
		Streams: []video.ProbeStream{{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720}, {CodecType: "audio", CodecName: "aac", IsDefault: true}},
	}

	t.Run("derived from the resume position when no start is pinned", func(t *testing.T) {
		id := insertTVFileWithProbe(t, db, "mkv", remuxProbe, 100<<20)
		if _, err := db.Exec(
			"INSERT INTO tv_playback_progress(file_id,position_seconds,duration_seconds,completed) VALUES(?,?,?,0)",
			id, 90.0, 1000.0,
		); err != nil {
			t.Fatalf("insert progress: %v", err)
		}
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "direct_stream" {
			t.Fatalf("decision = %q, want direct_stream (the remux fixture)", resp.Decision)
		}
		if resp.StreamStart != 90.0 {
			t.Fatalf("stream_start = %v, want 90 (fallback echoes the resume position)", resp.StreamStart)
		}
	})

	t.Run("a pinned ?start= outranks the stored resume", func(t *testing.T) {
		id := insertTVFileWithProbe(t, db, "mkv", remuxProbe, 100<<20)
		if _, err := db.Exec(
			"INSERT INTO tv_playback_progress(file_id,position_seconds,duration_seconds,completed) VALUES(?,?,?,0)",
			id, 90.0, 1000.0,
		); err != nil {
			t.Fatalf("insert progress: %v", err)
		}
		resp := getSession(t, h, id, chromeUA, "&start=37")
		if resp.StreamStart != 37.0 {
			t.Fatalf("stream_start = %v, want 37 (the pinned seek target)", resp.StreamStart)
		}
	})

	t.Run("no resume and no start answers 0", func(t *testing.T) {
		id := insertTVFileWithProbe(t, db, "mkv", remuxProbe, 100<<20)
		resp := getSession(t, h, id, chromeUA, "")
		if resp.StreamStart != 0 {
			t.Fatalf("stream_start = %v, want 0", resp.StreamStart)
		}
	})

	t.Run("non-remux decisions echo the position untouched", func(t *testing.T) {
		id := insertTVFileWithProbe(t, db, "mp4", remuxProbe, 100<<20) // mp4 h264+aac → direct_play
		if _, err := db.Exec(
			"INSERT INTO tv_playback_progress(file_id,position_seconds,duration_seconds,completed) VALUES(?,?,?,0)",
			id, 250.0, 1000.0,
		); err != nil {
			t.Fatalf("insert progress: %v", err)
		}
		resp := getSession(t, h, id, chromeUA, "")
		if resp.Decision != "direct_play" {
			t.Fatalf("decision = %q, want direct_play", resp.Decision)
		}
		if resp.StreamStart != 250.0 {
			t.Fatalf("stream_start = %v, want 250 (echo, no correction attempted)", resp.StreamStart)
		}
	})
}

func TestIndexBackedContainer(t *testing.T) {
	cases := map[string]bool{
		"mkv": true, "webm": true, "mp4": true, "m4v": true, "mov": true,
		// mpegts overshoots -ss and ffprobe/ffmpeg land in different places —
		// no reliable stream start exists to report, so it stays uncorrected.
		"ts": false, "mts": false, "avi": false, "mpg": false, "": false,
	}
	for container, want := range cases {
		if got := indexBackedContainer(container); got != want {
			t.Fatalf("indexBackedContainer(%q) = %v, want %v", container, got, want)
		}
	}
}

func TestEffectiveStreamStartFallbacks(t *testing.T) {
	h, _ := newTestHandler(t)
	ctx := context.Background()
	// Every non-correctable shape must echo the input exactly (= the
	// pre-correction behavior): non-remux, start 0, unresolved path,
	// non-indexed container, and a lookup failure (missing file).
	cases := []struct {
		name            string
		path, container string
		isRemux         bool
		start, want     float64
	}{
		{"non-remux echoes", "/nope.mkv", "mkv", false, 42, 42},
		{"start zero echoes", "/nope.mkv", "mkv", true, 0, 0},
		{"empty path echoes", "", "mkv", true, 42, 42},
		{"non-indexed container echoes", "/nope.ts", "ts", true, 42, 42},
		{"lookup failure echoes", "/definitely/not/a/file.mkv", "mkv", true, 42, 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.effectiveStreamStart(ctx, tc.path, tc.container, tc.isRemux, tc.start); got != tc.want {
				t.Fatalf("effectiveStreamStart = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDefaultAudioOrdinal(t *testing.T) {
	mk := func(streams ...video.ProbeStream) *video.ProbeResult {
		return &video.ProbeResult{Streams: streams}
	}
	cases := []struct {
		name string
		p    *video.ProbeResult
		want int
	}{
		{"nil probe", nil, 1},
		{"no audio", mk(video.ProbeStream{CodecType: "video"}), 1},
		{"single audio, no default flag", mk(
			video.ProbeStream{CodecType: "video"},
			video.ProbeStream{CodecType: "audio", CodecName: "aac"},
		), 1},
		{"default is the first audio", mk(
			video.ProbeStream{CodecType: "video"},
			video.ProbeStream{CodecType: "audio", CodecName: "aac", IsDefault: true},
			video.ProbeStream{CodecType: "audio", CodecName: "ac3"},
		), 1},
		{"default is the second audio", mk(
			video.ProbeStream{CodecType: "video"},
			video.ProbeStream{CodecType: "audio", CodecName: "ac3"},
			video.ProbeStream{CodecType: "audio", CodecName: "aac", IsDefault: true},
		), 2},
	}
	for _, c := range cases {
		if got := defaultAudioOrdinal(c.p); got != c.want {
			t.Errorf("%s: defaultAudioOrdinal = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPreferredAudioOrdinal(t *testing.T) {
	mk := func(streams ...video.ProbeStream) *video.ProbeResult {
		return &video.ProbeResult{Streams: streams}
	}
	twoLang := mk(
		video.ProbeStream{CodecType: "video"},
		video.ProbeStream{CodecType: "audio", CodecName: "ac3", Language: "jpn", IsDefault: true},
		video.ProbeStream{CodecType: "audio", CodecName: "aac", Language: "eng"},
	)
	cases := []struct {
		name string
		p    *video.ProbeResult
		pref string
		want int
	}{
		{"no preference", twoLang, "", 0},
		{"nil probe", nil, "en", 0},
		{"matches non-default", twoLang, "en", 2},
		{"639-2 preference form", twoLang, "eng", 2},
		{"matches the default", twoLang, "ja", 1},
		{"no matching language", twoLang, "de", 0},
		{"untagged streams never match", mk(
			video.ProbeStream{CodecType: "audio", CodecName: "aac"},
		), "en", 0},
		{"default wins among several matches", mk(
			video.ProbeStream{CodecType: "audio", CodecName: "aac", Language: "eng"},
			video.ProbeStream{CodecType: "audio", CodecName: "ac3", Language: "eng", IsDefault: true},
		), "en", 2},
	}
	for _, c := range cases {
		if got := preferredAudioOrdinal(c.p, c.pref); got != c.want {
			t.Errorf("%s: preferredAudioOrdinal = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPreferredTextSubOrdinal(t *testing.T) {
	mk := func(streams ...video.ProbeStream) *video.ProbeResult {
		return &video.ProbeResult{Streams: streams}
	}
	mixed := mk(
		video.ProbeStream{CodecType: "video"},
		video.ProbeStream{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle", Language: "eng"}, // bitmap
		video.ProbeStream{CodecType: "subtitle", CodecName: "subrip", Language: "spa"},
		video.ProbeStream{CodecType: "subtitle", CodecName: "subrip", Language: "eng"},
	)
	cases := []struct {
		name string
		p    *video.ProbeResult
		pref string
		want int
	}{
		{"nil probe", nil, "", 0},
		{"no preference picks first text", mixed, "", 2},
		{"language match skips bitmap", mixed, "en", 3}, // eng PGS never picked; eng subrip is ordinal 3
		{"preference with no text match picks nothing", mixed, "de", 0},
		{"bitmap-only file picks nothing", mk(
			video.ProbeStream{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle", Language: "eng"},
		), "en", 0},
		{"default-flagged text wins without preference", mk(
			video.ProbeStream{CodecType: "subtitle", CodecName: "subrip", Language: "spa"},
			video.ProbeStream{CodecType: "subtitle", CodecName: "subrip", Language: "eng", IsDefault: true},
		), "", 2},
	}
	for _, c := range cases {
		if got := preferredTextSubOrdinal(c.p, c.pref); got != c.want {
			t.Errorf("%s: preferredTextSubOrdinal = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestTVPlaybackSessionPlaybackDefaults exercises the Settings-driven defaults
// end to end through the session handler: language-preference audio pinning,
// the subtitles-on default (text track auto-enabled + sidecar URL emitted +
// applied ordinals echoed), and the client's explicit-off escape (sub=-1) that
// must suppress the default rather than fight the user.
func TestTVPlaybackSessionPlaybackDefaults(t *testing.T) {
	h, db := newTestHandler(t)
	const chromeUA = "Mozilla/5.0 Chrome/120 Safari/537"
	for k, v := range map[string]string{
		"default_audio_lang":    "en",
		"default_subtitle_lang": "en",
		"subtitles_default_on":  "1",
	} {
		if _, err := db.Exec("INSERT INTO app_settings(key,value) VALUES(?,?)", k, v); err != nil {
			t.Fatalf("seed setting %s: %v", k, err)
		}
	}
	probe := video.ProbeResult{
		Format: video.ProbeFormat{Duration: "120.0"},
		Streams: []video.ProbeStream{
			{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
			{CodecType: "audio", CodecName: "aac", Language: "jpn", IsDefault: true},
			{CodecType: "audio", CodecName: "aac", Language: "eng"},
			{CodecType: "subtitle", CodecName: "subrip", Language: "spa"},
			{CodecType: "subtitle", CodecName: "subrip", Language: "eng"},
		},
	}
	id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)

	resp := getSession(t, h, id, chromeUA, "")
	if resp.AppliedAudio != 2 {
		t.Errorf("applied_audio = %d, want 2 (the eng track)", resp.AppliedAudio)
	}
	if resp.AppliedSubtitle != 2 {
		t.Errorf("applied_subtitle = %d, want 2 (the eng subrip)", resp.AppliedSubtitle)
	}
	if resp.SubtitleURL == "" {
		t.Error("subtitle_url empty — subtitles-on default did not emit the sidecar")
	}

	// Explicit off (sub=-1) suppresses the default.
	resp = getSession(t, h, id, chromeUA, "&sub=-1")
	if resp.AppliedSubtitle != 0 || resp.SubtitleURL != "" {
		t.Errorf("explicit off: applied_subtitle = %d, subtitle_url = %q — default must not re-apply",
			resp.AppliedSubtitle, resp.SubtitleURL)
	}

	// A pinned client choice always wins over the defaults.
	resp = getSession(t, h, id, chromeUA, "&aud=1&sub=1")
	if resp.AppliedAudio != 1 || resp.AppliedSubtitle != 1 {
		t.Errorf("pinned: applied = (%d,%d), want (1,1)", resp.AppliedAudio, resp.AppliedSubtitle)
	}
}

// TestTVPlaybackSessionSubtitleDefaultNoMatch: with a subtitle-language
// preference that no text track satisfies, subtitles stay off (never a
// surprise wrong-language sub, never a bitmap pick).
func TestTVPlaybackSessionSubtitleDefaultNoMatch(t *testing.T) {
	h, db := newTestHandler(t)
	for k, v := range map[string]string{
		"default_subtitle_lang": "de",
		"subtitles_default_on":  "1",
	} {
		if _, err := db.Exec("INSERT INTO app_settings(key,value) VALUES(?,?)", k, v); err != nil {
			t.Fatalf("seed setting %s: %v", k, err)
		}
	}
	probe := video.ProbeResult{
		Format: video.ProbeFormat{Duration: "120.0"},
		Streams: []video.ProbeStream{
			{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
			{CodecType: "audio", CodecName: "aac", Language: "eng"},
			{CodecType: "subtitle", CodecName: "subrip", Language: "eng"},
			{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle", Language: "ger"}, // bitmap match — must not be picked
		},
	}
	id := insertTVFileWithProbe(t, db, "mp4", probe, 100<<20)
	resp := getSession(t, h, id, "Mozilla/5.0 Chrome/120 Safari/537", "")
	if resp.AppliedSubtitle != 0 || resp.SubtitleURL != "" {
		t.Errorf("applied_subtitle = %d, subtitle_url = %q — want subtitles off", resp.AppliedSubtitle, resp.SubtitleURL)
	}
}

func TestStreamURL(t *testing.T) {
	if got := streamURL("direct_play", 7, 0); got != "/stream/tv/7" {
		t.Fatalf("direct_play url = %q", got)
	}
	if got := streamURL("direct_stream", 7, 2); got != "/stream/tv-remux/7?aud=2" {
		t.Fatalf("direct_stream url = %q", got)
	}
	if got := streamURL("transcode", 7, 0); got != "/stream/tv-hls/7/index.m3u8" {
		t.Fatalf("transcode url = %q", got)
	}
}

// Segments are cached immutable by the browser, so the playlist's segment URLs
// must change when the source file is replaced (same path, new mtime/size).
func TestTVHLSPlaylistSegmentURLsFollowSource(t *testing.T) {
	h, db := newTestHandler(t)
	path := filepath.Join(h.cfg.MediaRoot, "ep.mkv")
	if err := os.WriteFile(path, []byte("old bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('TV','tv',?)", h.cfg.MediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ := lib.LastInsertId()
	res, err := db.Exec("INSERT INTO tv_series_files(library_id,abs_path,container,file_size_bytes,stream_info_json) VALUES(?,?,?,?,?)",
		libID, path, "mkv", 9, `{"format":{"duration":"12"}}`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	playlist := func() string {
		t.Helper()
		rr := httptest.NewRecorder()
		h.streamTVHLS(rr, httptest.NewRequest(http.MethodGet, "/stream/tv-hls/"+strconv.FormatInt(id, 10)+"/index.m3u8", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("playlist status = %d: %s", rr.Code, rr.Body.String())
		}
		for _, ln := range strings.Split(rr.Body.String(), "\n") {
			if strings.HasPrefix(ln, "seg00000.ts") {
				return ln
			}
		}
		t.Fatalf("no seg00000 URI in:\n%s", rr.Body.String())
		return ""
	}
	before := playlist()
	if !strings.Contains(before, "v=") {
		t.Fatalf("segment URI carries no version: %q", before)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if after := playlist(); after == before {
		t.Fatalf("replaced source kept segment URI %q — the browser would serve stale cached segments", after)
	}
}

func TestHLSAssetNameValidation(t *testing.T) {
	good := []string{"index.m3u8", "seg00001.ts", "seg5.ts"}
	bad := []string{"../etc/passwd", "seg.ts", "evil.sh", "index.m3u8/../x", "seg01.ts.bak"}
	for _, n := range good {
		if !hlsAssetName.MatchString(n) {
			t.Errorf("expected %q to be accepted", n)
		}
	}
	for _, n := range bad {
		if hlsAssetName.MatchString(n) {
			t.Errorf("expected %q to be rejected", n)
		}
	}
}

func TestStreamTVHLSRejectsBadAssetName(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/stream/tv-hls/1/evil.sh", nil)
	rr := httptest.NewRecorder()
	h.streamTVHLS(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for bad asset name", rr.Code)
	}
}

// Only text subtitle tracks are deliverable as WebVTT; a bitmap or out-of-range
// track must 404 cleanly (before any file access / ffmpeg), not stream an empty
// 200. Track 1 is bitmap (PGS), track 2 is text (subrip).
func TestStreamTVSubtitlesRejectsNonTextTrack(t *testing.T) {
	h, db := newTestHandler(t)
	probe := video.ProbeResult{
		Streams: []video.ProbeStream{
			{CodecType: "video", CodecName: "h264", Width: 1280, Height: 720},
			{CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle"},
			{CodecType: "subtitle", CodecName: "subrip"},
		},
	}
	id := insertTVFileWithProbe(t, db, "mkv", probe, 100<<20)
	for _, track := range []string{"1", "0", "9"} { // bitmap, below-range, above-range
		req := httptest.NewRequest(http.MethodGet, "/stream/tv-subtitles/"+strconv.FormatInt(id, 10)+"?track="+track, nil)
		rr := httptest.NewRecorder()
		h.streamTVSubtitles(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("track=%s: status = %d, want 404", track, rr.Code)
		}
	}
}
