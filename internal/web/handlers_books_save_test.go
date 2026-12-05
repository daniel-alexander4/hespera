package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// minimalPDF is the smallest PDF with a cross-reference table: what a book's
// file looks like to the save's chain check. xref is its startxref.
func minimalPDF() (pdf []byte, xref int) {
	head := "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n"
	xref = len(head)
	return []byte(head + "xref\n0 2\n0000000000 65535 f \n0000000009 00000 n \n" +
		"trailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n" + strconv.Itoa(xref) + "\n%%EOF\n"), xref
}

// testUpdate is an incremental update the way pdf.js writes one: new objects
// appended after base bytes, an xref section whose /Prev is the previous
// revision's, and a startxref counted from the start of the whole file.
func testUpdate(base int64, prev int, note string) []byte {
	obj := "2 0 obj\n<< /Type /Annot /Contents (" + note + ") >>\nendobj\n"
	xref := base + int64(len(obj))
	return []byte(obj + "xref\n2 1\n" + fmt.Sprintf("%010d", base) + " 00000 n \n" +
		"trailer\n<< /Size 3 /Root 1 0 R /Prev " + strconv.Itoa(prev) + " >>\nstartxref\n" +
		strconv.FormatInt(xref, 10) + "\n%%EOF\n")
}

// saveFixture: a Books library rooted in its own temp dir holding one PDF
// (mode 0640, so the save's permission carry-over is visible), its row, and
// the version a reader page would have handed out for it.
func saveFixture(t *testing.T) (h *Handler, root, file string, id int64, version string) {
	t.Helper()
	h, db := newTestHandler(t)
	root = t.TempDir()
	res, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", root)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ := res.LastInsertId()
	file = filepath.Join(root, "Textbooks", "Calculus.pdf")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	pdf, _ := minimalPDF()
	if err := os.WriteFile(file, pdf, 0o640); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	res, err = db.Exec("INSERT INTO books(library_id,abs_path,format,title,file_size_bytes,mtime_unix) VALUES(?,?,'pdf','Calculus',?,?)",
		libID, file, fi.Size(), fi.ModTime().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ = res.LastInsertId()
	return h, root, file, id, bookFileVersion(fi)
}

// postSave posts a body to /book/save with the given query (id is added).
func postSave(h *Handler, id int64, query url.Values, body []byte) *httptest.ResponseRecorder {
	query.Set("id", strconv.FormatInt(id, 10))
	req := httptest.NewRequest(http.MethodPost, "/book/save?"+query.Encode(), bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.bookSave(rr, req)
	return rr
}

// update is the reader's ordinary save: version + the length it loaded.
func update(version string, base int64) url.Values {
	return url.Values{"v": {version}, "base": {strconv.FormatInt(base, 10)}}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// noTempLeft: a refused or failed save leaves nothing beside the book.
func noTempLeft(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("a temp file was left behind: %s", e.Name())
		}
	}
}

func TestBookSaveAppendsTheUpdateToTheFileAsLoaded(t *testing.T) {
	h, _, file, id, version := saveFixture(t)
	orig, xref := minimalPDF()
	base := int64(len(orig))
	u1 := testUpdate(base, xref, "first")
	rr := postSave(h, id, update(version, base), u1)
	if rr.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rr.Code, rr.Body.String())
	}
	if got := readFile(t, file); got != string(orig)+string(u1) {
		t.Fatalf("file holds %q, want the original plus the update", got)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v: the saved file must keep the old file's permissions", fi.Mode().Perm())
	}
	var reply struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil || !reply.OK {
		t.Fatalf("reply %s: %v", rr.Body.String(), err)
	}
	if reply.Version != bookFileVersion(fi) {
		t.Fatalf("version %q, want the saved file's %q (the reader's next save hands it back)", reply.Version, bookFileVersion(fi))
	}
	var size, mtime int64
	if err := h.db.QueryRow("SELECT file_size_bytes, mtime_unix FROM books WHERE id=?", id).Scan(&size, &mtime); err != nil {
		t.Fatal(err)
	}
	if size != fi.Size() || mtime != fi.ModTime().Unix() {
		t.Fatalf("row size/mtime %d/%d, want %d/%d — the scanner's fast path and move relink read them",
			size, mtime, fi.Size(), fi.ModTime().Unix())
	}
	noTempLeft(t, filepath.Dir(file))

	// The same page saves again: pdf.js's second save is the bytes it LOADED
	// plus one update holding every mark, so the file is rebuilt from the
	// first base bytes — the first update is replaced, not stacked under it.
	u2 := testUpdate(base, xref, "first and second")
	if rr := postSave(h, id, update(reply.Version, base), u2); rr.Code != http.StatusOK {
		t.Fatalf("second save with the returned version = %d %s", rr.Code, rr.Body.String())
	}
	if got := readFile(t, file); got != string(orig)+string(u2) {
		t.Fatalf("second save left %q, want the original plus the second update", got)
	}
	if rr := postSave(h, id, update(version, base), u1); rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("save with a superseded version = %d, want 412", rr.Code)
	}
}

func TestBookSaveRefusesAFileChangedSinceItWasOpened(t *testing.T) {
	h, _, file, id, version := saveFixture(t)
	orig, xref := minimalPDF()
	// Another device saved first: the file on disk is not the one this page opened.
	theirs := string(orig) + string(testUpdate(int64(len(orig)), xref, "theirs"))
	if err := os.WriteFile(file, []byte(theirs), 0o640); err != nil {
		t.Fatal(err)
	}
	rr := postSave(h, id, update(version, int64(len(orig))), testUpdate(int64(len(orig)), xref, "mine"))
	if rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale save = %d, want 412", rr.Code)
	}
	if got := readFile(t, file); got != theirs {
		t.Fatalf("a refused save changed the file: %q", got)
	}
	// Save anyway is the reader's deliberate second press, with the whole PDF.
	mine := string(orig) + string(testUpdate(int64(len(orig)), xref, "mine"))
	if rr := postSave(h, id, url.Values{"v": {version}, "overwrite": {"1"}}, []byte(mine)); rr.Code != http.StatusOK {
		t.Fatalf("overwrite = %d %s", rr.Code, rr.Body.String())
	}
	if got := readFile(t, file); got != mine {
		t.Fatalf("overwrite left %q", got)
	}
}

func TestBookSaveRefusals(t *testing.T) {
	orig, xref := minimalPDF()
	base := int64(len(orig))
	unchanged := func(t *testing.T, file string) {
		t.Helper()
		if readFile(t, file) != string(orig) {
			t.Fatal("a refused save changed the file")
		}
		noTempLeft(t, filepath.Dir(file))
	}
	for name, tc := range map[string]struct {
		query func(version string) url.Values
		body  []byte
	}{
		"neither base nor overwrite": {func(v string) url.Values { return url.Values{"v": {v}} }, orig}, // a whole PDF, current version: still no
		"base with overwrite": {func(v string) url.Values {
			q := update(v, base)
			q.Set("overwrite", "1")
			return q
		}, testUpdate(base, xref, "x")},
		"base past the end":                     {func(v string) url.Values { return update(v, base+1) }, testUpdate(base+1, xref, "x")},
		"empty update":                          {func(v string) url.Values { return update(v, base) }, nil},
		"not an update":                         {func(v string) url.Values { return update(v, base) }, []byte("<html>not a pdf</html>")},
		"base shorter than pdf.js counted from": {func(v string) url.Values { return update(v, base-5) }, testUpdate(base, xref, "x")},
		"update counted from elsewhere":         {func(v string) url.Values { return update(v, base) }, testUpdate(base+7, xref, "x")},
		"/Prev not at an xref":                  {func(v string) url.Values { return update(v, base) }, testUpdate(base, xref+3, "x")},
		"/Prev past the original":               {func(v string) url.Values { return update(v, base) }, testUpdate(base, int(base)+1, "x")},
		"whole body not a PDF":                  {func(v string) url.Values { return url.Values{"v": {v}, "overwrite": {"1"}} }, []byte("<html>not a pdf</html>")},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, file, id, version := saveFixture(t)
			if rr := postSave(h, id, tc.query(version), tc.body); rr.Code != http.StatusBadRequest {
				t.Fatalf("= %d %s, want 400", rr.Code, rr.Body.String())
			}
			unchanged(t, file)
		})
	}
	// A file that already holds an update: a "tail" that only repeats the
	// last startxref chains to that revision's /Prev, but adds no revision.
	t.Run("startxref back into the file", func(t *testing.T) {
		h, _, file, id, _ := saveFixture(t)
		u1 := testUpdate(base, xref, "earlier")
		if err := os.WriteFile(file, append(append([]byte{}, orig...), u1...), 0o640); err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(file)
		rev2 := base + int64(bytes.Index(u1, []byte("xref")))
		junk := []byte("% nothing\nstartxref\n" + strconv.FormatInt(rev2, 10) + "\n%%EOF\n")
		if rr := postSave(h, id, update(bookFileVersion(fi), fi.Size()), junk); rr.Code != http.StatusBadRequest {
			t.Fatalf("= %d %s, want 400", rr.Code, rr.Body.String())
		}
		if readFile(t, file) != string(orig)+string(u1) {
			t.Fatal("a refused save changed the file")
		}
		noTempLeft(t, filepath.Dir(file))
	})
	t.Run("too large", func(t *testing.T) {
		h, _, file, id, version := saveFixture(t)
		old := bookSaveMaxBytes
		bookSaveMaxBytes = 32
		defer func() { bookSaveMaxBytes = old }()
		if rr := postSave(h, id, update(version, base), testUpdate(base, xref, strings.Repeat("x", 64))); rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("= %d, want 413", rr.Code)
		}
		unchanged(t, file)
	})
	t.Run("not a PDF row", func(t *testing.T) {
		h, root, _, _, _ := saveFixture(t)
		epub := filepath.Join(root, "e.epub")
		if err := os.WriteFile(epub, []byte("PK\x03\x04"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := h.db.Exec("INSERT INTO books(library_id,abs_path,format,title) SELECT id,?,'epub','E' FROM libraries", epub)
		if err != nil {
			t.Fatal(err)
		}
		eid, _ := res.LastInsertId()
		if rr := postSave(h, eid, url.Values{"overwrite": {"1"}}, orig); rr.Code != http.StatusNotFound {
			t.Fatalf("epub row = %d, want 404", rr.Code)
		}
		if readFile(t, epub) != "PK\x03\x04" {
			t.Fatal("a save wrote into a non-PDF book")
		}
		if rr := postSave(h, 9999, url.Values{"overwrite": {"1"}}, orig); rr.Code != http.StatusNotFound {
			t.Fatalf("unknown id = %d, want 404", rr.Code)
		}
	})
	t.Run("outside the library", func(t *testing.T) {
		h, _, _, _, _ := saveFixture(t)
		elsewhere := filepath.Join(t.TempDir(), "x.pdf")
		if err := os.WriteFile(elsewhere, orig, 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := h.db.Exec("INSERT INTO books(library_id,abs_path,format,title) SELECT id,?,'pdf','X' FROM libraries", elsewhere)
		if err != nil {
			t.Fatal(err)
		}
		xid, _ := res.LastInsertId()
		if rr := postSave(h, xid, url.Values{"overwrite": {"1"}}, orig); rr.Code != http.StatusForbidden {
			t.Fatalf("= %d, want 403", rr.Code)
		}
		if readFile(t, elsewhere) != string(orig) {
			t.Fatal("a save wrote outside the row's library")
		}
	})
	t.Run("GET", func(t *testing.T) {
		h, _, _, id, _ := saveFixture(t)
		rr := httptest.NewRecorder()
		h.bookSave(rr, httptest.NewRequest(http.MethodGet, "/book/save?id="+strconv.FormatInt(id, 10), nil))
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("= %d, want 405", rr.Code)
		}
	})
}

// The PDF reader page, rendered from the real (embedded) templates: nib's
// pdf.js instead of Chromium's viewer, the version a save hands back, the
// stored page, and markup tools kept off the TV.
func TestPDFReaderPageOpensPDFJSAtTheStoredPage(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: db, Version: "9.9.9"})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	if _, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", media); err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(media, "d.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(pdf)
	id := insertBook(t, db, pdf, "pdf", "D", "", 0)
	if _, err := db.Exec("INSERT INTO book_reading_progress(book_id,spine_index,scroll_fraction) VALUES(?,41,0)", id); err != nil {
		t.Fatal(err)
	}
	read := func(query string) string {
		rr := httptest.NewRecorder()
		h.bookReader(rr, httptest.NewRequest(http.MethodGet, "/book/reader?id="+strconv.FormatInt(id, 10)+query, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("reader = %d", rr.Code)
		}
		return rr.Body.String()
	}
	body := read("")
	for _, want := range []string{
		`data-start-index="41"`,
		`data-file-version="` + bookFileVersion(fi) + `"`,
		`data-pdfjs="/static/vendor/pdfjs/pdf.min.mjs?v=9.9.9"`,
		`data-pdfjs-viewer="/static/vendor/pdfjs/pdf_viewer.mjs?v=9.9.9"`,
		`data-pdfjs-worker="/static/vendor/pdfjs/pdf.worker.min.mjs?v=9.9.9"`,
		`href="/static/vendor/pdfjs/pdf_viewer.css?v=9.9.9"`,
		`id="pdfPages"`,
		`class="pdf-tools not-tv"`,
		`class="pdf-thumbs not-tv" id="pdfThumbs"`, // nib's page sidebar, off the TV
		`id="pdfThumbsBtn"`,
		`href="https://nib.alexander4.io/"`, // the Nib credit
		`/static/pdf_reader.js?v=9.9.9`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("reader page lacks %s", want)
		}
	}
	if strings.Contains(body, "<embed") {
		t.Fatal("the PDF must not open in Chromium's built-in viewer")
	}
	if body := read("&begin=1"); !strings.Contains(body, `data-start-index="0"`) {
		t.Fatal("begin=1 starts at the first page")
	}

	// The vendored files are embedded and served as what they are: a module
	// script must come back as JavaScript or the browser refuses to run it.
	for path, ct := range map[string]string{
		"/static/vendor/pdfjs/pdf.min.mjs":        "text/javascript",
		"/static/vendor/pdfjs/pdf_viewer.mjs":     "text/javascript",
		"/static/vendor/pdfjs/pdf.worker.min.mjs": "text/javascript",
		"/static/vendor/pdfjs/pdf_viewer.css":     "text/css",
		"/static/vendor/pdfjs/wasm/openjpeg.wasm": "application/wasm",
	} {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), ct) {
			t.Fatalf("%s = %d %q, want 200 %s", path, rr.Code, rr.Header().Get("Content-Type"), ct)
		}
	}
}

func TestBookViewCountsAPDFInPages(t *testing.T) {
	h, db := newTestHandler(t)
	id := insertBook(t, db, "/b/x.pdf", "pdf", "X", "", 0)
	if _, err := db.Exec("INSERT INTO book_reading_progress(book_id,spine_index,scroll_fraction) VALUES(?,11,0)", id); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	h.bookView(rr, httptest.NewRequest(http.MethodGet, "/books/view?id="+strconv.FormatInt(id, 10), nil))
	if !strings.Contains(rr.Body.String(), "Resume Page 12") {
		t.Fatalf("book view: %s", rr.Body.String())
	}
}
