package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/config"
)

// newOpenMediaHandler is a handler on a real media folder with the boot move
// already done (nothing to move) and its marker cleared, so a test can lay
// down the old layout and run the move itself.
func newOpenMediaHandler(t *testing.T) *Handler {
	t.Helper()
	media, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	if _, err := h.db.Exec("DELETE FROM app_settings WHERE key=?", openMediaMovedKey); err != nil {
		t.Fatal(err)
	}
	return h
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ownLibrary(t *testing.T, h *Handler, name, typ string) (int64, string) {
	t.Helper()
	root := filepath.Join(h.cfg.MediaRoot, name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := h.createLibrary(context.Background(), name, typ, root)
	if err != nil {
		t.Fatal(err)
	}
	return id, root
}

func rowAt(t *testing.T, h *Handler, table string, id int64) (lib int64, path string) {
	t.Helper()
	if err := h.db.QueryRow("SELECT library_id, abs_path FROM "+table+" WHERE id=?", id).Scan(&lib, &path); err != nil {
		t.Fatalf("%s row %d: %v", table, id, err)
	}
	return lib, path
}

// The boot move takes each free collection's old folder out of the user's
// library into its Free Resources library: the file renamed, its row kept (same
// id) with the new library and path, so progress and a local show stay.
func TestMoveToOpenMediaKeepsRowsAndProgress(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	booksID, booksRoot := ownLibrary(t, h, "Books", "books")
	tvID, tvRoot := ownLibrary(t, h, "TV", "tv")

	book := filepath.Join(booksRoot, "Project Gutenberg", "Austen", "Emma (pg158).epub")
	mine := filepath.Join(booksRoot, "Mine.pdf")
	film := filepath.Join(tvRoot, "Prelinger Archives", "1950 - Duck and Cover [duck].mp4")
	writeFile(t, book, "epub")
	writeFile(t, mine, "pdf")
	writeFile(t, film, "mp4")
	res, err := h.db.Exec("INSERT INTO books (library_id, abs_path, title) VALUES (?, ?, 'Emma')", booksID, book)
	if err != nil {
		t.Fatal(err)
	}
	bookID, _ := res.LastInsertId()
	if _, err := h.db.Exec("INSERT INTO book_reading_progress (book_id, spine_index) VALUES (?, 7)", bookID); err != nil {
		t.Fatal(err)
	}
	res, err = h.db.Exec("INSERT INTO books (library_id, abs_path, title) VALUES (?, ?, 'Mine')", booksID, mine)
	if err != nil {
		t.Fatal(err)
	}
	mineID, _ := res.LastInsertId()
	res, err = h.db.Exec("INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", tvID, film)
	if err != nil {
		t.Fatal(err)
	}
	filmID, _ := res.LastInsertId()
	if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, provider, series_id, status, guessed_title)
VALUES (?, 'local', 'local-1', 'matched', 'Prelinger Archives')`, filmID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("INSERT INTO tv_playback_progress (file_id, position_seconds, duration_seconds) VALUES (?, 42, 600)", filmID); err != nil {
		t.Fatal(err)
	}

	h.moveToOpenMedia(ctx)

	open := filepath.Join(h.cfg.MediaRoot, openMediaDir)
	wantBook := filepath.Join(open, "Free Books", "Austen", "Emma (pg158).epub")
	wantFilm := filepath.Join(open, "Archive Films", "1950 - Duck and Cover [duck].mp4")
	for _, p := range []string{wantBook, wantFilm, mine} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(booksRoot, "Project Gutenberg")); !os.IsNotExist(err) {
		t.Fatalf("the emptied old folder is still there: %v", err)
	}
	freeBooks, ok, err := h.findOpenLibrary(ctx, "books", "books")
	if err != nil || !ok || freeBooks.Root != filepath.Join(open, "Free Books") {
		t.Fatalf("free books library = %+v %v %v", freeBooks, ok, err)
	}
	if lib, p := rowAt(t, h, "books", bookID); lib != freeBooks.ID || p != wantBook {
		t.Fatalf("book row = %d %s", lib, p)
	}
	if lib, p := rowAt(t, h, "books", mineID); lib != booksID || p != mine {
		t.Fatalf("the user's own book moved: %d %s", lib, p)
	}
	var spine int
	if err := h.db.QueryRow("SELECT spine_index FROM book_reading_progress WHERE book_id=?", bookID).Scan(&spine); err != nil || spine != 7 {
		t.Fatalf("reading progress = %d %v", spine, err)
	}
	films, _, _ := h.findOpenLibrary(ctx, "prelinger", "tv")
	if lib, p := rowAt(t, h, "tv_series_files", filmID); lib != films.ID || p != wantFilm {
		t.Fatalf("film row = %d %s", lib, p)
	}
	var pos float64
	var sid string
	if err := h.db.QueryRow("SELECT position_seconds FROM tv_playback_progress WHERE file_id=?", filmID).Scan(&pos); err != nil || pos != 42 {
		t.Fatalf("watch progress = %v %v", pos, err)
	}
	if err := h.db.QueryRow("SELECT series_id FROM tv_series_identities WHERE file_id=?", filmID).Scan(&sid); err != nil || sid != "local-1" {
		t.Fatalf("local show = %q %v", sid, err)
	}
	if h.appSetting(ctx, openMediaMovedKey) != "1" {
		t.Fatal("a complete move left no marker")
	}
}

// A library folder that is missing or empty is a drive not mounted yet: the
// move waits for the next start and moves nothing.
func TestMoveToOpenMediaDefersOnAnEmptyRoot(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	_, booksRoot := ownLibrary(t, h, "Books", "books")
	ownLibrary(t, h, "TV", "tv") // empty: unmounted
	writeFile(t, filepath.Join(booksRoot, "Textbooks", "Calculus.pdf"), "pdf")

	h.moveToOpenMedia(ctx)

	if h.appSetting(ctx, openMediaMovedKey) == "1" {
		t.Fatal("the marker was set with a library folder empty")
	}
	// The books library itself is fine, so its folder moves; only the
	// marker waits.
	if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, openMediaDir, "Textbooks", "Calculus.pdf")); err != nil {
		t.Fatal(err)
	}
}

// Nothing is overwritten: a file already at the destination stays where it
// was, its row untouched, and the move is tried again next start.
func TestMoveToOpenMediaNeverOverwrites(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	booksID, booksRoot := ownLibrary(t, h, "Books", "books")
	old := filepath.Join(booksRoot, "Sheet Music", "Bach.pdf")
	writeFile(t, old, "old")
	there := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Sheet Music", "Bach.pdf")
	writeFile(t, there, "there")
	res, err := h.db.Exec("INSERT INTO books (library_id, abs_path) VALUES (?, ?)", booksID, old)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	h.moveToOpenMedia(ctx)

	if b, _ := os.ReadFile(there); string(b) != "there" {
		t.Fatalf("overwritten: %q", b)
	}
	if b, _ := os.ReadFile(old); string(b) != "old" {
		t.Fatalf("source lost: %q", b)
	}
	if lib, p := rowAt(t, h, "books", id); lib != booksID || p != old {
		t.Fatalf("row moved: %d %s", lib, p)
	}
	if h.appSetting(ctx, openMediaMovedKey) == "1" {
		t.Fatal("marker set with a file left behind")
	}
}

// A run cut off between a rename and its row update leaves the row on the old
// path; the next run points it at the file where it now is.
func TestMoveToOpenMediaFinishesAnInterruptedRow(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	moviesID, moviesRoot := ownLibrary(t, h, "Movies", "movies")
	writeFile(t, filepath.Join(moviesRoot, "Mine.mkv"), "x")
	old := filepath.Join(moviesRoot, "Blender", "Sintel (2010).mp4")
	moved := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Open Movies", "Sintel (2010).mp4")
	writeFile(t, moved, "sintel")
	res, err := h.db.Exec("INSERT INTO movie_files (library_id, abs_path) VALUES (?, ?)", moviesID, old)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	h.moveToOpenMedia(ctx)

	lib, ok, _ := h.findOpenLibrary(ctx, "movies", "movies")
	if !ok {
		t.Fatal("no Open movies library")
	}
	if l, p := rowAt(t, h, "movie_files", id); l != lib.ID || p != moved {
		t.Fatalf("row = %d %s", l, p)
	}
	if h.appSetting(ctx, openMediaMovedKey) != "1" {
		t.Fatal("no marker")
	}
}

// My Books, its count and home's Recently added leave Free Resources out; the
// collection's own page lists it.
func TestOpenMediaIsListedOnlyOnItsOwnPage(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	booksID, booksRoot := ownLibrary(t, h, "Books", "books")
	free, err := h.ensureOpenLibrary(ctx, "books", "books")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("INSERT INTO books (library_id, abs_path, title, format) VALUES (?, ?, 'My Own Book', 'pdf'), (?, ?, 'Emma Gutenberg', 'epub')",
		booksID, filepath.Join(booksRoot, "a.pdf"), free.ID, filepath.Join(free.Root, "e.epub")); err != nil {
		t.Fatal(err)
	}
	own, err := h.loadBookList(ctx, ownLibraries, "ORDER BY id")
	if err != nil || len(own) != 1 || own[0].title != "My Own Book" {
		t.Fatalf("own books = %+v %v", own, err)
	}
	col, err := h.loadBookList(ctx, collectionScope("books"), "ORDER BY id")
	if err != nil || len(col) != 1 || col[0].title != "Emma Gutenberg" {
		t.Fatalf("collection books = %+v %v", col, err)
	}
	if s := h.loadHomeStats(ctx, 0); s.Books != 1 {
		t.Fatalf("home counts %d books", s.Books)
	}
	_, body := getPage(t, h, "/books")
	if !strings.Contains(body, "My Own Book") || strings.Contains(body, "Emma Gutenberg") {
		t.Fatal("My books lists Free Resources, or not the user's own book")
	}
	_, body = getPage(t, h, "/free/books?tab=added")
	if strings.Contains(body, "My Own Book") || !strings.Contains(body, "Emma Gutenberg") {
		t.Fatal("the collection's page lists the wrong books")
	}
	_, body = getPage(t, h, "/")
	if strings.Contains(body, "Emma Gutenberg") {
		t.Fatal("home's Recently added lists Free Resources")
	}
}

// Each collection's add lands under Free Resources/<Resource>.
func TestOpenLibrariesLiveUnderOpenMedia(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	for _, ol := range openLibs {
		lib, err := h.ensureOpenLibrary(ctx, ol.Key, ol.Type)
		if err != nil {
			t.Fatal(ol.Key, err)
		}
		want := filepath.Join(h.cfg.MediaRoot, openMediaDir, ol.Rel)
		if lib.Root != want {
			t.Fatalf("%s/%s root %s, want %s", ol.Key, ol.Type, lib.Root, want)
		}
		if again, err := h.ensureOpenLibrary(ctx, ol.Key, ol.Type); err != nil || again.ID != lib.ID {
			t.Fatalf("%s: a second library %+v %v", ol.Key, again, err)
		}
	}
	// The user's own library lookups never see one.
	for _, typ := range []string{"books", "tv", "movies", "audiobooks"} {
		if libs, err := h.librariesOfType(ctx, typ); err != nil || len(libs) != 0 {
			t.Fatalf("librariesOfType(%s) = %+v %v", typ, libs, err)
		}
	}
}

// Every collection's page answers, with its tab row; an unknown key is a 404.
func TestFreeHomePages(t *testing.T) {
	h := newOpenMediaHandler(t)
	for _, c := range freeCollections() {
		for _, q := range []string{"", "?tab=added"} {
			code, body := getPage(t, h, c.Home()+q)
			if code != 200 {
				t.Fatalf("%s%s: %d", c.Home(), q, code)
			}
			if !strings.Contains(body, `href="`+c.Href+`"`) || !strings.Contains(body, "Browse") {
				t.Fatalf("%s: no Browse tab to %s", c.Home(), c.Href)
			}
		}
	}
	if code, _ := getPage(t, h, "/free/nothing"); code != 404 {
		t.Fatalf("unknown collection: %d", code)
	}
}

// Old-time radio shows are followed on their own page, never on Podcasts.
func TestRadioShowsListOnlyOnTheirOwnPage(t *testing.T) {
	h := newOpenMediaHandler(t)
	if _, err := h.db.Exec(`INSERT INTO podcasts (feed_url, source, title) VALUES
('https://example.com/feed.xml', 'rss', 'A Feed Show'), ('/details/otrr_x', 'archive', 'Gunsmoke Radio')`); err != nil {
		t.Fatal(err)
	}
	_, body := getPage(t, h, "/podcasts")
	if !strings.Contains(body, "A Feed Show") || strings.Contains(body, "Gunsmoke Radio") {
		t.Fatal("Podcasts lists a radio show, or not the feed")
	}
	_, body = getPage(t, h, "/free/radio")
	if strings.Contains(body, "A Feed Show") || !strings.Contains(body, "Gunsmoke Radio") {
		t.Fatal("the radio page lists a feed, or not the radio show")
	}
}

// Added is the paged grid; Recent the carousels.
func TestFreeHomeTabs(t *testing.T) {
	h := newOpenMediaHandler(t)
	free, err := h.ensureOpenLibrary(context.Background(), "books", "books")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("INSERT INTO books (library_id, abs_path, title, format) VALUES (?, ?, 'Emma Gutenberg', 'epub')", free.ID, filepath.Join(free.Root, "e.epub")); err != nil {
		t.Fatal(err)
	}
	_, recent := getPage(t, h, "/free/books")
	if !strings.Contains(recent, "Recently Added") || strings.Contains(recent, "data-grid-pager") {
		t.Fatal("Recent isn't the carousels")
	}
	_, added := getPage(t, h, "/free/books?tab=added")
	if strings.Contains(added, "Recently Added") || !strings.Contains(added, "data-grid-pager") || !strings.Contains(added, `href="/free/books?tab=added" aria-current="page"`) {
		t.Fatal("Added isn't the grid with its tab on")
	}
}
