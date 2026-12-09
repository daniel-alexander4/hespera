package scan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// insertPresentTrack writes a file at path and a row whose (size, mtime) match
// it, so the scan's unchanged fast path counts it without a tag read.
func insertPresentTrack(t *testing.T, db *sql.DB, libID, artistID, albumID int64, path string) int64 {
	t.Helper()
	id := insertTrack(t, db, libID, artistID, albumID, path, 1, "", true)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE music_tracks SET mtime_unix=? WHERE id=?", info.ModTime().UTC().Unix(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func trackExists(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM music_tracks WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// TestScanMusicUnderSymlinkedRootPrunes: rows store symlink-resolved paths, so
// a library whose root is a symlink must walk and prune by the resolved root —
// otherwise the walk never descends it and prune never matches a row.
func TestScanMusicUnderSymlinkedRootPrunes(t *testing.T) {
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
	libID := seedLibrary(t, db, "music", "music", link)
	artistID, albumID := seedArtistAlbum(t, db, libID)
	keep := insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(real, "keep.mp3"))
	gone := insertTrack(t, db, libID, artistID, albumID, filepath.Join(real, "gone.mp3"), 1, "", false)

	s := New(config.Config{MediaRoot: media, DataDir: t.TempDir()}, db)
	if err := s.ScanMusic(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanMusic: %v", err)
	}
	if trackExists(t, db, gone) {
		t.Fatal("deleted file's row survived a scan under a symlinked root — prune never matched")
	}
	if !trackExists(t, db, keep) {
		t.Fatal("present file's row was pruned")
	}
}

// TestScanMusicSkipsUnreadableDir: one unreadable folder must not abort the
// whole scan; the rest of the library still prunes, and the folder's own rows
// (unknown, not missing) are kept.
func TestScanMusicSkipsUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "music", "music", root)
	artistID, albumID := seedArtistAlbum(t, db, libID)
	insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(root, "ok", "keep.mp3"))
	locked := filepath.Join(root, "locked")
	lockedRow := insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(locked, "a.mp3"))
	gone := insertTrack(t, db, libID, artistID, albumID, filepath.Join(root, "ok", "gone.mp3"), 1, "", false)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	s := New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)
	if err := s.ScanMusic(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanMusic aborted on one unreadable dir: %v", err)
	}
	if trackExists(t, db, gone) {
		t.Fatal("the rest of the library did not prune")
	}
	if !trackExists(t, db, lockedRow) {
		t.Fatal("row under the unreadable dir was pruned")
	}
}

// TestPruneMissingTracksKeepsSkippedDirs: a row under a dir the walk could not
// read is never pruned, even when its file stats as absent.
func TestPruneMissingTracksKeepsSkippedDirs(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "music", "music", root)
	artistID, albumID := seedArtistAlbum(t, db, libID)
	skippedDir := filepath.Join(root, "unread")
	under := insertTrack(t, db, libID, artistID, albumID, filepath.Join(skippedDir, "a.mp3"), 1, "", false)
	other := insertTrack(t, db, libID, artistID, albumID, filepath.Join(root, "b.mp3"), 1, "", false)

	s := New(config.Config{MediaRoot: root}, db)
	if err := s.pruneMissingTracks(context.Background(), libID, root, skippedDir); err != nil {
		t.Fatal(err)
	}
	if !trackExists(t, db, under) {
		t.Fatal("row under a skipped dir was pruned")
	}
	if trackExists(t, db, other) {
		t.Fatal("row outside the skipped dir was not pruned")
	}
}

// TestScanMusicIgnoresDotfiles: a crash-orphaned integrity-repair temp keeps
// its media extension; the walk must never index it (nor AppleDouble ._x.mp3).
func TestScanMusicIgnoresDotfiles(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "music", "music", root)
	artistID, albumID := seedArtistAlbum(t, db, libID)
	insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(root, "keep.mp3"))
	insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(root, ".hespera-repair-keep.mp3"))
	// A hidden folder (.Trash, .stfolder) is never walked.
	insertPresentTrack(t, db, libID, artistID, albumID, filepath.Join(root, ".Trash-1000", "files", "gone.mp3"))
	res, err := db.Exec("INSERT INTO scan_jobs (library_id, job_type, status, progress_current, progress_total, created_at) VALUES (?, 'music_scan', 'running', 0, 0, datetime('now'))", libID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, _ := res.LastInsertId()

	s := New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)
	if err := s.ScanMusic(context.Background(), jobID, libID); err != nil {
		t.Fatalf("ScanMusic: %v", err)
	}
	var total int
	if err := db.QueryRow("SELECT progress_total FROM scan_jobs WHERE id=?", jobID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("walk enumerated %d audio files, want 1 (the dotfile must be skipped)", total)
	}
}
