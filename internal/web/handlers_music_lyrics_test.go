package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPickBestLrcLibCandidate(t *testing.T) {
	cands := []lrcLibCandidate{
		{TrackName: "Wrong Song", ArtistName: "Other", SyncedLyrics: "[00:01.00] x"},
		{TrackName: "My Song", ArtistName: "The Band", AlbumName: "The Album", SyncedLyrics: "[00:01.00] right", PlainLyrics: "right"},
		{TrackName: "My Song (Live)", ArtistName: "The Band", PlainLyrics: "partial"},
		{TrackName: "My Song", ArtistName: "The Band", PlainLyrics: ""}, // no lyrics -> skipped
	}
	best := pickBestLrcLibCandidate(cands, "My Song", "The Band", "The Album")
	if best == nil || best.AlbumName != "The Album" {
		t.Fatalf("expected the exact track+artist+album match, got %+v", best)
	}

	if pickBestLrcLibCandidate([]lrcLibCandidate{{TrackName: "x", PlainLyrics: ""}}, "a", "b", "") != nil {
		t.Fatal("candidate with no lyrics must not be selected")
	}
	if pickBestLrcLibCandidate(nil, "a", "b", "") != nil {
		t.Fatal("no candidates -> nil")
	}
}

func TestNormalizeLrcText(t *testing.T) {
	cases := map[string]string{
		"  Hello,  World!  ": "hello world",
		"Café Münch":         "caf m nch",
		"AC/DC":              "ac dc",
		"":                   "",
	}
	for in, want := range cases {
		if got := normalizeLrcText(in); got != want {
			t.Errorf("normalizeLrcText(%q) = %q, want %q", in, got, want)
		}
	}
}

func insertMusicTrack(t *testing.T, db *sql.DB, title, artist, album string) int64 {
	t.Helper()
	lib, _ := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('M','music','/m')")
	libID, _ := lib.LastInsertId()
	ar, err := db.Exec("INSERT INTO music_artists(library_id,name) VALUES(?,?)", libID, artist)
	if err != nil {
		t.Fatalf("insert artist: %v", err)
	}
	arID, _ := ar.LastInsertId()
	al, err := db.Exec("INSERT INTO music_albums(library_id,artist_id,title,year) VALUES(?,?,?,2020)", libID, arID, album)
	if err != nil {
		t.Fatalf("insert album: %v", err)
	}
	alID, _ := al.LastInsertId()
	tr, err := db.Exec(
		"INSERT INTO music_tracks(library_id,artist_id,album_id,title,track_no,disc_no,abs_path,mime_type) VALUES(?,?,?,?,1,1,?,?)",
		libID, arID, alID, title, "/m/"+title+".mp3", "audio/mpeg",
	)
	if err != nil {
		t.Fatalf("insert track: %v", err)
	}
	id, _ := tr.LastInsertId()
	return id
}

// fakeLRCLIB serves /api/get and /api/search; getBody="" => 404 on get.
func fakeLRCLIB(t *testing.T, hits *int64, getBody string, searchBody string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(hits, 1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/get"):
			if getBody == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(getBody))
		case strings.HasPrefix(r.URL.Path, "/api/search"):
			_, _ = w.Write([]byte(searchBody))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func postLyrics(t *testing.T, h *Handler, trackID int64) (int, map[string]any) {
	t.Helper()
	body := "track_id=" + url.QueryEscape(strconv.FormatInt(trackID, 10))
	req := httptest.NewRequest(http.MethodPost, "/music/lyrics/fetch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.musicLyricsFetch(rr, req)
	var out struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out.Data
}

func enableLyrics(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO app_settings(key,value) VALUES('lyrics_enabled','1') ON CONFLICT(key) DO UPDATE SET value='1'"); err != nil {
		t.Fatal(err)
	}
}

// Lyrics default OFF: the endpoint returns immediately without touching LRCLIB.
func TestMusicLyricsFetchDisabledByDefault(t *testing.T) {
	h, db := newTestHandler(t)
	id := insertMusicTrack(t, db, "My Song", "The Band", "The Album")

	var hits int64
	srv := fakeLRCLIB(t, &hits, `{"syncedLyrics":"[00:01.00] hi"}`, "[]")
	orig := lrcLibBaseURL
	lrcLibBaseURL = srv.URL
	defer func() { lrcLibBaseURL = orig }()

	code, data := postLyrics(t, h, id)
	if code != http.StatusOK {
		t.Fatalf("disabled fetch: code=%d data=%v", code, data)
	}
	if s, _ := data["synced_lyrics"].(string); s != "" {
		t.Fatalf("disabled lyrics should return nothing, got %q", s)
	}
	if atomic.LoadInt64(&hits) != 0 {
		t.Fatalf("disabled lyrics must not query the provider (hits=%d)", atomic.LoadInt64(&hits))
	}
}

func TestMusicLyricsFetchSyncedHitThenCache(t *testing.T) {
	h, db := newTestHandler(t)
	enableLyrics(t, db)
	id := insertMusicTrack(t, db, "My Song", "The Band", "The Album")

	var hits int64
	getBody := `{"id":42,"trackName":"My Song","artistName":"The Band","albumName":"The Album","syncedLyrics":"[00:01.00] hello","plainLyrics":"hello"}`
	srv := fakeLRCLIB(t, &hits, getBody, "[]")
	orig := lrcLibBaseURL
	lrcLibBaseURL = srv.URL
	defer func() { lrcLibBaseURL = orig }()

	code, data := postLyrics(t, h, id)
	if code != http.StatusOK || data["synced"] != true {
		t.Fatalf("first fetch: code=%d data=%v", code, data)
	}
	if !strings.Contains(data["synced_lyrics"].(string), "[00:01.00] hello") {
		t.Fatalf("synced_lyrics not returned: %v", data["synced_lyrics"])
	}
	if data["cached"] != false {
		t.Fatalf("first fetch should not be cached")
	}
	firstHits := atomic.LoadInt64(&hits)
	if firstHits == 0 {
		t.Fatal("expected at least one provider request")
	}

	// Second call must serve from cache — no further provider requests.
	code, data = postLyrics(t, h, id)
	if code != http.StatusOK || data["cached"] != true || data["synced"] != true {
		t.Fatalf("second fetch should be a cache hit: code=%d data=%v", code, data)
	}
	if atomic.LoadInt64(&hits) != firstHits {
		t.Fatalf("cache hit should not re-query provider (hits %d -> %d)", firstHits, atomic.LoadInt64(&hits))
	}
}

func TestMusicLyricsFetchMissIsCached(t *testing.T) {
	h, db := newTestHandler(t)
	enableLyrics(t, db)
	id := insertMusicTrack(t, db, "Obscure", "Nobody", "")

	var hits int64
	srv := fakeLRCLIB(t, &hits, "", "[]") // get 404, search empty
	orig := lrcLibBaseURL
	lrcLibBaseURL = srv.URL
	defer func() { lrcLibBaseURL = orig }()

	code, data := postLyrics(t, h, id)
	if code != http.StatusOK || data["synced"] != false || data["synced_lyrics"] != "" {
		t.Fatalf("miss: code=%d data=%v", code, data)
	}
	missHits := atomic.LoadInt64(&hits)

	// A cached miss must not re-query the provider.
	code, data = postLyrics(t, h, id)
	if code != http.StatusOK || data["cached"] != true {
		t.Fatalf("second fetch should be cached miss: code=%d data=%v", code, data)
	}
	if atomic.LoadInt64(&hits) != missHits {
		t.Fatalf("cached miss should not re-query provider (hits %d -> %d)", missHits, atomic.LoadInt64(&hits))
	}
}

// A search that fails (5xx) is not a miss: caching it would make one LRCLIB
// outage a permanent "no lyrics" for the track. Nothing is cached, and the next
// request asks the provider again.
func TestMusicLyricsFetchSearchErrorNotCached(t *testing.T) {
	h, db := newTestHandler(t)
	enableLyrics(t, db)
	id := insertMusicTrack(t, db, "Song", "Band", "Album")

	var hits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		if strings.Contains(r.URL.Path, "search") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound) // get: no exact match
	}))
	defer srv.Close()
	orig := lrcLibBaseURL
	lrcLibBaseURL = srv.URL
	defer func() { lrcLibBaseURL = orig }()

	code, data := postLyrics(t, h, id)
	if code != http.StatusBadGateway {
		t.Fatalf("search error: code=%d data=%v, want 502", code, data)
	}
	var rows int
	_ = db.QueryRow("SELECT COUNT(*) FROM lyrics_cache WHERE track_id=?", id).Scan(&rows)
	if rows != 0 {
		t.Fatalf("a failed search was cached (%d rows) — it would never be retried", rows)
	}
	before := atomic.LoadInt64(&hits)
	postLyrics(t, h, id)
	if atomic.LoadInt64(&hits) == before {
		t.Fatal("the retry after a failed search did not ask the provider again")
	}
}

func TestMusicLyricsFetchBadRequest(t *testing.T) {
	h, db := newTestHandler(t)
	enableLyrics(t, db)
	req := httptest.NewRequest(http.MethodPost, "/music/lyrics/fetch", strings.NewReader("track_id=0"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.musicLyricsFetch(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("track_id=0 should be 400, got %d", rr.Code)
	}
}

// TestMusicLyricsFetchForceBypassesDisabled pins the per-song toggle's
// contract: force=1 (an explicit user gesture from the transport's Lyrics
// button) fetches lyrics for that one track even while the global
// lyrics_enabled default is off; without force the gate still holds.
func TestMusicLyricsFetchForceBypassesDisabled(t *testing.T) {
	h, db := newTestHandler(t) // lyrics_enabled stays default-off
	id := insertMusicTrack(t, db, "My Song", "The Band", "The Album")

	var hits int64
	getBody := `{"id":42,"trackName":"My Song","artistName":"The Band","albumName":"The Album","syncedLyrics":"[00:01.00] hello","plainLyrics":"hello"}`
	srv := fakeLRCLIB(t, &hits, getBody, "[]")
	orig := lrcLibBaseURL
	lrcLibBaseURL = srv.URL
	defer func() { lrcLibBaseURL = orig }()

	// Plain request: gate holds, provider untouched.
	if _, data := postLyrics(t, h, id); data["synced_lyrics"] != nil && data["synced_lyrics"] != "" {
		t.Fatalf("gate should hold without force, got %v", data["synced_lyrics"])
	}
	if atomic.LoadInt64(&hits) != 0 {
		t.Fatalf("no-force request hit the provider (hits=%d)", atomic.LoadInt64(&hits))
	}

	// force=1: fetches and returns synced lyrics despite the disabled default.
	body := "track_id=" + url.QueryEscape(strconv.FormatInt(id, 10)) + "&force=1"
	req := httptest.NewRequest(http.MethodPost, "/music/lyrics/fetch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.musicLyricsFetch(rr, req)
	var out struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if s, _ := out.Data["synced_lyrics"].(string); !strings.Contains(s, "hello") {
		t.Fatalf("force=1 should return synced lyrics, got %v", out.Data)
	}
	if atomic.LoadInt64(&hits) == 0 {
		t.Fatal("force=1 should have queried the provider")
	}
}
