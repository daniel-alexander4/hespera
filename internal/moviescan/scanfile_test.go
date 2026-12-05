package moviescan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// ScanFile gives a file the row the walk would, including for a symlink: the
// stored (size, mtime) are the link's own (Lstat), as the walk's DirEntry.Info
// always recorded them, so the walk's fast path keeps matching afterwards.
func TestScanFileMatchesTheWalkIncludingSymlinks(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	media := t.TempDir()
	root := filepath.Join(media, "Movies")
	if err := os.MkdirAll(filepath.Join(root, "Blender"), 0o755); err != nil {
		t.Fatal(err)
	}
	libID := seedLibrary(t, db, "movies", "movies", root)
	s := New(config.Config{MediaRoot: media}, db)

	real := filepath.Join(root, "Blender", "Sintel (2010).mp4")
	if err := os.WriteFile(real, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "Blender", "link.mp4")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks here")
	}

	id, err := s.ScanFile(ctx, libID, link)
	if err != nil || id == 0 {
		t.Fatalf("ScanFile = %d, %v", id, err)
	}
	var size int64
	var title string
	var year int
	if err := db.QueryRow("SELECT file_size_bytes, guessed_title, year FROM movie_files WHERE id=?", id).Scan(&size, &title, &year); err != nil {
		t.Fatal(err)
	}
	li, _ := os.Lstat(link)
	if size != li.Size() {
		t.Fatalf("stored size %d, want the link's own %d (the walk's DirEntry.Info)", size, li.Size())
	}
	if title != "Sintel" || year != 2010 {
		t.Fatalf("identity = %q %d", title, year)
	}

	// Inside the media folder but outside this library: another library's.
	_ = os.MkdirAll(filepath.Join(media, "TV"), 0o755)
	outside := filepath.Join(media, "TV", "Other (2001).mp4")
	_ = os.WriteFile(outside, []byte("x"), 0o644)
	if _, err := s.ScanFile(ctx, libID, outside); err == nil {
		t.Fatal("a file outside the library was scanned into it")
	}
}
