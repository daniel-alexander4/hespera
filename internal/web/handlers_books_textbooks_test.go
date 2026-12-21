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

	"hespera/internal/config"
	"hespera/internal/textbooks"
)

// The tab is tested against its real template: what the user sees is the
// point, and a stub would let a template error through.

const tbPDF = "https://assets.openstax.org/media/documents/"

// tbCalculusUUID is Calculus Volume 1's archive id. Only Calculus carries
// one in the fake catalog, so it is added as an EPUB and Biology as a PDF.
const tbCalculusUUID = "8b89d172-2927-466f-8661-01abc7ccdba4"

func tbCatalog() []byte { return tbCatalogWith(tbCalculusUUID) }

// tbCatalogWith is the catalog with calculusUUID as Calculus's archive id
// ("" for a catalog saved before the EPUB path).
func tbCatalogWith(calculusUUID string) []byte {
	book := func(slug, title, subject, license, uuid string) string {
		return `{"meta":{"slug":"` + slug + `"},"title":"` + title + `","book_state":"live",` +
			`"cover_url":"` + tbPDF + slug + `.svg","high_resolution_pdf_url":"` + tbPDF + slug + `.pdf",` +
			`"license_name":"` + license + `","book_uuid":"` + uuid + `","authors":[{"value":{"name":"Ann Author"}}],` +
			`"book_subjects":[{"subject_name":"` + subject + `"}]}`
	}
	return []byte(`{"items":[` + strings.Join([]string{
		book("calculus-volume-1", "Calculus Volume 1", "Math", "Creative Commons Attribution-NonCommercial-ShareAlike License", calculusUUID),
		book("biology-2e", "Biology 2e", "Science", "Creative Commons Attribution License", ""),
		book("cálculo-volumen-1", "Cálculo volumen 1", "Matemáticas", "Creative Commons Attribution License", ""),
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
	catalog    []byte // nil → tbCatalog()
	epubs      []string
	epubErr    error
	epub       []byte        // nil → a small valid EPUB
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
	data := f.catalog
	if data == nil {
		data = tbCatalog()
	}
	_, err := w.Write(data)
	return err
}

func (f *fakeTextbooks) EPUB(ctx context.Context, b textbooks.Book, w io.Writer) error {
	f.mu.Lock()
	f.epubs = append(f.epubs, b.Slug)
	f.mu.Unlock()
	if f.epubErr != nil {
		w.Write([]byte("PK partial")) // a failed build leaves a half-written temp
		return f.epubErr
	}
	body := f.epub
	if body == nil {
		body = testEPUB()
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeTextbooks) epubCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.epubs)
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
	// An add queues a cover job that outlives the request; Shutdown cancels
	// it and waits for the job worker before the DB closes.
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	fake := &fakeTextbooks{}
	h.textbooksSrc = fake
	return h, fake
}

// readyTextbooksHandler adds a Books library of the user's own (My books'
// uploads go there; Textbooks' adds go to Free Resources/Textbooks — tbRoot) and
// loads the catalog.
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

// tbRoot is where the Textbooks library is, or will be: the first add makes it.
func tbRoot(h *Handler) string {
	return filepath.Join(h.cfg.MediaRoot, openMediaDir, "Textbooks")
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
	if !strings.Contains(body, `action="/books/textbooks/setup"`) || !strings.Contains(body, "saved in <strong>"+filepath.Join(openMediaDir, "Textbooks")+"</strong>") {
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
	// Set up fetches the catalog only: the first add makes the library.
	var libs int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM libraries").Scan(&libs)
	if libs != 0 {
		t.Fatalf("Set up made %d libraries, want none", libs)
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

// A book with an online edition is added as the EPUB built from it, never
// the PDF (EPUB over PDF).
func TestTextbooksAddBuildsTheEPUBWhenThereIsAnOnlineEdition(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	code, res := addTextbookJSON(t, h, "calculus-volume-1")
	if code != http.StatusOK || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/book/reader?id=") {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(tbRoot(h), "Calculus Volume 1.epub")
	if data, err := os.ReadFile(dst); err != nil || !bytes.HasPrefix(data, []byte("PK")) {
		t.Fatalf("saved EPUB: %v", err)
	}
	lib, ok, _ := h.findOpenLibrary(context.Background(), "textbooks", "books")
	if !ok || lib.Root != tbRoot(h) {
		t.Fatalf("textbooks library = %+v %v", lib, ok)
	}
	if id := h.bookIDAt(context.Background(), lib.ID, dst); id != res.BookID {
		t.Fatalf("library row for the EPUB = %d, add said %d", id, res.BookID)
	}
	if _, p, _ := fake.calls(); p != 0 || fake.epubCalls() != 1 {
		t.Fatalf("pdf downloads = %d, epub builds = %d; want 0 and 1", p, fake.epubCalls())
	}
	code, res = addTextbookJSON(t, h, "calculus-volume-1")
	if code != http.StatusOK || res.State != "present" || fake.epubCalls() != 1 {
		t.Fatalf("second add = %d %+v after %d builds", code, res, fake.epubCalls())
	}
	if entries, _ := os.ReadDir(tbRoot(h)); len(entries) != 1 {
		t.Fatalf("Textbooks folder holds %d entries", len(entries))
	}
}

// A build that fails, or whose EPUB doesn't read back, leaves nothing behind
// and the book is added as its PDF instead.
func TestTextbooksAddFallsBackToThePDF(t *testing.T) {
	for name, set := range map[string]func(*fakeTextbooks){
		"build fails":            func(f *fakeTextbooks) { f.epubErr = errors.New("archive said no") },
		"EPUB doesn't read back": func(f *fakeTextbooks) { f.epub = []byte("PK not really a zip") },
	} {
		t.Run(name, func(t *testing.T) {
			h, fake, _ := readyTextbooksHandler(t)
			set(fake)
			code, res := addTextbookJSON(t, h, "calculus-volume-1")
			if code != http.StatusOK || !res.OK {
				t.Fatalf("add = %d %+v", code, res)
			}
			if _, p, _ := fake.calls(); p != 1 || fake.epubCalls() != 1 {
				t.Fatalf("pdf downloads = %d, epub builds = %d; want 1 and 1", p, fake.epubCalls())
			}
			entries, _ := os.ReadDir(tbRoot(h))
			if len(entries) != 1 || entries[0].Name() != "Calculus Volume 1.pdf" {
				t.Fatalf("Textbooks folder = %v; want only the PDF", entries)
			}
		})
	}
}

// A catalog saved before the EPUB path has no archive ids: Add refreshes it
// once and builds the EPUB.
func TestTextbooksAddRefreshesAnOldCatalogForTheArchiveID(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	if _, err := h.openstax.Replace(tbCatalogWith("")); err != nil {
		t.Fatal(err)
	}
	if code, res := addTextbookJSON(t, h, "calculus-volume-1"); code != http.StatusOK || !res.OK {
		t.Fatalf("add = %d %+v", code, res)
	}
	if c, p, _ := fake.calls(); c != 1 || p != 0 || fake.epubCalls() != 1 {
		t.Fatalf("catalog fetches = %d, pdf = %d, epub = %d; want 1, 0, 1", c, p, fake.epubCalls())
	}
	if _, err := os.Stat(filepath.Join(tbRoot(h), "Calculus Volume 1.epub")); err != nil {
		t.Fatal(err)
	}
}

// A book OpenStax has no online edition of is added as its PDF.
func TestTextbooksAddDownloadsAPDFWithoutAnOnlineEdition(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	code, res := addTextbookJSON(t, h, "biology-2e")
	if code != http.StatusOK || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/book/reader?id=") {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(tbRoot(h), "Biology 2e.pdf")
	if data, err := os.ReadFile(dst); err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("saved file: %v", err)
	}
	var title, author string
	if err := h.db.QueryRow(`SELECT title, author FROM books WHERE id=?`, res.BookID).Scan(&title, &author); err != nil ||
		title != "Biology 2e" || author != "Ann Author" {
		t.Fatalf("library row = %q by %q, %v; want OpenStax's title, not the PDF's", title, author, err)
	}
	code, res = addTextbookJSON(t, h, "biology-2e")
	if code != http.StatusOK || res.State != "present" {
		t.Fatalf("second add = %d %+v", code, res)
	}
	if c, p, _ := fake.calls(); c != 0 || p != 1 || fake.epubCalls() != 0 {
		t.Fatalf("catalog fetches = %d, downloads = %d, EPUB builds = %d; want 0, 1, 0 (a current catalog is OpenStax's answer)", c, p, fake.epubCalls())
	}
	body := getTextbooks(t, h, "")
	if !strings.Contains(body, `href="/book/reader?id=`) {
		t.Fatal("card doesn't open the added book")
	}
	entries, _ := os.ReadDir(tbRoot(h))
	if len(entries) != 1 {
		t.Fatalf("Textbooks folder holds %d entries", len(entries))
	}
}

func TestTextbooksAddRefusals(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	if code, res := addTextbookJSON(t, h, "no-such-book"); code != http.StatusNotFound || res.OK {
		t.Fatalf("unknown slug = %d %+v", code, res)
	}
	fake.pdf = []byte("<html>not a pdf</html>")
	code, res := addTextbookJSON(t, h, "biology-2e")
	if code != http.StatusBadGateway || !strings.Contains(res.Message, "didn't send a PDF") {
		t.Fatalf("non-PDF = %d %+v", code, res)
	}
	if entries, _ := os.ReadDir(tbRoot(h)); len(entries) != 0 {
		t.Fatalf("a refused download left %d files", len(entries))
	}
	h2, _ := newTextbooksHandler(t)
	if _, err := h2.openstax.Replace(tbCatalog()); err != nil {
		t.Fatal(err)
	}
	// No library at all: the add makes the Textbooks library under Free Resources.
	if code, res := addTextbookJSON(t, h2, "biology-2e"); code != http.StatusOK || !res.OK {
		t.Fatalf("no library = %d %+v", code, res)
	}
	if lib, ok, err := h2.findOpenLibrary(context.Background(), "textbooks", "books"); err != nil || !ok || lib.Root != tbRoot(h2) {
		t.Fatalf("textbooks library = %+v %v %v", lib, ok, err)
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
	if h.textbookBusy(filepath.Join(tbRoot(h), "Biology 2e")) {
		t.Fatal("download still marked busy")
	}
}

// Leaving the page while a textbook downloads doesn't throw the download
// away: it finishes and is added to the library.
func TestTextbooksAddOutlivesTheRequest(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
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
	if _, err := os.Stat(filepath.Join(tbRoot(h), "Biology 2e.pdf")); err != nil {
		t.Fatal(err)
	}
	lib, ok, _ := h.findOpenLibrary(context.Background(), "textbooks", "books")
	if !ok {
		t.Fatal("no Textbooks library")
	}
	if id := h.bookIDAt(context.Background(), lib.ID, filepath.Join(tbRoot(h), "Biology 2e.pdf")); id == 0 {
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
	h, _, _ := readyTextbooksHandler(t)
	for name, want := range map[string]string{"Linear Algebra.pdf": "Linear Algebra.pdf", "Openintro.zip": "Openintro.epub"} {
		body := testPDF("book")
		if strings.HasSuffix(name, ".zip") {
			body = testEPUB()
		}
		rec := uploadTextbook(t, h, name, body)
		wantLoc := "/book/reader?id=" // a PDF goes to its cover first
		if strings.HasSuffix(want, ".pdf") {
			wantLoc = "/books/cover?"
		}
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, wantLoc) {
			t.Fatalf("%s: %d %s", name, rec.Code, loc)
		}
		if _, err := os.Stat(filepath.Join(tbRoot(h), want)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	rec := uploadTextbook(t, h, "comic.cbz", testCBZ("p1.jpg"))
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/books/textbooks?q=x&error=") || !strings.Contains(loc, "isn%27t+a+PDF+or+an+EPUB") {
		t.Fatalf("a comic was accepted as a textbook: %s", loc)
	}
}
