package moviescan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// The Classic film shorts library (TV) sits inside the Classic films one: the
// movie scan never walks into it, so its parts are never also films.
func TestScanMoviesSkipsAnotherLibrarysFolder(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	root := filepath.Join(media, "Free Resources", "Classic Films")
	shorts := filepath.Join(root, "Shorts")
	if err := os.MkdirAll(filepath.Join(shorts, "Three Stooges"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(root, "Nosferatu (1922).mp4"), filepath.Join(shorts, "Three Stooges", "part1.mp4")} {
		if err := os.WriteFile(p, make([]byte, 4096), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	libID := seedLibrary(t, db, "Classic Films", "movies", root)
	seedLibrary(t, db, "Classic film shorts", "tv", shorts)
	s := New(config.Config{MediaRoot: media}, db)
	if err := s.ScanMovies(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanMovies: %v", err)
	}
	var films, parts int
	db.QueryRow("SELECT COUNT(*) FROM movie_files WHERE library_id=? AND abs_path LIKE '%Nosferatu%'", libID).Scan(&films)
	db.QueryRow("SELECT COUNT(*) FROM movie_files WHERE abs_path LIKE '%part1%'").Scan(&parts)
	if films != 1 || parts != 0 {
		t.Fatalf("films %d (want 1), shorts' parts ingested as films %d (want 0)", films, parts)
	}
}
