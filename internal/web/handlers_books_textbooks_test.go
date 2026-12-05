package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/textbooks"
)

// The tab is tested against its real template: what the user sees is the
// point, and a stub would let a template error through.

const tbPDF = "https://assets.openstax.org/media/documents/"

func tbCatalog() []byte {
	book := func(slug, title, subject, license string) string {
		return `{"meta":{"slug":"` + slug + `"},"title":"` + title + `","book_state":"live",` +
			`"cover_url":"` + tbPDF + slug + `.svg","high_resolution_pdf_url":"` + tbPDF + slug + `.pdf",` +
			`"license_name":"` + license + `","authors":[{"value":{"name":"Ann Author"}}],` +
			`"book_subjects":[{"subject_name":"` + subject + `"}]}`
	}
	return []byte(`{"items":[` + strings.Join([]string{
		book("calculus-volume-1", "Calculus Volume 1", "Math", "Creative Commons Attribution-NonCommercial-ShareAlike License"),
		book("biology-2e", "Biology 2e", "Science", "Creative Commons Attribution License"),
		book("cálculo-volumen-1", "Cálculo volumen 1", "Matemáticas", "Creative Commons Attribution License"),
	}, ",") + `]}`)
}

// fakeTextbooks stands in for openstax.org and open.umn.edu, counting every
// call so a test can prove nothing was contacted.
type fakeTextbooks struct {
	mu         sync.Mutex
	catalogs   int
	pdfs       []string
	searches   []string
	otl        []textbooks.OTLBook
	otlTotal   int
	searchErr  error
	catalogErr error
	pdf        []byte        // nil → a small PDF
	pdfStarted chan struct{} // closed when a PDF download starts
	pdfGate    chan struct{} // when set, a PDF download waits for it
}

func (f *fakeTextbooks) Catalog(ctx context.Context, w io.Writer) error {
	f.mu.Lock()
	f.catalogs++
	f.mu.Unlock()
	if f.catalogErr != nil {
		return f.catalogErr
	}
	_, err := w.Write(tbCatalog())
	return err
}

func (f *fakeTextbooks) PDF(ctx context.Context, b textbooks.Book, w io.Writer) error {
	f.mu.Lock()
	f.pdfs = append(f.pdfs, b.Slug)
	started, gate := f.pdfStarted, f.pdfGate
	f.mu.Unlock()
	if started != nil {
		close(started)
	}
	if gate != nil {
		<-gate
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	body := f.pdf
	if body == nil {
		body = []byte("%PDF-1.7\n<< /Title (Layer 1) /Visible true >>\n%%EOF\n")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeTextbooks) SearchOTL(ctx context.Context, q string) ([]textbooks.OTLBook, int, error) {
	f.mu.Lock()
	f.searches = append(f.searches, q)
	f.mu.Unlock()
	return f.otl, f.otlTotal, f.searchErr
}

func (f *fakeTextbooks) calls() (int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.catalogs, len(f.pdfs), len(f.searches)
}

// newTextbooksHandler is a handler with the real templates and a fake source.
func newTextbooksHandler(t *testing.T) (*Handler, *fakeTextbooks) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	// An add queues a cover job that outlives the request, and Shutdown
	// cancels jobs without waiting for them: wait them out (cleanups run
	// last-first, so this runs before Shutdown and the DB closing), or one
	// still writing the DB makes the temp folder's removal fail.
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var n int
			if err := h.db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE status IN ('queued', 'running')`).Scan(&n); err != nil || n == 0 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("background jobs still running 10 s after the test")
	})
	<-h.displayBootDone
	fake := &fakeTextbooks{}
	h.textbooksSrc = fake
	return h, fake
}

// readyTextbooksHandler adds a Books library and loads the catalog.
func readyTextbooksHandler(t *testing.T) (*Handler, *fakeTextbooks, string) {
	t.Helper()
	h, fake := newTextbooksHandler(t)
	root := filepath.Join(h.cfg.MediaRoot, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if _, err := h.openstax.Replace(tbCatalog()); err != nil {
		t.Fatal(err)
	}
	return h, fake, root
}

func getTextbooks(t *testing.T, h *Handler, rawQuery string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/textbooks?"+rawQuery, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/textbooks?%s = %d: %s", rawQuery, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func addTextbookJSON(t *testing.T, h *Handler, slug string) (int, addResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/books/textbooks/add", strings.NewReader(url.Values{"id": {slug}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	var res addResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec.Code, res
}

func TestTextbooksSetupContactsNothingUntilPressed(t *testing.T) {
	h, fake := newTextbooksHandler(t)
	body := getTextbooks(t, h, "q=calculus")
	if !strings.Contains(body, `action="/books/textbooks/setup"`) || !strings.Contains(body, "under Textbooks") {
		t.Fatalf("first visit should be the setup screen: %s", body)
	}
	if c, p, s := fake.calls(); c+p+s != 0 {
		t.Fatalf("a page view contacted a source: catalogs=%d pdfs=%d searches=%d", c, p, s)
	}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/books/textbooks/setup", nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/books/textbooks" {
			t.Fatalf("setup = %d %s", rec.Code, rec.Header().Get("Location"))
		}
	}
	if c, _, _ := fake.calls(); c != 1 {
		t.Fatalf("setup fetched the catalog %d times", c)
	}
	if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, "Books")); err != nil {
		t.Fatal("setup didn't create the Books library folder")
	}
	body = getTextbooks(t, h, "")
	for _, want := range []string{`data-free-card="calculus-volume-1"`, `data-free-card="cálculo-volumen-1"`,
		`title="Ann Author · CC BY-NC-SA">Ann Author<`, `action="/books/textbooks/add"`, "3 books"} {
		if !strings.Contains(body, want) {
			t.Fatalf("browse page lacks %q", want)
		}
	}
	if _, _, s := fake.calls(); s != 0 {
		t.Fatal("browsing without a query searched the Open Textbook Library")
	}
	// The re-opened store survives a restart.
	if !textbooks.OpenStore(filepath.Join(h.cfg.DataDir, "openstax-catalog.json")).Ready() {
		t.Fatal("catalog not saved in the data folder")
	}
}

func TestTextbooksSetupFailureSaysWhy(t *testing.T) {
	h, fake := newTextbooksHandler(t)
	fake.catalogErr = errors.New("OpenStax answered 503 Service Unavailable")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/books/textbooks/setup", nil))
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/books/textbooks?error=") {
		t.Fatalf("setup failure redirect = %q", loc)
	}
	u, _ := url.Parse(loc)
	body := getTextbooks(t, h, u.RawQuery)
	if !strings.Contains(body, "Couldn&#39;t get OpenStax&#39;s list of books: OpenStax answered 503") || !strings.Contains(body, "Try again") {
		t.Fatalf("setup page doesn't say why: %s", body)
	}
}

func TestTextbooksSubjectsFilter(t *testing.T) {
	h, _, _ := readyTextbooksHandler(t)
	body := getTextbooks(t, h, "subject=Science")
	if !strings.Contains(body, `data-free-card="biology-2e"`) || strings.Contains(body, `data-free-card="calculus-volume-1"`) {
		t.Fatal("subject didn't filter the books")
	}
	if !strings.Contains(body, `is-active" href="/books/textbooks?subject=Science" aria-current="page">Science`) {
		t.Fatalf("active subject not marked: %s", body)
	}
	if !strings.Contains(body, `href="/books/textbooks?subject=Math">Math <span class="free-count">1</span>`) {
		t.Fatal("facets lack a subject count")
	}
}

func TestTextbooksSearchBothSources(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	fake.otl = []textbooks.OTLBook{{Title: "Active Calculus", Author: "Matt Boelkins", License: "CC BY-NC-SA", Year: "2017",
		Href: "https://open.umn.edu/opentextbooks/textbooks/active-calculus-2-0"}}
	fake.otlTotal = 99
	body := getTextbooks(t, h, "q=calculus")
	if !strings.Contains(body, `data-free-card="calculus-volume-1"`) || strings.Contains(body, `data-free-card="biology-2e"`) {
		t.Fatal("OpenStax search didn't match by title")
	}
	if !strings.Contains(body, `href="https://open.umn.edu/opentextbooks/textbooks/active-calculus-2-0" target="_blank" rel="noopener noreferrer" data-incoming="textbooks"`) {
		t.Fatalf("Open Textbook Library result missing or not a browser link: %s", body)
	}
	if !strings.Contains(body, "99 found") || !strings.Contains(body, "open.umn.edu/opentextbooks/textbooks?q=calculus") {
		t.Fatal("search lacks the total or the More link")
	}
	// The outside section is wrapped for the TV, with its note.
	if !strings.Contains(body, `class="form-help tv-only">The Open Textbook Library opens in a web browser`) {
		t.Fatal("TV note missing")
	}
	if _, _, s := fake.calls(); s != 1 {
		t.Fatalf("searched the Open Textbook Library %d times", s)
	}
	if b := getTextbooks(t, h, "q=c"); !strings.Contains(b, `data-free-card="biology-2e"`) {
		t.Fatal("a one-letter query should browse every book")
	}
	if _, _, s := fake.calls(); s != 1 {
		t.Fatal("a one-letter query searched the Open Textbook Library")
	}
	// Matching runs over subjects and authors too, every word.
	if b := getTextbooks(t, h, "q=science+author"); !strings.Contains(b, `data-free-card="biology-2e"`) || strings.Contains(b, `data-free-card="calculus-volume-1"`) {
		t.Fatal("search by subject and author")
	}
}

func TestTextbooksOTLFailureNeverFailsThePage(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	fake.searchErr = errors.New("timeout")
	body := getTextbooks(t, h, "q=biology")
	if !strings.Contains(body, "The Open Textbook Library didn&#39;t answer.") || !strings.Contains(body, `data-free-card="biology-2e"`) {
		t.Fatalf("page after a failed search: %s", body)
	}
}

func TestTextbooksAddDownloadsAPDFIntoTheLibrary(t *testing.T) {
	h, fake, root := readyTextbooksHandler(t)
	code, res := addTextbookJSON(t, h, "calculus-volume-1")
	if code != http.StatusOK || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/book/reader?id=") {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(root, "Textbooks", "Calculus Volume 1.pdf")
	if data, err := os.ReadFile(dst); err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("saved file: %v", err)
	}
	var title, author string
	if err := h.db.QueryRow(`SELECT title, author FROM books WHERE id=?`, res.BookID).Scan(&title, &author); err != nil ||
		title != "Calculus Volume 1" || author != "Ann Author" {
		t.Fatalf("library row = %q by %q, %v; want OpenStax's title, not the PDF's", title, author, err)
	}
	code, res = addTextbookJSON(t, h, "calculus-volume-1")
	if code != http.StatusOK || res.State != "present" {
		t.Fatalf("second add = %d %+v", code, res)
	}
	if _, p, _ := fake.calls(); p != 1 {
		t.Fatalf("downloaded %d times", p)
	}
	body := getTextbooks(t, h, "")
	if !strings.Contains(body, `href="/book/reader?id=`) {
		t.Fatal("card doesn't open the added book")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "Textbooks"))
	if len(entries) != 1 {
		t.Fatalf("Textbooks folder holds %d entries", len(entries))
	}
}

func TestTextbooksAddRefusals(t *testing.T) {
	h, fake, root := readyTextbooksHandler(t)
	if code, res := addTextbookJSON(t, h, "no-such-book"); code != http.StatusNotFound || res.OK {
		t.Fatalf("unknown slug = %d %+v", code, res)
	}
	fake.pdf = []byte("<html>not a pdf</html>")
	code, res := addTextbookJSON(t, h, "biology-2e")
	if code != http.StatusBadGateway || !strings.Contains(res.Message, "didn't send a PDF") {
		t.Fatalf("non-PDF = %d %+v", code, res)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "Textbooks")); len(entries) != 0 {
		t.Fatalf("a refused download left %d files", len(entries))
	}
	h2, _ := newTextbooksHandler(t)
	if _, err := h2.openstax.Replace(tbCatalog()); err != nil {
		t.Fatal(err)
	}
	if code, res := addTextbookJSON(t, h2, "biology-2e"); code != http.StatusConflict || !strings.Contains(res.Message, "Set up a Books library") {
		t.Fatalf("no library = %d %+v", code, res)
	}
}

// A second Add of a book already downloading is refused, and the page shows
// it downloading rather than offering Add again.
func TestTextbooksAddOneDownloadAtATime(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	fake.pdfStarted, fake.pdfGate = make(chan struct{}), make(chan struct{})
	done := make(chan addResult)
	go func() {
		_, res := addTextbookJSON(t, h, "biology-2e")
		done <- res
	}()
	<-fake.pdfStarted
	if code, res := addTextbookJSON(t, h, "biology-2e"); code != http.StatusConflict || !strings.Contains(res.Message, "already downloading") {
		t.Fatalf("second add while downloading = %d %+v", code, res)
	}
	if body := getTextbooks(t, h, "subject=Science"); !strings.Contains(body, "Downloading…") || strings.Contains(body, `name="id" value="biology-2e"`) {
		t.Fatal("card should show the download, not Add")
	}
	close(fake.pdfGate)
	if res := <-done; !res.OK {
		t.Fatalf("first add = %+v", res)
	}
	if h.textbookBusy(filepath.Join(h.cfg.MediaRoot, "Books", "Textbooks", "Biology 2e.pdf")) {
		t.Fatal("download still marked busy")
	}
}

// Leaving the page while a textbook downloads doesn't throw the download
// away: it finishes and is added to the library.
func TestTextbooksAddOutlivesTheRequest(t *testing.T) {
	h, fake, root := readyTextbooksHandler(t)
	fake.pdfStarted, fake.pdfGate = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan addResult)
	go func() {
		res, _ := h.addTextbook(ctx, "biology-2e")
		done <- res
	}()
	<-fake.pdfStarted
	cancel()
	close(fake.pdfGate)
	if res := <-done; !res.OK || res.BookID == 0 {
		t.Fatalf("add after the request went away = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "Textbooks", "Biology 2e.pdf")); err != nil {
		t.Fatal(err)
	}
	if id := h.bookIDAt(context.Background(), 1, filepath.Join(root, "Textbooks", "Biology 2e.pdf")); id == 0 {
		t.Fatal("saved but not in the library")
	}
}

func uploadTextbook(t *testing.T, h *Handler, filename string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("back", "/books/textbooks?q=x")
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(body)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/textbooks/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	return rec
}

func TestTextbooksUploadTakesPDFAndEPUBOnly(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	for name, want := range map[string]string{"Linear Algebra.pdf": "Linear Algebra.pdf", "Openintro.zip": "Openintro.epub"} {
		body := testPDF("book")
		if strings.HasSuffix(name, ".zip") {
			body = testEPUB()
		}
		rec := uploadTextbook(t, h, name, body)
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/book/reader?id=") {
			t.Fatalf("%s: %d %s", name, rec.Code, loc)
		}
		if _, err := os.Stat(filepath.Join(root, "Textbooks", want)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	rec := uploadTextbook(t, h, "comic.cbz", testCBZ("p1.jpg"))
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/books/textbooks?q=x&error=") || !strings.Contains(loc, "isn%27t+a+PDF+or+an+EPUB") {
		t.Fatalf("a comic was accepted as a textbook: %s", loc)
	}
}
