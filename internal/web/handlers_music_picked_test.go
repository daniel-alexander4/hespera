package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// The songs of an album the library holds only a few of are picks: they are in
// Most Popular and the instant mixes with no play counts at all. An album with
// more songs, or one artist's song on a full compilation, is not a pick.
func TestPickedAlbumSongsArePopular(t *testing.T) {
	h, db := newTestHandler(t)
	add := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	lib := add("INSERT INTO libraries (name, type, root_path) VALUES ('M', 'music', '/m')")
	artist := func(name string) int64 {
		return add("INSERT INTO music_artists (library_id, name) VALUES (?, ?)", lib, name)
	}
	album := func(title string, by int64) int64 {
		return add("INSERT INTO music_albums (library_id, artist_id, title) VALUES (?, ?, ?)", lib, by, title)
	}
	tracks := func(by, on int64, n int) (ids []int64) {
		for i := range n {
			s := fmt.Sprintf("Song %d-%d-%d", by, on, i)
			ids = append(ids, add("INSERT INTO music_tracks (library_id, artist_id, album_id, title, abs_path) VALUES (?, ?, ?, ?, ?)", lib, by, on, s, "/m/"+s))
		}
		return ids
	}
	c, d := artist("C"), artist("D")
	picks := tracks(c, album("Picked", c), popularPickedAlbumMaxTracks)
	tracks(c, album("Kept whole", c), popularPickedAlbumMaxTracks+1)
	various := album("Various", d)
	tracks(c, various, 1)
	tracks(d, various, 5)

	for _, src := range []string{"source=popular", fmt.Sprintf("source=mix&artist=%d", c)} {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/music/queue?%s&library=%d", src, lib), nil))
		var got struct {
			Tracks []struct {
				ID int64 `json:"id"`
			} `json:"tracks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %d %v", src, rec.Code, err)
		}
		var ids []int64
		for _, tr := range got.Tracks {
			ids = append(ids, tr.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, picks) {
			t.Errorf("%s queued %v, want only the picked album's %v", src, ids, picks)
		}
	}
}
