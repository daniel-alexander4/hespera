package photoscan

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// insertPhotoRow adds a photos row; present writes the file first and gives the
// row its real (size, mtime) so the scan's fast path counts it.
func insertPhotoRow(t *testing.T, db *sql.DB, libID int64, path string, present bool) int64 {
	t.Helper()
	size, mtime := int64(1), int64(1)
	if present {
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
		size, mtime = info.Size(), info.ModTime().UTC().Unix()
	}
	res, err := db.Exec(`INSERT INTO photos (library_id, abs_path, kind, file_size_bytes, mtime_unix) VALUES (?, ?, 'image', ?, ?)`,
		libID, path, size, mtime)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func photoExists(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM photos WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestScanPhotosUnderSymlinkedRootPrunes(t *testing.T) {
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
	libID := seedLibrary(t, db, "photos", "home_media", link)
	keep := insertPhotoRow(t, db, libID, filepath.Join(real, "2021", "a.jpg"), true)
	gone := insertPhotoRow(t, db, libID, filepath.Join(real, "2021", "b.jpg"), false)

	s := New(config.Config{MediaRoot: media, DataDir: t.TempDir()}, db)
	if err := s.ScanPhotos(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanPhotos: %v", err)
	}
	if photoExists(t, db, gone) {
		t.Fatal("deleted file's row survived a scan under a symlinked root")
	}
	if !photoExists(t, db, keep) {
		t.Fatal("present file's row was pruned")
	}
}

func TestScanPhotosSkipsUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "photos", "home_media", root)
	insertPhotoRow(t, db, libID, filepath.Join(root, "2021", "a.jpg"), true)
	locked := filepath.Join(root, "2022")
	lockedRow := insertPhotoRow(t, db, libID, filepath.Join(locked, "c.jpg"), true)
	gone := insertPhotoRow(t, db, libID, filepath.Join(root, "2021", "b.jpg"), false)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	s := New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)
	if err := s.ScanPhotos(context.Background(), 0, libID); err != nil {
		t.Fatalf("ScanPhotos aborted on one unreadable dir: %v", err)
	}
	if photoExists(t, db, gone) {
		t.Fatal("the rest of the library did not prune")
	}
	if !photoExists(t, db, lockedRow) {
		t.Fatal("row under the unreadable dir was pruned")
	}
}

func TestPruneMissingPhotosKeepsSkippedDirs(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	libID := seedLibrary(t, db, "photos", "home_media", root)
	skippedDir := filepath.Join(root, "unread")
	under := insertPhotoRow(t, db, libID, filepath.Join(skippedDir, "a.jpg"), false)
	other := insertPhotoRow(t, db, libID, filepath.Join(root, "b.jpg"), false)

	s := New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)
	if err := s.pruneMissingFiles(context.Background(), libID, root, skippedDir); err != nil {
		t.Fatal(err)
	}
	if !photoExists(t, db, under) {
		t.Fatal("row under a skipped dir was pruned")
	}
	if photoExists(t, db, other) {
		t.Fatal("row outside the skipped dir was not pruned")
	}
}
