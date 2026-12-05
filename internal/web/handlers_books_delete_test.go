package web

import (
	"hespera/internal/config"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// deleteFixture makes a Books library rooted in a temp dir with one book file
// two folders deep (the Free books shape), a progress row and a cover thumb.
func deleteFixture(t *testing.T) (h *Handler, root, file string, id int64) {
	t.Helper()
	h, db := newTestHandler(t)
	root = t.TempDir()
	res, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", root)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ := res.LastInsertId()
	dir := filepath.Join(root, "Project Gutenberg", "Robert E. Howard")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "Red Nails (pg42182).epub")
	if err := os.WriteFile(file, []byte("PK\x03\x04book"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?,'epub','Red Nails')", libID, file)
	if err != nil {
		t.Fatal(err)
	}
	id, _ = res.LastInsertId()
	if _, err := db.Exec("INSERT INTO book_reading_progress(book_id,spine_index,scroll_fraction) VALUES(?,1,0.5)", id); err != nil {
		t.Fatal(err)
	}
	thumbs := filepath.Join(h.cfg.DataDir, "thumbs", "books")
	_ = os.MkdirAll(thumbs, 0o755)
	_ = os.WriteFile(filepath.Join(thumbs, "book_"+strconv.FormatInt(id, 10)+".webp"), []byte("x"), 0o644)
	return h, root, file, id
}

func postDelete(h *Handler, id int64) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/books/delete", strings.NewReader("id="+strconv.FormatInt(id, 10)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.booksDelete(rr, req)
	return rr
}

func countRows(t *testing.T, h *Handler, q string, id int64) int {
	t.Helper()
	var n int
	if err := h.db.QueryRow(q, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBooksDeleteRemovesFileRowProgressCoverAndEmptyFolders(t *testing.T) {
	h, root, file, id := deleteFixture(t)
	// A second book by another author: its folder must survive.
	other := filepath.Join(root, "Project Gutenberg", "H. P. Lovecraft")
	_ = os.MkdirAll(other, 0o755)
	_ = os.WriteFile(filepath.Join(other, "x.epub"), []byte("PK"), 0o644)

	rr := postDelete(h, id)
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/books?deleted=") {
		t.Fatalf("want 303 to /books?deleted=…, got %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if q, _ := url.Parse(rr.Header().Get("Location")); q.Query().Get("deleted") != "Red Nails" {
		t.Fatalf("notice should name the book: %q", rr.Header().Get("Location"))
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the file should be gone: %v", err)
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM books WHERE id=?", id); n != 0 {
		t.Fatal("the row should be gone")
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM book_reading_progress WHERE book_id=?", id); n != 0 {
		t.Fatal("reading progress should go with it")
	}
	if _, err := os.Stat(filepath.Join(h.cfg.DataDir, "thumbs", "books", "book_"+strconv.FormatInt(id, 10)+".webp")); !os.IsNotExist(err) {
		t.Fatal("the cover thumb should be gone")
	}
	if _, err := os.Stat(filepath.Join(root, "Project Gutenberg", "Robert E. Howard")); !os.IsNotExist(err) {
		t.Fatal("the emptied author folder should be removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("a folder that still holds a book must stay")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal("the library root must never be removed")
	}
}

func TestBooksDeleteNeverRemovesTheLibraryRoot(t *testing.T) {
	h, root, _, _ := deleteFixture(t)
	// A book sitting directly in the root: once it goes, the root is empty — and stays.
	top := filepath.Join(root, "solo.epub")
	_ = os.WriteFile(top, []byte("PK"), 0o644)
	_ = os.RemoveAll(filepath.Join(root, "Project Gutenberg"))
	var libID int64
	_ = h.db.QueryRow("SELECT id FROM libraries").Scan(&libID)
	_, _ = h.db.Exec("DELETE FROM books")
	res, _ := h.db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?,'epub','Solo')", libID, top)
	id, _ := res.LastInsertId()
	if rr := postDelete(h, id); rr.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rr.Code)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("the empty library root must survive: %v", err)
	}
}

func TestBooksDeleteRefusesAFileOutsideTheLibrary(t *testing.T) {
	h, _, _, id := deleteFixture(t)
	outside := filepath.Join(t.TempDir(), "not-a-library-file.epub")
	_ = os.WriteFile(outside, []byte("PK"), 0o644)
	_, _ = h.db.Exec("UPDATE books SET abs_path=? WHERE id=?", outside, id)

	rr := postDelete(h, id)
	if rr.Code != http.StatusSeeOther || !strings.Contains(rr.Header().Get("Location"), "/books/view?id=") ||
		!strings.Contains(rr.Header().Get("Location"), "error=") {
		t.Fatalf("want a redirect back to the book with an error, got %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if !strings.Contains(errorOf(t, rr), "isn't inside the library's folder") {
		t.Fatalf("the refusal should say why: %q", errorOf(t, rr))
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("a file outside the library must never be deleted: %v", err)
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM books WHERE id=?", id); n != 1 {
		t.Fatal("a refused delete keeps the row")
	}
}

func TestBooksDeleteRefusesASymlinkThatLeavesTheLibrary(t *testing.T) {
	h, _, file, id := deleteFixture(t)
	outside := filepath.Join(t.TempDir(), "elsewhere.epub")
	_ = os.WriteFile(outside, []byte("PK"), 0o644)
	_ = os.Remove(file)
	if err := os.Symlink(outside, file); err != nil {
		t.Skip("no symlinks here")
	}
	if rr := postDelete(h, id); !strings.Contains(errorOf(t, rr), "isn't inside the library's folder") {
		t.Fatalf("the refusal should say why: %q", errorOf(t, rr))
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the symlink's target outside the library must survive: %v", err)
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM books WHERE id=?", id); n != 1 {
		t.Fatal("a refused delete keeps the row")
	}
}

func TestBooksDeleteOfAFileAlreadyGoneDropsTheRow(t *testing.T) {
	h, _, file, id := deleteFixture(t)
	_ = os.Remove(file)
	if rr := postDelete(h, id); rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/books?") {
		t.Fatalf("got %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM books WHERE id=?", id); n != 0 {
		t.Fatal("the row of a missing file is removed")
	}
}

func TestBooksDeleteFailureKeepsTheRowAndSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	h, _, file, id := deleteFixture(t)
	dir := filepath.Dir(file)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	rr := postDelete(h, id)
	loc := rr.Header().Get("Location")
	if !strings.Contains(loc, "/books/view?id=") || !strings.Contains(errorOf(t, rr), "doesn't have permission") {
		t.Fatalf("want the book page with a permission message, got %q", loc)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("the file is still there")
	}
	if n := countRows(t, h, "SELECT COUNT(*) FROM books WHERE id=?", id); n != 1 {
		t.Fatal("a failed delete keeps the row")
	}
}

func TestBooksDeleteIsPostOnlyAndKnowsItsBooks(t *testing.T) {
	h, _, file, id := deleteFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/books/delete?id="+strconv.FormatInt(id, 10), nil)
	rr := httptest.NewRecorder()
	h.booksDelete(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rr.Code)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("a GET must delete nothing")
	}
	if rr := postDelete(h, 99999); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", rr.Code)
	}
}

func TestBookViewOffersDeleteAndBooksHomeConfirmsIt(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: db})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	if _, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", media); err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(1,?,'epub','Red Nails')", filepath.Join(media, "r.epub"))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	req := httptest.NewRequest(http.MethodGet, "/books/view?id="+strconv.FormatInt(id, 10)+"&error=Nope", nil)
	rr := httptest.NewRecorder()
	h.bookView(rr, req)
	body := rr.Body.String()
	for _, want := range []string{`id="book-delete-btn"`, `action="/books/delete"`, `data-couch-overlay`, `data-couch-dismiss`, "Nope", "“Red Nails” will be deleted"} {
		if !strings.Contains(body, want) {
			t.Fatalf("book page missing %q", want)
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/books?deleted=Red+Nails", nil)
	rr = httptest.NewRecorder()
	h.booksHome(rr, req)
	if !strings.Contains(rr.Body.String(), "Deleted “Red Nails”") {
		t.Fatal("the grid confirms the delete")
	}
}

// errorOf returns the reason a refused delete carries back to the book page.
func errorOf(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	u, err := url.Parse(rr.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("error")
}
