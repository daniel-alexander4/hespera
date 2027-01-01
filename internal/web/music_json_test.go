package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera"
	"hespera/internal/config"
)

func getMusic(t *testing.T, h *Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, rec.Code, rec.Body)
	}
	return rec
}

// The sample files under roku/test/data are what the Roku app's tests parse, so
// a renamed or dropped field fails here first. Rewrite them with
// UPDATE_ROKU_DATA=1 go test ./internal/web -run JSONContract
func TestMusicJSONContract(t *testing.T) {
	h, db := newTestHandler(t)
	libID, artistID, albumID, trackID := seedMusicData(t, db)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`UPDATE music_tracks SET title='Test Song'`)
	exec(`UPDATE music_albums SET art_path='/x/a.jpg'`)
	exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type) VALUES (?, ?, ?, 'Track 2', 2, 1, '/test/track2.flac', 'audio/flac')`, libID, artistID, albumID)
	exec(`INSERT INTO play_history (track_id, library_id, artist_id, album_id, played_ms, completed, source) VALUES (?, ?, ?, ?, 60000, 1, 'page')`, trackID, libID, artistID, albumID)
	exec(`INSERT INTO playlists (name) VALUES ('Sunday')`)
	exec(`INSERT INTO playlist_tracks (playlist_id, track_id, position) VALUES (1, ?, 1)`, trackID)
	exec(`INSERT INTO music_albums (library_id, artist_id, album_artist_id, title, year, is_compilation) VALUES (?, ?, ?, 'Hits', 2001, 1)`, libID, artistID, artistID)
	exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type) VALUES (?, ?, 2, 'Hit', 1, 1, '/test/hit.mp3', 'audio/mpeg')`, libID, artistID)

	// The front page mixes in the other media, as cards that open a section.
	exec(`INSERT INTO libraries (id, name, type, root_path) VALUES (50, 'Films', 'movies', '/films')`)
	exec(`INSERT INTO movie_files (library_id, abs_path, guessed_title, tmdb_id, match_status) VALUES (50, '/films/f.mkv', 'Film', 603, 'matched')`)

	checkRokuData(t, h, map[string]string{
		"front":   "/",
		"home":    "/music",
		"artists": "/music?grid=1&page=1",
		"albums":  "/music/albums",
		"artist":  "/music/artist/1",
		"album":   "/music/album/1",
		"queue":   "/music/queue?album=1",
		"search":  "/search?q=test&limit=5",
	})
}

// checkRokuData compares each page's JSON with its sample file, or writes the
// file under UPDATE_ROKU_DATA.
func checkRokuData(t *testing.T, h *Handler, pages map[string]string) {
	t.Helper()
	for name, path := range pages {
		rec := getMusic(t, h, path, "Accept", "application/json")
		var got bytes.Buffer
		if err := json.Indent(&got, bytes.TrimSpace(rec.Body.Bytes()), "", "  "); err != nil {
			t.Fatalf("%s is not JSON: %v: %.200s", path, err, rec.Body)
		}
		got.WriteByte('\n')
		if strings.Contains(got.String(), "null") {
			t.Errorf("%s: a null, where the app expects a list or a string:\n%s", path, got.String())
		}
		file := filepath.Join("..", "..", "roku", "test", "data", name+".json")
		if os.Getenv("UPDATE_ROKU_DATA") != "" {
			if err := os.WriteFile(file, got.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != string(want) {
			t.Errorf("%s no longer matches %s, which the Roku app reads.\ngot:\n%s\nwant:\n%s", path, file, got.String(), want)
		}
	}
}

// grid_pager.js asks with X-Requested-With and puts the answer straight into
// the page, so that header must keep getting cards.
func TestMusicPagesStayHTMLForTheBrowser(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t)
	// The shipped templates: the stub set has no artist-cards fragment.
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	<-h.displayBootDone
	seedMusicData(t, db)
	seedRokuShow(t, db)
	for _, path := range []string{"/", "/music", "/music?grid=1&page=1", "/music/albums", "/music/artist/1", "/music/album/1", "/tv", "/tv?grid=1&page=1", "/tv/series/849", "/tv/season/?series=849&season=1", "/tv/player?file=1"} {
		for _, header := range [][]string{
			{"X-Requested-With", "XMLHttpRequest"},
			{"Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"},
		} {
			rec := getMusic(t, h, path, header...)
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("GET %s with %v: Content-Type %q, want HTML", path, header, ct)
			}
		}
	}
}

// An empty list is [], never null: the app walks every list it is given.
func TestMusicJSONEmptyLists(t *testing.T) {
	h, db := newTestHandler(t)
	check := func(when string, paths ...string) {
		t.Helper()
		for _, path := range paths {
			rec := getMusic(t, h, path, "Accept", "application/json")
			if strings.Contains(rec.Body.String(), "null") || !json.Valid(rec.Body.Bytes()) {
				t.Errorf("GET %s with %s: %s", path, when, rec.Body)
			}
		}
	}
	check("no music library", "/", "/music", "/music/albums")
	// The artists grid must keep its own shape: the home's crashed the app.
	if body := getMusic(t, h, "/music?grid=1&page=1", "Accept", "application/json").Body.String(); !strings.Contains(body, `"cards":[]`) {
		t.Errorf("the artists page with no music library: %s", body)
	}
	seedMusicData(t, db)
	check("no TV library", "/tv", "/tv?grid=1&page=1")
	check("nothing played, no playlists, no compilations", "/", "/music", "/music/artist/1")
}

func TestMusicQueueLimit(t *testing.T) {
	h, db := newTestHandler(t)
	libID, artistID, albumID, _ := seedMusicData(t, db)
	for _, title := range []string{"Two", "Three", "Four"} {
		if _, err := db.Exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, abs_path) VALUES (?, ?, ?, ?, ?)`,
			libID, artistID, albumID, title, "/test/"+title); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]int{
		"":          4,
		"&limit=2":  2,
		"&limit=9":  4,
		"&limit=0":  4,
		"&limit=-1": 4,
		"&limit=x":  4,
	} {
		rec := getMusic(t, h, "/music/queue?source=all&shuffle=1"+query)
		var got struct {
			Tracks []struct {
				ID int64 `json:"id"`
			} `json:"tracks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Tracks) != want {
			t.Errorf("limit %q: %d songs, want %d", query, len(got.Tracks), want)
		}
	}
}
