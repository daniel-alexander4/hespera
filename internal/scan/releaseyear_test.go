package scan

import (
	"context"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// A release year filled in for an album whose files carry none leaves the
// album findable by its tags: re-reading a file keeps the one album, with its
// match and its release year.
func TestRescanKeepsYearlessAlbumWithReleaseYear(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	lib := seedLibrary(t, db, "M", "music", root)
	s := New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)
	p := filepath.Join(root, "a.mp3")
	writeMinimalMP3(t, p, "AC/DC", "Back in Black", "Hells Bells", 1)
	ctx := context.Background()
	if err := s.ScanFiles(ctx, lib, []string{p}); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := db.QueryRow(`SELECT id FROM music_albums`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE music_albums SET match_status='matched', musicbrainz_id='rg', release_year=1980`); err != nil {
		t.Fatal(err)
	}
	if err := s.ScanFiles(ctx, lib, []string{p}); err != nil {
		t.Fatal(err)
	}
	var n, year int
	var id int64
	var rg string
	if err := db.QueryRow(`SELECT COUNT(*), id, release_year, musicbrainz_id FROM music_albums`).Scan(&n, &id, &year, &rg); err != nil {
		t.Fatal(err)
	}
	if n != 1 || id != before || year != 1980 || rg != "rg" {
		t.Fatalf("after a rescan: %d albums, id %d (was %d), release_year %d, match %q", n, id, before, year, rg)
	}
}
