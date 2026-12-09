package moviescan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// presentMovieFile writes a file and a row whose (size, mtime) match it, so
// the scan's unchanged fast path counts it without a probe.
func presentMovieFile(t *testing.T, db *sql.DB, libID int64, path string) int64 {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return insertMovieFileSig(t, db, libID, path, info.Size(), info.ModTime().UTC().Unix(), false)
}

func movieRowExists(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM movie_files WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestScanMoviesUnderSymlinkedRootPrunes(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	real := filepath.Join(media, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(media, "lib")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	libID := seedLibrary(t, db, "movies", "movies", link)
	keep := presentMovieFile(t, db, libID, filepath.Join(real, "Film (2001)", "Film (2001).mkv"))
	gone := insertMovieFileSig(t, db, libID, filepath.Join(real, "Other (2002)", "Other (2002).mkv"), 1, 1, false)

	s := New(config.Config{MediaRoot: media}, db)
	if err := s.ScanMovies(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanMovies: %v", err)
	}
	if movieRowExists(t, db, gone) {
		t.Fatal("deleted file's row survived a scan under a symlinked root")
	}
	if !movieRowExists(t, db, keep) {
		t.Fatal("present file's row was pruned")
	}
}

func TestScanMoviesSkipsUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "movies", "movies", root)
	presentMovieFile(t, db, libID, filepath.Join(root, "A (2001)", "A (2001).mkv"))
	locked := filepath.Join(root, "B (2002)")
	lockedRow := presentMovieFile(t, db, libID, filepath.Join(locked, "B (2002).mkv"))
	gone := insertMovieFileSig(t, db, libID, filepath.Join(root, "C (2003)", "C (2003).mkv"), 1, 1, false)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.ScanMovies(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanMovies aborted on one unreadable dir: %v", err)
	}
	if movieRowExists(t, db, gone) {
		t.Fatal("the rest of the library did not prune")
	}
	if !movieRowExists(t, db, lockedRow) {
		t.Fatal("row under the unreadable dir was pruned")
	}
}

func TestPruneMissingMovieFilesKeepsSkippedDirs(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "movies", "movies", root)
	skippedDir := filepath.Join(root, "unread")
	under := insertMovieFileSig(t, db, libID, filepath.Join(skippedDir, "a.mkv"), 1, 1, false)
	other := insertMovieFileSig(t, db, libID, filepath.Join(root, "b.mkv"), 1, 1, false)

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.pruneMissingFiles(context.Background(), libID, root, skippedDir); err != nil {
		t.Fatal(err)
	}
	if !movieRowExists(t, db, under) {
		t.Fatal("row under a skipped dir was pruned")
	}
	if movieRowExists(t, db, other) {
		t.Fatal("row outside the skipped dir was not pruned")
	}
}

func TestScanMoviesIgnoresDotfiles(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "movies", "movies", root)
	presentMovieFile(t, db, libID, filepath.Join(root, "Film (2001)", "Film (2001).mkv"))
	presentMovieFile(t, db, libID, filepath.Join(root, "Film (2001)", ".hespera-repair-Film (2001).mkv"))
	// A free add's download in progress: a hidden folder, never walked.
	presentMovieFile(t, db, libID, filepath.Join(root, "Classic Films", ".hespera-dl-123", "film.mp4"))
	res, err := db.Exec("INSERT INTO scan_jobs (library_id, job_type, status, progress_current, progress_total, created_at) VALUES (?, 'movie_scan', 'running', 0, 0, datetime('now'))", libID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, _ := res.LastInsertId()

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.ScanMovies(context.Background(), jobID, libID); err != nil {
		t.Fatalf("ScanMovies: %v", err)
	}
	var cur int
	if err := db.QueryRow("SELECT progress_current FROM scan_jobs WHERE id=?", jobID).Scan(&cur); err != nil {
		t.Fatal(err)
	}
	if cur != 1 {
		t.Fatalf("ingested %d video files, want 1 (dotfile must be skipped)", cur)
	}
}
