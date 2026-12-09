package tvscan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// presentTVFile writes a file and a row whose (size, mtime) match it, so the
// scan's unchanged fast path counts it without a probe.
func presentTVFile(t *testing.T, db *sql.DB, libID int64, path string) int64 {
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
	return insertTVFile(t, db, libID, path, info.Size(), info.ModTime().UTC().Unix(), false)
}

func tvRowExists(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM tv_series_files WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// symlinkedLibrary makes media/real and a library root media/lib -> real.
func symlinkedLibrary(t *testing.T) (media, real, link string) {
	t.Helper()
	media = t.TempDir()
	real = filepath.Join(media, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(media, "lib")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	return media, real, link
}

// TestScanTVUnderSymlinkedRootPrunes: rows store resolved paths, so a library
// whose root is a symlink must walk and prune by the resolved root.
func TestScanTVUnderSymlinkedRootPrunes(t *testing.T) {
	db := openTestDB(t)
	media, real, link := symlinkedLibrary(t)
	libID := seedLibrary(t, db, "tv", "tv", link)
	keep := presentTVFile(t, db, libID, filepath.Join(real, "Show", "Season 01", "Show S01E01.mkv"))
	gone := insertTVFile(t, db, libID, filepath.Join(real, "Show", "Season 01", "Show S01E02.mkv"), 1, 1, false)

	s := New(config.Config{MediaRoot: media}, db)
	if err := s.ScanTV(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanTV: %v", err)
	}
	if tvRowExists(t, db, gone) {
		t.Fatal("deleted file's row survived a scan under a symlinked root")
	}
	if !tvRowExists(t, db, keep) {
		t.Fatal("present file's row was pruned")
	}
}

// TestScanTVDirsUnderSymlinkedRoot: a series' show folder (a resolved path,
// from its rows) must be in scope under a symlinked library root.
func TestScanTVDirsUnderSymlinkedRoot(t *testing.T) {
	db := openTestDB(t)
	media, real, link := symlinkedLibrary(t)
	libID := seedLibrary(t, db, "tv", "tv", link)
	show := filepath.Join(real, "Show")
	presentTVFile(t, db, libID, filepath.Join(show, "Season 01", "Show S01E01.mkv"))
	gone := insertTVFile(t, db, libID, filepath.Join(show, "Season 01", "Show S01E02.mkv"), 1, 1, false)

	s := New(config.Config{MediaRoot: media}, db)
	if err := s.ScanTVDirs(context.Background(), 0, libID, []string{show}); err != nil {
		t.Fatalf("ScanTVDirs rejected the show folder: %v", err)
	}
	if tvRowExists(t, db, gone) {
		t.Fatal("deleted episode's row survived a series scan")
	}
}

// TestScanTVSkipsUnreadableDir: one unreadable folder must not abort the scan;
// the rest still prunes and the folder's rows are kept.
func TestScanTVSkipsUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "tv", "tv", root)
	presentTVFile(t, db, libID, filepath.Join(root, "A", "A S01E01.mkv"))
	locked := filepath.Join(root, "B")
	lockedRow := presentTVFile(t, db, libID, filepath.Join(locked, "B S01E01.mkv"))
	gone := insertTVFile(t, db, libID, filepath.Join(root, "A", "A S01E02.mkv"), 1, 1, false)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.ScanTV(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanTV aborted on one unreadable dir: %v", err)
	}
	if tvRowExists(t, db, gone) {
		t.Fatal("the rest of the library did not prune")
	}
	if !tvRowExists(t, db, lockedRow) {
		t.Fatal("row under the unreadable dir was pruned")
	}
}

// TestPruneMissingFilesKeepsSkippedDirs: a row under a dir the walk could not
// read is never pruned, even when its file stats as absent.
func TestPruneMissingFilesKeepsSkippedDirs(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "tv", "tv", root)
	skippedDir := filepath.Join(root, "unread")
	under := insertTVFile(t, db, libID, filepath.Join(skippedDir, "a.mkv"), 1, 1, false)
	other := insertTVFile(t, db, libID, filepath.Join(root, "b.mkv"), 1, 1, false)

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.pruneMissingFiles(context.Background(), libID, root, skippedDir); err != nil {
		t.Fatal(err)
	}
	if !tvRowExists(t, db, under) {
		t.Fatal("row under a skipped dir was pruned")
	}
	if tvRowExists(t, db, other) {
		t.Fatal("row outside the skipped dir was not pruned")
	}
}

// TestScanTVIgnoresDotfiles: a crash-orphaned .hespera-repair-<name>.mkv is
// neither counted nor ingested.
func TestScanTVIgnoresDotfiles(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "tv", "tv", root)
	presentTVFile(t, db, libID, filepath.Join(root, "Show", "Show S01E01.mkv"))
	presentTVFile(t, db, libID, filepath.Join(root, "Show", ".hespera-repair-Show S01E01.mkv"))
	// A free add's download in progress: a hidden folder, never walked.
	presentTVFile(t, db, libID, filepath.Join(root, "Show", ".hespera-dl-123", "Show S01E02.mkv"))
	res, err := db.Exec("INSERT INTO scan_jobs (library_id, job_type, status, progress_current, progress_total, created_at) VALUES (?, 'tv_scan', 'running', 0, 0, datetime('now'))", libID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, _ := res.LastInsertId()

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.ScanTV(context.Background(), jobID, libID); err != nil {
		t.Fatalf("ScanTV: %v", err)
	}
	var cur, total int
	if err := db.QueryRow("SELECT progress_current, progress_total FROM scan_jobs WHERE id=?", jobID).Scan(&cur, &total); err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Errorf("counted %d video files, want 1 (dotfile must be skipped)", total)
	}
	if cur != 1 {
		t.Errorf("ingested %d video files, want 1 (dotfile must be skipped)", cur)
	}
}

// TestScanTVDirsAcceptsUnresolvedDir: a show folder named through the
// library's symlinked root resolves into scope rather than being refused.
func TestScanTVDirsAcceptsUnresolvedDir(t *testing.T) {
	db := openTestDB(t)
	media, real, link := symlinkedLibrary(t)
	libID := seedLibrary(t, db, "tv", "tv", link)
	presentTVFile(t, db, libID, filepath.Join(real, "Show", "Season 01", "Show S01E01.mkv"))

	s := New(config.Config{MediaRoot: media}, db)
	if err := s.ScanTVDirs(context.Background(), 0, libID, []string{filepath.Join(link, "Show")}); err != nil {
		t.Fatalf("ScanTVDirs refused a show folder named through the symlinked root: %v", err)
	}
}
