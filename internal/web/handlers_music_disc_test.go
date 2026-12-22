package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestUntaggedDiscSortsAsDiscOne: an album whose first track alone carries
// "disc 1" and whose other tracks have no disc tag (stored 0) — Judas Priest's
// Killing Machine on danlap. Track 1 sorted last on the album page and in every
// queue, so Play All started on track 2. A missing disc reads as disc 1.
func TestUntaggedDiscSortsAsDiscOne(t *testing.T) {
	h, db := newTestHandler(t)
	router := h.Router()
	libID, artistID, albumID, _ := seedMusicData(t, db) // "Track 1": track 1, disc 1
	for i, title := range []string{"Track 2", "Track 3"} {
		if _, err := db.Exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type) VALUES (?, ?, ?, ?, ?, 0, ?, 'audio/mpeg')`,
			libID, artistID, albumID, title, i+2, fmt.Sprintf("/test/track%d.mp3", i+2)); err != nil {
			t.Fatalf("insert track: %v", err)
		}
	}
	// A real disc 2 still comes after them.
	if _, err := db.Exec(`INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type) VALUES (?, ?, ?, 'Disc Two Opener', 1, 2, '/test/d2t1.mp3', 'audio/mpeg')`,
		libID, artistID, albumID); err != nil {
		t.Fatalf("insert disc 2 track: %v", err)
	}
	want := []string{"Track 1", "Track 2", "Track 3", "Disc Two Opener"}

	for _, q := range []string{
		fmt.Sprintf("source=album&album=%d", albumID),
		fmt.Sprintf("source=artist&artist=%d", artistID),
		fmt.Sprintf("source=all&library=%d", libID),
	} {
		_, titles := queueTitles(t, router, q)
		if fmt.Sprint(titles) != fmt.Sprint(want) {
			t.Fatalf("queue %s order = %v, want %v", q, titles, want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/music/album/%d", albumID), nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("album page: %d", rec.Code)
	}
	body := rec.Body.String()
	last := -1
	for _, title := range want {
		at := strings.Index(body, ">"+title)
		if at < 0 {
			t.Fatalf("album page lacks %q", title)
		}
		if at < last {
			t.Fatalf("album page lists %q out of order (want %v)", title, want)
		}
		last = at
	}
}
