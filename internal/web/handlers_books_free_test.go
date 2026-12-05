package web

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
)

const freeCatalogCSV = "Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves\n" +
	`42183,Text,2013,Queen of the Black Coast,en,"Howard, Robert E. (Robert Ervin), 1906-1936",Conan (Fictitious character) -- Fiction,PS,Category: Short Stories` + "\n" +
	`32759,Text,2010,Red Nails,en,"Howard, Robert E. (Robert Ervin), 1906-1936",Conan (Fictitious character) -- Fiction,PS,Category: Short Stories` + "\n" +
	`1342,Text,1998,Pride and Prejudice,en,"Austen, Jane, 1775-1817",Courtship -- Fiction,PR,Category: Novels` + "\n" +
	`666,Text,2000,"../../../escape",en,"../..",Mischief,PS,Category: Novels` + "\n"

// fakeGutenberg stands in for gutenberg.org: it serves the fixture catalog and
// a small real EPUB, and counts every call so a test can prove nothing was
// fetched.
type fakeGutenberg struct {
	mu       sync.Mutex
	catalogs int
	books    []int
	epub     []byte // nil → a valid EPUB
	err      error
	// started/release, when set, hold a catalog download open so a test can
	// act while it is running.
	started chan struct{}
	release chan struct{}
	csv     string // "" → freeCatalogCSV
}

func (f *fakeGutenberg) Catalog(ctx context.Context, w io.Writer) error {
	f.mu.Lock()
	f.catalogs++
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
		<-f.release
	}
	body := f.csv
	if body == "" {
		body = freeCatalogCSV
	}
	zw := gzip.NewWriter(w)
	if _, err := zw.Write([]byte(body)); err != nil {
		return err
	}
	return zw.Close()
}

func (f *fakeGutenberg) EPUB(ctx context.Context, id int, w io.Writer) error {
	f.mu.Lock()
	f.books = append(f.books, id)
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.epub != nil {
		_, err := w.Write(f.epub)
		return err
	}
	_, err := w.Write(testEPUB())
	return err
}

func (f *fakeGutenberg) calls() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.catalogs, len(f.books)
}

func testEPUB() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Queen of the Black Coast</dc:title><dc:creator>Robert E. Howard</dc:creator></metadata>` +
			`<manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`,
		"OEBPS/ch1.xhtml": "<html/>",
	}
	for name, body := range files {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

// newFreeHandler is a stub-template handler whose media root is a temp dir
// and whose gutenberg.org is the fake.
func newFreeHandler(t *testing.T) (*Handler, *fakeGutenberg, string) {
	t.Helper()
	h, _ := newTestHandler(t)
	fake := &fakeGutenberg{}
	h.gutenberg = fake
	t.Cleanup(func() { h.Shutdown() })
	return h, fake, h.cfg.MediaRoot
}

// readyFreeHandler adds a Books library and builds the catalog directly.
func readyFreeHandler(t *testing.T) (*Handler, *fakeGutenberg, string) {
	t.Helper()
	h, fake, media := newFreeHandler(t)
	root := filepath.Join(media, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = fake.Catalog(context.Background(), &buf)
	if _, _, err := h.catalog.Replace(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	fake.catalogs = 0
	return h, fake, root
}

func getFree(t *testing.T, h *Handler, rawQuery string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.booksFree(rec, httptest.NewRequest(http.MethodGet, "/books/free?"+rawQuery, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/free?%s = %d: %s", rawQuery, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func addFree(t *testing.T, h *Handler, id string) (int, addResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/books/free/add", strings.NewReader(url.Values{"id": {id}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.booksFreeAdd(rec, req)
	var res addResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("add reply not JSON: %s", rec.Body)
	}
	return rec.Code, res
}

func TestFreeBooksContactsNothingBeforeSetup(t *testing.T) {
	h, fake, _ := newFreeHandler(t)
	body := getFree(t, h, "")
	if !strings.Contains(body, `id="setup">setup needs-library`) {
		t.Fatalf("first visit should offer set up with a library to create: %s", body)
	}
	// The job runs asynchronously, so a call count alone could read 0 before a
	// queued download ran; no job row at all is the real property.
	var jobs int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", gutenbergCatalogJob).Scan(&jobs)
	if c, b := fake.calls(); c != 0 || b != 0 || jobs != 0 {
		t.Fatalf("gutenberg.org was contacted before Set up: %d catalog, %d book requests, %d catalog jobs", c, b, jobs)
	}
}

func TestFreeBooksSetupCreatesLibraryAndFetchesCatalog(t *testing.T) {
	h, fake, media := newFreeHandler(t)
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.booksFreeSetup(rec, httptest.NewRequest(http.MethodPost, "/books/free/setup", nil))
		return rec
	}
	if rec := post(); rec.Code != http.StatusSeeOther {
		t.Fatalf("setup = %d", rec.Code)
	}
	waitForJobTerminal(t, h.db, gutenbergCatalogJob)

	libs, _ := h.bookLibraries(context.Background())
	if len(libs) != 1 || libs[0].Root != filepath.Join(media, "Books") {
		t.Fatalf("libraries = %+v, want one at <media>/Books", libs)
	}
	if st, err := os.Stat(libs[0].Root); err != nil || !st.IsDir() {
		t.Fatalf("library folder not created: %v", err)
	}
	if !h.catalog.Ready() {
		t.Fatal("catalog not built")
	}
	if c, _ := fake.calls(); c != 1 {
		t.Fatalf("catalog downloads = %d, want 1", c)
	}

	// A second press creates no second library and no second download.
	post()
	waitForJobTerminal(t, h.db, gutenbergCatalogJob)
	if libs, _ := h.bookLibraries(context.Background()); len(libs) != 1 {
		t.Fatalf("second Set up made %d libraries", len(libs))
	}
	if c, _ := fake.calls(); c != 1 {
		t.Fatalf("second Set up re-downloaded the catalog (%d)", c)
	}
	waitForJobTerminal(t, h.db, "book_scan")
}

func TestFreeBooksSetupRefusesAFolderOutsideTheMediaRoot(t *testing.T) {
	h, _, _ := newFreeHandler(t)
	outside := t.TempDir()
	req := httptest.NewRequest(http.MethodPost, "/books/free/setup",
		strings.NewReader(url.Values{"folder": {outside}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.booksFreeSetup(rec, req)
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "error=") {
		t.Fatalf("redirect = %q, want an error", loc)
	}
	if libs, _ := h.bookLibraries(context.Background()); len(libs) != 0 {
		t.Fatalf("a library was created outside the media root: %+v", libs)
	}
}

func TestFreeBooksBrowseSearchAndLists(t *testing.T) {
	h, _, _ := readyFreeHandler(t)

	body := getFree(t, h, "")
	if !strings.Contains(body, `class="cat" href="/books/free?category=Novels">Novels 2</a>`) ||
		strings.Index(body, "Short Stories 2") < 0 {
		t.Fatalf("browse should list categories with counts: %s", body)
	}

	body = getFree(t, h, "q=conan")
	if !strings.Contains(body, `class="subject"`) || !strings.Contains(body, "Conan (Fictitious character) -- Fiction 2") {
		t.Fatalf("search should offer the Conan subject: %s", body)
	}
	body = getFree(t, h, "q=howard")
	if !strings.Contains(body, `class="author"`) || !strings.Contains(body, "Robert E. Howard 2") {
		t.Fatalf("search should offer the author by display name: %s", body)
	}

	body = getFree(t, h, url.Values{"author": {"Howard, Robert E. (Robert Ervin), 1906-1936"}}.Encode())
	if !strings.Contains(body, "<h2>Robert E. Howard</h2>") || !strings.Contains(body, `id="addall"`) ||
		strings.Count(body, `class="card"`) != 2 || !strings.Contains(body, "Queen of the Black Coast|Robert E. Howard|add") {
		t.Fatalf("author list: %s", body)
	}
	// A one-book list needs no "Add all" — the card's own Add is the same press.
	if body := getFree(t, h, "author=..%2F.."); strings.Contains(body, `id="addall"`) || strings.Count(body, `class="card"`) != 1 {
		t.Fatalf("one-book list: %s", body)
	}
}

func TestFreeBooksAddCopiesIngestsAndIsIdempotent(t *testing.T) {
	h, fake, root := readyFreeHandler(t)

	code, res := addFree(t, h, "42183")
	if code != http.StatusOK || !res.OK || res.State != "added" || res.BookID == 0 {
		t.Fatalf("add = %d %+v", code, res)
	}
	want := filepath.Join(root, "Project Gutenberg", "Robert E. Howard", "Queen of the Black Coast (pg42183).epub")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("book not at %s: %v", want, err)
	}
	if res.Href != "/book/reader?id="+strconv.FormatInt(res.BookID, 10) {
		t.Fatalf("href = %q", res.Href)
	}
	var title, format string
	if err := h.db.QueryRow("SELECT title, format FROM books WHERE id=?", res.BookID).Scan(&title, &format); err != nil || format != "epub" {
		t.Fatalf("books row = %q %q %v", title, format, err)
	}

	// The card now reads "Read", and a second Add downloads nothing.
	if body := getFree(t, h, url.Values{"author": {"Howard, Robert E. (Robert Ervin), 1906-1936"}}.Encode()); !strings.Contains(body, "Queen of the Black Coast|Robert E. Howard|read") {
		t.Fatalf("card after add: %s", body)
	}
	code, res2 := addFree(t, h, "42183")
	if code != http.StatusOK || res2.State != "present" || res2.BookID != res.BookID {
		t.Fatalf("second add = %d %+v", code, res2)
	}
	if _, books := fake.calls(); books != 1 {
		t.Fatalf("book downloads = %d, want 1", books)
	}
	waitForJobTerminal(t, h.db, "book_thumb")
}

func TestFreeBooksAddRefusals(t *testing.T) {
	h, _, _ := readyFreeHandler(t)
	if code, res := addFree(t, h, "999999"); code != http.StatusNotFound || res.OK {
		t.Fatalf("unknown ebook = %d %+v", code, res)
	}
	if code, _ := addFree(t, h, "abc"); code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", code)
	}

	h2, _, _ := newFreeHandler(t)
	var buf bytes.Buffer
	_ = (&fakeGutenberg{}).Catalog(context.Background(), &buf)
	if _, _, err := h2.catalog.Replace(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if code, res := addFree(t, h2, "42183"); code != http.StatusConflict || !strings.Contains(res.Message, "Books library") {
		t.Fatalf("no library = %d %+v", code, res)
	}
}

func TestFreeBooksBadDownloadsLeaveNothingBehind(t *testing.T) {
	for name, fake := range map[string]*fakeGutenberg{
		"not a zip":   {epub: []byte("<html>not found</html>")},
		"fetch error": {err: errors.New("Project Gutenberg answered 503")},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, root := readyFreeHandler(t)
			h.gutenberg = fake
			if code, res := addFree(t, h, "1342"); code != http.StatusBadGateway || res.OK || res.Message == "" {
				t.Fatalf("add = %d %+v", code, res)
			}
			dir := filepath.Join(root, "Project Gutenberg", "Jane Austen")
			entries, _ := os.ReadDir(dir)
			if len(entries) != 0 {
				t.Fatalf("left behind: %v", entries)
			}
		})
	}
}

func TestFreeBooksHostileTitleStaysInsideTheLibrary(t *testing.T) {
	h, _, root := readyFreeHandler(t)
	code, res := addFree(t, h, "666")
	if code != http.StatusOK || !res.OK {
		t.Fatalf("add = %d %+v", code, res)
	}
	var path string
	if err := h.db.QueryRow("SELECT abs_path FROM books WHERE id=?", res.BookID).Scan(&path); err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	if !strings.HasPrefix(path, filepath.Join(resolvedRoot, "Project Gutenberg")+string(os.PathSeparator)) {
		t.Fatalf("book landed at %s, outside %s", path, root)
	}
	waitForJobTerminal(t, h.db, "book_thumb")
}

func TestFreeBooksRefreshWhileOneRunsStartsNoSecond(t *testing.T) {
	h, fake, _ := readyFreeHandler(t)
	fake.started, fake.release = make(chan struct{}), make(chan struct{})
	refresh := func() {
		rec := httptest.NewRecorder()
		h.booksFreeRefresh(rec, httptest.NewRequest(http.MethodPost, "/books/free/refresh", nil))
	}
	refresh()
	<-fake.started // the first download is running
	refresh()
	refresh()
	close(fake.release)
	waitForJobTerminal(t, h.db, gutenbergCatalogJob)
	time.Sleep(50 * time.Millisecond) // let a wrongly-queued second job start
	var n int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", gutenbergCatalogJob).Scan(&n)
	if c, _ := fake.calls(); c != 1 || n != 1 {
		t.Fatalf("refresh while one ran: %d downloads, %d jobs; want 1 and 1", c, n)
	}
}

// TestFreeBooksAddAllOnlyForOnePage: a list longer than a page gets no Add all.
func TestFreeBooksAddAllOnlyForOnePage(t *testing.T) {
	h, fake, _ := newFreeHandler(t)
	var b strings.Builder
	b.WriteString("Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves\n")
	for i := 1; i <= listPageSize+1; i++ {
		fmt.Fprintf(&b, "%d,Text,2000,Book %d,en,\"Writer, A\",S,PS,Category: Big\n", i, i)
	}
	fake.csv = b.String()
	var buf bytes.Buffer
	_ = fake.Catalog(context.Background(), &buf)
	if _, _, err := h.catalog.Replace(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(h.cfg.MediaRoot, "Books")
	_ = os.MkdirAll(root, 0o755)
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if body := getFree(t, h, "category=Big"); strings.Contains(body, `id="addall"`) {
		t.Fatalf("Add all offered for a %d-book list", listPageSize+1)
	}
	if body := getFree(t, h, "author="+url.QueryEscape("Writer, A")); strings.Contains(body, `id="addall"`) {
		t.Fatal("Add all offered for a list longer than one page")
	}
}

func TestFreeBooksStatus(t *testing.T) {
	h, _, _ := readyFreeHandler(t)
	rec := httptest.NewRecorder()
	h.booksFreeStatus(rec, httptest.NewRequest(http.MethodGet, "/books/free/status", nil))
	var s struct {
		Ready, Pending bool
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || !s.Ready || s.Pending {
		t.Fatalf("status = %s", rec.Body)
	}
}

// TestFreeBooksRealTemplates renders every state of the page through the real
// embedded templates, so a template error fails here rather than in the app.
func TestFreeBooksRealTemplates(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: db})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	h.gutenberg = &fakeGutenberg{}

	render := func(q string) string {
		rec := httptest.NewRecorder()
		h.booksFree(rec, httptest.NewRequest(http.MethodGet, "/books/free?"+q, nil))
		if rec.Code != 200 {
			t.Fatalf("GET ?%s = %d: %s", q, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := render(""); !strings.Contains(body, "Set up") || !strings.Contains(body, filepath.Join(media, "Books")) {
		t.Fatalf("setup state: %s", body)
	}

	root := filepath.Join(media, "Books")
	_ = os.MkdirAll(root, 0o755)
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = h.gutenberg.Catalog(context.Background(), &buf)
	if _, _, err := h.catalog.Replace(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "q=conan", "q=zzzz", "lang=all", "category=Novels",
		url.Values{"author": {"Howard, Robert E. (Robert Ervin), 1906-1936"}}.Encode()} {
		body := render(q)
		if !strings.Contains(body, `href="/books/free"`) || !strings.Contains(body, "Free books") {
			t.Fatalf("?%s: tab bar missing", q)
		}
		if q == "q=conan" && !strings.Contains(body, "Subjects") {
			t.Fatalf("?%s: no Subjects section", q)
		}
		if strings.HasPrefix(q, "author=") && (!strings.Contains(body, "Add all 2") || !strings.Contains(body, "pg42183.cover.medium.jpg")) {
			t.Fatalf("author list missing Add all / covers: %s", body)
		}
	}
	rec := httptest.NewRecorder()
	h.booksFree(rec, httptest.NewRequest(http.MethodGet, "/books/free?q=queen&grid=1", nil))
	if !strings.Contains(rec.Body.String(), "data-free-card") || strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("grid fragment: %s", rec.Body)
	}
}
