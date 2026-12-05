package tvscan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

func TestScanFileRecordsOneFileTheWayTheWalkWould(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	media := t.TempDir()
	root := filepath.Join(media, "TV")
	course := filepath.Join(root, "MIT OpenCourseWare", "MIT 18.06 Linear Algebra [MIT18.06S05_MP4]")
	if err := os.MkdirAll(course, 0o755); err != nil {
		t.Fatal(err)
	}
	libID := seedLibrary(t, db, "TV", "tv", root)
	moviesID := seedLibrary(t, db, "Movies", "movies", filepath.Join(media, "Movies"))
	lecture := filepath.Join(course, "01 - The Geometry of Linear Equations.mp4")
	if err := os.WriteFile(lecture, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(config.Config{MediaRoot: media}, db)

	id, err := s.ScanFile(ctx, libID, lecture)
	if err != nil || id == 0 {
		t.Fatalf("ScanFile = %d, %v", id, err)
	}
	var status, title string
	var size int64
	if err := db.QueryRow(`SELECT i.status, i.guessed_title, f.file_size_bytes FROM tv_series_files f
JOIN tv_series_identities i ON i.file_id = f.id WHERE f.id=?`, id).Scan(&status, &title, &size); err != nil {
		t.Fatal(err)
	}
	if status != "unmatched" || title != "" || size != int64(len("not really a video")) {
		t.Fatalf("row: status %q title %q size %d", status, title, size)
	}
	// The row is one KeepLocal can take.
	if sid, err := KeepLocal(ctx, db, "MIT 18.06 Linear Algebra", []int64{id}); err != nil || !IsLocalSeries(sid) {
		t.Fatalf("KeepLocal = %q, %v", sid, err)
	}
	// Again: the same row, and the keep survives it.
	if again, err := s.ScanFile(ctx, libID, lecture); err != nil || again != id {
		t.Fatalf("second ScanFile = %d, %v; want %d", again, err, id)
	}
	if err := db.QueryRow(`SELECT status FROM tv_series_identities WHERE file_id=?`, id).Scan(&status); err != nil || status != "matched" {
		t.Fatalf("a rescan undid the keep: %q, %v", status, err)
	}

	outside := filepath.Join(media, "elsewhere.mp4")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanFile(ctx, libID, outside); err == nil {
		t.Fatal("a file outside the library was scanned")
	}
	// A file inside a movies library's own root: only the library's type
	// refuses it.
	film := filepath.Join(media, "Movies", "Film.mp4")
	if err := os.MkdirAll(filepath.Dir(film), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(film, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanFile(ctx, moviesID, film); err == nil {
		t.Fatal("a movies library was scanned as TV")
	}
}

func TestLocalEpisodeTitleDropsATrailingTag(t *testing.T) {
	for in, want := range map[string]string{
		"/tv/Prelinger Archives/1946 - Doctor in Industry [Doctorin1946].mp4": "1946 - Doctor in Industry",
		"/tv/Show/Episode 3 [1080p].mkv":                                      "Episode 3",
		"/tv/Show/[Group] Episode 3.mkv":                                      "[Group] Episode 3",
		"/tv/Show/Notes [part one].mkv":                                       "Notes [part one]",
		"/tv/Show/[only].mkv":                                                 "[only]",
	} {
		if got := LocalEpisodeTitle(in); got != want {
			t.Errorf("LocalEpisodeTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
