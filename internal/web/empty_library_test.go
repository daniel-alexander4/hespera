package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hespera/internal/config"
)

// TestEmptyLibraryPagesSayWhatToDo renders the real Books and Audiobooks pages
// for no library, an empty library and a library with something in it. An
// empty library rendered a blank page (Books) or a heading over nothing
// (Audiobooks) — on the Pi 5 TV, after Comics Set up created the Books library
// (2026-12-05).
func TestEmptyLibraryPagesSayWhatToDo(t *testing.T) {
	db := openTestDB(t)
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone

	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	const booksEmpty = "You don't have any books yet."
	const audioNoLib = "No audiobooks library yet."
	const audioNothing = "No audiobooks yet."

	// No library at all.
	if b := get("/books"); !strings.Contains(b, booksEmpty) {
		t.Fatal("no Books library: the empty state is missing")
	}
	if b := get("/audiobooks"); !strings.Contains(b, audioNoLib) || strings.Contains(b, audioNothing) {
		t.Fatal("no Audiobooks library: want only the no-library message")
	}

	// A library with nothing in it.
	for _, q := range []string{
		"INSERT INTO libraries(name,type,root_path) VALUES('Books','books','/b')",
		"INSERT INTO libraries(name,type,root_path) VALUES('Audiobooks','audiobooks','/a')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if b := get("/books"); !strings.Contains(b, booksEmpty) {
		t.Fatal("an empty Books library rendered without the empty state")
	}
	if b := get("/audiobooks"); !strings.Contains(b, audioNothing) || strings.Contains(b, audioNoLib) {
		t.Fatal("an empty Audiobooks library: want the nothing-yet message, not the no-library one")
	}

	// Something in each: the grid, no empty state.
	if _, err := db.Exec(`INSERT INTO books(library_id, abs_path, format, title) SELECT id, '/b/x.epub', 'epub', 'X' FROM libraries WHERE type='books'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO audiobooks(library_id, abs_path, title) SELECT id, '/a/x.m4b', 'X' FROM libraries WHERE type='audiobooks'`); err != nil {
		t.Fatal(err)
	}
	if b := get("/books"); strings.Contains(b, booksEmpty) {
		t.Fatal("a Books library with a book still shows the empty state")
	}
	if b := get("/audiobooks"); strings.Contains(b, audioNothing) || strings.Contains(b, audioNoLib) {
		t.Fatal("an Audiobooks library with a book still shows an empty state")
	}
}
