package match

import (
	"context"
	"testing"
)

// An album with a placeholder for its artist or title is never looked up.
func TestMatchAlbumSkipsPlaceholders(t *testing.T) {
	for _, tc := range []struct{ artist, title string }{
		{"Unknown Artist", "Greatest Hits"},
		{"Somebody", "Unknown Album"},
	} {
		db := openTestDB(t)
		mb, asked := nameMB(t, mbNamed{id: "x", name: tc.artist, album: tc.title})
		m := &Matcher{db: db, mb: mb, caa: noArt(t)}
		libID, arID := seedLibArtist(t, db, tc.artist)
		id := seedAlbumRow(t, db, libID, arID, tc.title, 0, "", "", "")
		if err := m.matchAlbum(context.Background(), id, tc.title, tc.artist, 0); err != nil {
			t.Fatal(err)
		}
		var status string
		_ = db.QueryRow(`SELECT match_status FROM music_albums WHERE id=?`, id).Scan(&status)
		if status != "unmatched" || len(asked()) != 0 {
			t.Errorf("%s / %s: %q after %d requests, want unmatched and none", tc.artist, tc.title, status, len(asked()))
		}
	}
}
