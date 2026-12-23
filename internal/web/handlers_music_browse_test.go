package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// /music/browse-artists lists exactly the artists the Artists tab does: an
// album artist of a non-compilation album, never an artist heard only on a
// compilation.
func TestMusicBrowseArtists(t *testing.T) {
	h, db := newTestHandler(t)
	libID, ownID, _, _ := seedMusicData(t, db)
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	va := exec(`INSERT INTO music_artists (library_id, name) VALUES (?, 'Various Artists')`, libID)
	guest := exec(`INSERT INTO music_artists (library_id, name) VALUES (?, 'Only On A Compilation')`, libID)
	comp := exec(`INSERT INTO music_albums (library_id, artist_id, album_artist_id, title, year, is_compilation) VALUES (?, ?, ?, 'Hits', 2001, 1)`, libID, va, va)
	exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type) VALUES (?, ?, ?, 'Guest Song', 1, 1, '/test/hits/1.mp3', 'audio/mpeg')`, libID, guest, comp)

	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/music/browse-artists", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		ArtistIDs []int64 `json:"artistIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	if len(got.ArtistIDs) != 1 || got.ArtistIDs[0] != ownID {
		t.Fatalf("artistIds = %v, want only the album artist %d (not VA %d, not the compilation-only %d)", got.ArtistIDs, ownID, va, guest)
	}

	rec = httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/music/browse-artists", nil))
	if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusForbidden {
		t.Fatalf("POST status %d, want 405", rec.Code)
	}
}
