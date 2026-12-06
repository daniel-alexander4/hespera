package tvscan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// A changed file's rescan takes the file upsert's UPDATE arm, where SQLite
// leaves last_insert_rowid() at the connection's previous insert. The identity
// must still land on the rescanned file, never on whichever row that was.
func TestRescanOfAChangedFileWritesItsOwnIdentity(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	db.SetMaxOpenConns(1) // one connection, so the previous insert is deterministic
	media := t.TempDir()
	root := filepath.Join(media, "TV")
	libID := seedLibrary(t, db, "TV", "tv", root)
	s := New(config.Config{MediaRoot: media}, db)

	paths := map[string]string{}
	ids := map[string]int64{}
	for _, show := range []string{"Alpha", "Bravo", "Charlie"} {
		dir := filepath.Join(root, show)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, show+" S01E01.mp4")
		if err := os.WriteFile(p, []byte("not really a video "+show), 0o644); err != nil {
			t.Fatal(err)
		}
		id, err := s.ScanFile(ctx, libID, p)
		if err != nil {
			t.Fatalf("scan %s: %v", show, err)
		}
		paths[show], ids[show] = p, id
	}

	// Change Alpha's bytes so its rescan goes through the upsert, not the
	// unchanged fast path. The path is the same, so the identity it derives is
	// the same, and only a write onto the wrong row can move a title.
	if err := os.WriteFile(paths["Alpha"], []byte("Alpha, re-encoded and longer than before"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := s.ScanFile(ctx, libID, paths["Alpha"])
	if err != nil || id != ids["Alpha"] {
		t.Fatalf("rescan Alpha = %d, %v (want %d)", id, err, ids["Alpha"])
	}
	for show, fid := range ids {
		var title string
		if err := db.QueryRow(`SELECT guessed_title FROM tv_series_identities WHERE file_id=?`, fid).Scan(&title); err != nil {
			t.Fatalf("%s identity: %v", show, err)
		}
		if title != show {
			t.Errorf("file %d (%s) has guessed_title %q after Alpha's rescan", fid, show, title)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tv_series_identities`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("%d identity rows, want 3", n)
	}
}
