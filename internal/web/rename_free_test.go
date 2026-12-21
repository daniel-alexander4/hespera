package web

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hespera/internal/video"
)

// freeRenameFixture lays out a pre-v0.85.0 media folder: an "Open Media"
// folder holding a book and a film with their libraries and rows, a sprite
// folder for the film, and a library of the user's own whose folder merely
// starts with the same words.
type freeRenameFixture struct {
	h                    *Handler
	oldDir, newDir       string
	bookID, filmID       int64
	bookLib, filmLib     int64
	ownLib               int64
	ownRoot, ownBook     string
	oldSprites           string
	filmMtime, filmBytes int64
}

func newFreeRenameFixture(t *testing.T) *freeRenameFixture {
	t.Helper()
	h := newOpenMediaHandler(t)
	if _, err := h.db.Exec("DELETE FROM app_settings WHERE key=?", freeFolderRenamedKey); err != nil {
		t.Fatal(err)
	}
	f := &freeRenameFixture{h: h,
		oldDir: filepath.Join(h.cfg.MediaRoot, oldFreeDir),
		newDir: filepath.Join(h.cfg.MediaRoot, openMediaDir)}
	lib := func(name, typ, root, coll string) int64 {
		res, err := h.db.Exec("INSERT INTO libraries (name, type, root_path, collection) VALUES (?, ?, ?, ?)", name, typ, root, coll)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	books := filepath.Join(f.oldDir, "Free Books")
	films := filepath.Join(f.oldDir, "Open Movies")
	f.bookLib = lib("Free books", "books", books, "books")
	f.filmLib = lib("Open movies", "movies", films, "movies")
	book := filepath.Join(books, "Austen", "Emma (pg158).epub")
	film := filepath.Join(films, "Sintel (2010).mp4")
	writeFile(t, book, "epub")
	writeFile(t, film, "mp4")
	f.ownRoot = filepath.Join(h.cfg.MediaRoot, "Open Media Extra")
	f.ownBook = filepath.Join(f.ownRoot, "Mine.pdf")
	writeFile(t, f.ownBook, "pdf")
	f.ownLib = lib("Extra", "books", f.ownRoot, "")

	res, err := h.db.Exec("INSERT INTO books (library_id, abs_path, title) VALUES (?, ?, 'Emma')", f.bookLib, book)
	if err != nil {
		t.Fatal(err)
	}
	f.bookID, _ = res.LastInsertId()
	if _, err := h.db.Exec("INSERT INTO book_reading_progress (book_id, spine_index) VALUES (?, 7)", f.bookID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("INSERT INTO books (library_id, abs_path, title) VALUES (?, ?, 'Mine')", f.ownLib, f.ownBook); err != nil {
		t.Fatal(err)
	}
	f.filmMtime, f.filmBytes = 1700000000, 3
	res, err = h.db.Exec("INSERT INTO movie_files (library_id, abs_path, mtime_unix, file_size_bytes) VALUES (?, ?, ?, ?)",
		f.filmLib, film, f.filmMtime, f.filmBytes)
	if err != nil {
		t.Fatal(err)
	}
	f.filmID, _ = res.LastInsertId()
	f.oldSprites = filepath.Join(h.trickplayCacheRoot(), video.TrickplayKey(film, time.Unix(f.filmMtime, 0), f.filmBytes))
	writeFile(t, filepath.Join(f.oldSprites, "manifest.json"), "{}")
	return f
}

func pathOf(t *testing.T, f *freeRenameFixture, table, col string, id int64) string {
	t.Helper()
	var p string
	if err := f.h.db.QueryRow("SELECT "+col+" FROM "+table+" WHERE id=?", id).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The folder is renamed and every path follows it: libraries, files, the
// film's preview sprites. Ids, progress and a folder of the user's own that
// only starts with the same words are untouched.
func TestRenameFreeFolderMovesFolderAndPaths(t *testing.T) {
	f := newFreeRenameFixture(t)
	f.h.renameFreeFolder(context.Background())

	if _, err := os.Stat(f.oldDir); !os.IsNotExist(err) {
		t.Fatalf("the old folder is still there: %v", err)
	}
	wantBook := filepath.Join(f.newDir, "Free Books", "Austen", "Emma (pg158).epub")
	wantFilm := filepath.Join(f.newDir, "Open Movies", "Sintel (2010).mp4")
	for _, p := range []string{wantBook, wantFilm, f.ownBook} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if got := pathOf(t, f, "libraries", "root_path", f.bookLib); got != filepath.Join(f.newDir, "Free Books") {
		t.Errorf("books library root = %s", got)
	}
	if got := pathOf(t, f, "libraries", "root_path", f.filmLib); got != filepath.Join(f.newDir, "Open Movies") {
		t.Errorf("films library root = %s", got)
	}
	if got := pathOf(t, f, "books", "abs_path", f.bookID); got != wantBook {
		t.Errorf("book = %s", got)
	}
	if got := pathOf(t, f, "movie_files", "abs_path", f.filmID); got != wantFilm {
		t.Errorf("film = %s", got)
	}
	if got := pathOf(t, f, "libraries", "root_path", f.ownLib); got != f.ownRoot {
		t.Errorf("the user's own library moved: %s", got)
	}
	var own string
	if err := f.h.db.QueryRow("SELECT abs_path FROM books WHERE library_id=?", f.ownLib).Scan(&own); err != nil || own != f.ownBook {
		t.Errorf("the user's own book = %s %v", own, err)
	}
	var spine int
	if err := f.h.db.QueryRow("SELECT spine_index FROM book_reading_progress WHERE book_id=?", f.bookID).Scan(&spine); err != nil || spine != 7 {
		t.Errorf("reading progress = %d %v", spine, err)
	}
	newSprites := filepath.Join(f.h.trickplayCacheRoot(), video.TrickplayKey(wantFilm, time.Unix(f.filmMtime, 0), f.filmBytes))
	if _, err := os.Stat(filepath.Join(newSprites, "manifest.json")); err != nil {
		t.Errorf("the film's sprites weren't moved to its new key: %v", err)
	}
	if _, err := os.Stat(f.oldSprites); !os.IsNotExist(err) {
		t.Errorf("the old sprite folder is still there: %v", err)
	}
	if f.h.appSetting(context.Background(), freeFolderRenamedKey) != "1" {
		t.Error("the rename isn't marked done")
	}
	// A new add lands in the new folder.
	lib, err := f.h.ensureOpenLibrary(context.Background(), "comics", "books")
	if err != nil || lib.Root != filepath.Join(f.newDir, "Comics") {
		t.Errorf("a new library = %+v %v", lib, err)
	}
}

// Nothing is touched, and the rename is tried again at the next start, when
// the old folder is missing but rows still point into it (an unmounted media
// folder), or when both folders exist.
func TestRenameFreeFolderDefers(t *testing.T) {
	ctx := context.Background()
	unchanged := func(t *testing.T, f *freeRenameFixture) {
		t.Helper()
		if got := pathOf(t, f, "books", "abs_path", f.bookID); got != filepath.Join(f.oldDir, "Free Books", "Austen", "Emma (pg158).epub") {
			t.Errorf("book moved: %s", got)
		}
		if f.h.appSetting(ctx, freeFolderRenamedKey) == "1" {
			t.Error("marked done")
		}
	}
	t.Run("unmounted", func(t *testing.T) {
		f := newFreeRenameFixture(t)
		if err := os.RemoveAll(f.oldDir); err != nil {
			t.Fatal(err)
		}
		f.h.renameFreeFolder(ctx)
		unchanged(t, f)
	})
	t.Run("both folders", func(t *testing.T) {
		f := newFreeRenameFixture(t)
		writeFile(t, filepath.Join(f.newDir, "x.txt"), "x")
		f.h.renameFreeFolder(ctx)
		unchanged(t, f)
		if _, err := os.Stat(filepath.Join(f.oldDir, "Free Books")); err != nil {
			t.Errorf("old folder touched: %v", err)
		}
	})
	t.Run("an empty new folder is not in the way", func(t *testing.T) {
		f := newFreeRenameFixture(t)
		if err := os.MkdirAll(f.newDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f.h.renameFreeFolder(ctx)
		if got := pathOf(t, f, "books", "abs_path", f.bookID); got != filepath.Join(f.newDir, "Free Books", "Austen", "Emma (pg158).epub") {
			t.Errorf("book = %s", got)
		}
	})
}

// When the rows can't be updated the folder is renamed back, so files and
// rows still agree; nothing is marked done.
func TestRenameFreeFolderUndoesOnFailure(t *testing.T) {
	f := newFreeRenameFixture(t)
	if _, err := f.h.db.Exec(`CREATE TRIGGER no_book_moves BEFORE UPDATE OF abs_path ON books
BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	f.h.renameFreeFolder(context.Background())
	if _, err := os.Stat(filepath.Join(f.oldDir, "Free Books", "Austen", "Emma (pg158).epub")); err != nil {
		t.Fatalf("the folder wasn't put back: %v", err)
	}
	if _, err := os.Stat(f.newDir); !os.IsNotExist(err) {
		t.Errorf("the new folder is left behind: %v", err)
	}
	if got := pathOf(t, f, "libraries", "root_path", f.filmLib); got != filepath.Join(f.oldDir, "Open Movies") {
		t.Errorf("films library root changed though the transaction failed: %s", got)
	}
	if f.h.appSetting(context.Background(), freeFolderRenamedKey) == "1" {
		t.Error("marked done")
	}
}

// Once done, never again: a later "Open Media" folder (made by hand, or by an
// old binary) is left alone.
func TestRenameFreeFolderRunsOnce(t *testing.T) {
	f := newFreeRenameFixture(t)
	if err := f.h.saveAPIKey(context.Background(), freeFolderRenamedKey, "1"); err != nil {
		t.Fatal(err)
	}
	f.h.renameFreeFolder(context.Background())
	if _, err := os.Stat(f.oldDir); err != nil {
		t.Fatalf("the old folder was moved after the rename was done: %v", err)
	}
}
