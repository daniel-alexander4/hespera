package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"hespera/internal/sheetmusic"
)

// mutopiaRecord builds one musiccache.dat record (the file's fixed line order).
func mutopiaRecord(id int, dir, name, letter, title, composer, instruments, style string) string {
	l := make([]string, 32)
	l[0], l[1], l[2] = fmt.Sprint(id), dir, name
	l[8], l[6] = letter, letter
	l[9] = name + "-preview.svg"
	l[10], l[11] = "0", "0"
	l[12], l[13], l[16], l[18], l[22] = title, composer, instruments, style, "Public Domain"
	return "**********\n" + strings.Join(l, "\n") + "\n"
}

func testMutopiaCatalog() []byte {
	body := mutopiaRecord(2247, "AbtF/", "Vocalise1", "Vocalise1-let.pdf", "Vocalise № 1", "F. Abt (1819–1885)", "Voice, Piano", "Romantic") +
		mutopiaRecord(359, "BachJS/BWV1007/", "cs1", "cs1-let-pdfs.zip", "Cello Suite No. 1", "J. S. Bach (1685–1750)", "Cello", "Baroque") +
		mutopiaRecord(12, "BachJS/", "air", "air-let.pdf", "Air on the G String", "J. S. Bach (1685–1750)", "Piano", "Baroque") +
		mutopiaRecord(666, "BachJS/", "evil", "evil-let.pdf", "../../../escape", "../..", "Piano", "Baroque")
	table := "0001:0000000\n"
	return []byte(fmt.Sprintf("%012d\n", 13+len(table)) + table + body)
}

func testPDF(label string) []byte { return []byte("%PDF-1.4\n% " + label + "\n%%EOF\n") }

func testPartsZip() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string][]byte{
		"cs1/cs1-prelude-let.pdf": testPDF("prelude"),
		"cs1/cs1-gigue-let.pdf":   testPDF("gigue"),
		"cs1/cs1-score-let.pdf":   testPDF("score"),
		"../../evil-let.pdf":      testPDF("evil"),
		"readme.txt":              []byte("not a score"),
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write(body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

// fakeSheet stands in for mutopiaproject.org and IMSLP, counting every call so
// a test can prove nothing was contacted.
type fakeSheet struct {
	mu        sync.Mutex
	catalogs  int
	scores    []int
	searches  []string
	works     []string
	score     []byte // nil → a PDF, or the parts zip for a zipped piece
	scoreErr  error
	searchErr error
	files     []sheetmusic.ScoreFile
	workErr   error
}

func (f *fakeSheet) MutopiaCatalog(ctx context.Context, w io.Writer) error {
	f.mu.Lock()
	f.catalogs++
	f.mu.Unlock()
	_, err := w.Write(testMutopiaCatalog())
	return err
}

func (f *fakeSheet) MutopiaScore(ctx context.Context, p sheetmusic.Piece, w io.Writer) error {
	f.mu.Lock()
	f.scores = append(f.scores, p.ID)
	f.mu.Unlock()
	if f.scoreErr != nil {
		return f.scoreErr
	}
	body := f.score
	if body == nil {
		body = testPDF(p.Title)
		if p.Zipped() {
			body = testPartsZip()
		}
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeSheet) IMSLPSearch(ctx context.Context, q string, limit int) ([]sheetmusic.Work, error) {
	f.mu.Lock()
	f.searches = append(f.searches, q)
	f.mu.Unlock()
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	return []sheetmusic.Work{{Title: "Cello Suite No.1, BWV 1007 (Bach, Johann Sebastian)", Name: "Cello Suite No.1, BWV 1007", Composer: "Johann Sebastian Bach"}}, nil
}

func (f *fakeSheet) IMSLPWork(ctx context.Context, title string) ([]sheetmusic.ScoreFile, error) {
	f.mu.Lock()
	f.works = append(f.works, title)
	f.mu.Unlock()
	return f.files, f.workErr
}

func (f *fakeSheet) calls() (catalogs, scores, searches, works int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.catalogs, len(f.scores), len(f.searches), len(f.works)
}

func newSheetHandler(t *testing.T) (*Handler, *fakeSheet, string) {
	t.Helper()
	h, _ := newTestHandler(t)
	fake := &fakeSheet{}
	h.sheet = fake
	t.Cleanup(func() { h.Shutdown() })
	return h, fake, h.cfg.MediaRoot
}

// readySheetHandler adds a Books library and loads the catalog directly.
func readySheetHandler(t *testing.T) (*Handler, *fakeSheet, string) {
	t.Helper()
	h, fake, media := newSheetHandler(t)
	root := filepath.Join(media, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.sheetCatalog.Replace(testMutopiaCatalog()); err != nil {
		t.Fatal(err)
	}
	return h, fake, root
}

func getSheet(t *testing.T, h *Handler, rawQuery string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.booksSheet(rec, httptest.NewRequest(http.MethodGet, "/books/sheet?"+rawQuery, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/sheet?%s = %d: %s", rawQuery, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func addSheet(t *testing.T, h *Handler, id string) (int, addResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/books/sheet/add", strings.NewReader(url.Values{"id": {id}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.booksSheetAdd(rec, req)
	var res addResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("add reply not JSON: %s", rec.Body)
	}
	return rec.Code, res
}

func TestSheetMusicContactsNothingBeforeSetup(t *testing.T) {
	h, fake, _ := newSheetHandler(t)
	body := getSheet(t, h, "q=bach")
	if !strings.Contains(body, `id="setup">setup needs-library`) {
		t.Fatalf("first visit should offer set up: %s", body)
	}
	// With a Books library already there (Free books set one up) the page
	// still waits for Set up before it searches anything.
	root := filepath.Join(h.cfg.MediaRoot, "Books")
	_ = os.MkdirAll(root, 0o755)
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if body := getSheet(t, h, "q=bach"); !strings.Contains(body, `id="setup">setup</p>`) {
		t.Fatalf("library but no catalog should offer set up (no library to create): %s", body)
	}
	var jobs int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", mutopiaCatalogJob).Scan(&jobs)
	c, s, q, w := fake.calls()
	if c+s+q+w != 0 || jobs != 0 {
		t.Fatalf("contacted before Set up: %d catalog, %d scores, %d IMSLP searches, %d works, %d jobs", c, s, q, w, jobs)
	}
}

func TestSheetMusicSetupCreatesLibraryAndFetchesCatalog(t *testing.T) {
	h, fake, media := newSheetHandler(t)
	rec := httptest.NewRecorder()
	h.booksSheetSetup(rec, httptest.NewRequest(http.MethodPost, "/books/sheet/setup", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/books/sheet" {
		t.Fatalf("setup = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	libs, _ := h.bookLibraries(context.Background())
	if len(libs) != 1 || libs[0].Root != filepath.Join(media, "Books") {
		t.Fatalf("libraries: %+v", libs)
	}
	waitForJobTerminal(t, h.db, mutopiaCatalogJob)
	if !h.sheetCatalog.Ready() {
		t.Fatal("catalog not loaded")
	}
	if c, _, _, _ := fake.calls(); c != 1 {
		t.Fatalf("catalog downloads: %d", c)
	}
	// Setting up Sheet music must not fetch Gutenberg's catalog too.
	var gj int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", gutenbergCatalogJob).Scan(&gj)
	if gj != 0 {
		t.Fatal("Sheet music setup started a Gutenberg download")
	}
	if body := getSheet(t, h, ""); !strings.Contains(body, `class="cat" href="/books/sheet?style=Baroque">Baroque 3`) {
		t.Fatalf("styles landing: %s", body)
	}
}

func TestSheetMusicSearchSpansAllThreeSources(t *testing.T) {
	h, fake, _ := readySheetHandler(t)
	body := getSheet(t, h, "q=bach")
	for _, want := range []string{
		`class="composer" href="/books/sheet?composer=J.&#43;S.&#43;Bach&#43;%281685%E2%80%931750%29">J. S. Bach (1685–1750) 2`,
		`Air on the G String|J. S. Bach`,
		`class="imslp" href="/books/sheet/imslp?title=Cello&#43;Suite&#43;No.1%2C&#43;BWV&#43;1007&#43;%28Bach%2C&#43;Johann&#43;Sebastian%29">Cello Suite No.1, BWV 1007|Johann Sebastian Bach`,
		`id="cpdl" href="https://www.cpdl.org/wiki/index.php?search=bach&amp;title=Special%3ASearch"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("search page missing %q:\n%s", want, body)
		}
	}
	if _, _, q, _ := fake.calls(); q != 1 {
		t.Fatalf("IMSLP searches: %d", q)
	}
	// Add all belongs to a composer/instrument/style list, never a search.
	if strings.Contains(body, `id="addall"`) {
		t.Fatal("a search offered Add all")
	}
	// Paging the Mutopia grid (the ?grid=1 fragment, page 2) never asks IMSLP again.
	_ = getSheet(t, h, "q=bach&grid=1")
	_ = getSheet(t, h, "q=bach&page=2")
	if _, _, q, _ := fake.calls(); q != 1 {
		t.Fatalf("IMSLP was asked again while paging: %d", q)
	}
	// A one-letter query searches nothing anywhere.
	_ = getSheet(t, h, "q=b")
	if _, _, q, _ := fake.calls(); q != 1 {
		t.Fatal("IMSLP searched for one letter")
	}
}

func TestSheetMusicIMSLPFailureDoesNotFailThePage(t *testing.T) {
	h, fake, _ := readySheetHandler(t)
	fake.searchErr = errors.New("bot check")
	body := getSheet(t, h, "q=bach")
	if !strings.Contains(body, `id="imslp-error"`) || !strings.Contains(body, "Air on the G String") {
		t.Fatalf("IMSLP failure should leave Mutopia's results and a note: %s", body)
	}
}

func TestSheetMusicAddPDFIsIdempotent(t *testing.T) {
	h, fake, root := readySheetHandler(t)
	code, res := addSheet(t, h, "12")
	if code != 200 || !res.OK || res.State != "added" || res.BookID == 0 {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(root, "Sheet Music", "J. S. Bach", "Air on the G String (mutopia-12).pdf")
	if b, err := os.ReadFile(dst); err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("file: %v", err)
	}
	code, res = addSheet(t, h, "12")
	if code != 200 || res.State != "present" {
		t.Fatalf("second add = %d %+v", code, res)
	}
	if _, s, _, _ := fake.calls(); s != 1 {
		t.Fatalf("downloads: %d, want 1", s)
	}
	if body := getSheet(t, h, "style=Baroque"); !strings.Contains(body, "Air on the G String|J. S. Bach (1685–1750)|read") {
		t.Fatalf("card should read Read: %s", body)
	}
}

func TestSheetMusicAddZipUnpacksOnlyPDFsFlat(t *testing.T) {
	h, _, root := readySheetHandler(t)
	code, res := addSheet(t, h, "359")
	if code != 200 || !res.OK || res.BookID == 0 {
		t.Fatalf("add = %d %+v", code, res)
	}
	dir := filepath.Join(root, "Sheet Music", "J. S. Bach", "Cello Suite No. 1 (mutopia-359)")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "cs1-gigue-let.pdf,cs1-prelude-let.pdf,cs1-score-let.pdf,evil-let.pdf" {
		t.Fatalf("unpacked %v", names)
	}
	if _, err := os.Stat(filepath.Join(root, "Sheet Music", "evil-let.pdf")); err == nil {
		t.Fatal("a zip entry escaped its folder")
	}
	var n int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM books WHERE abs_path LIKE ?", dir+"%").Scan(&n)
	if n != 4 {
		t.Fatalf("books rows for the parts: %d", n)
	}
	// Read opens the full score, not the part that sorts first by name.
	var opened string
	_ = h.db.QueryRow("SELECT abs_path FROM books WHERE id=?", res.BookID).Scan(&opened)
	if filepath.Base(opened) != "cs1-score-let.pdf" {
		t.Fatalf("Read opens %q, want the score", opened)
	}
}

func TestSheetMusicBadDownloadsLeaveNothingBehind(t *testing.T) {
	h, fake, root := readySheetHandler(t)
	for name, body := range map[string][]byte{"html instead of pdf": []byte("<html>bot check</html>")} {
		fake.score = body
		if code, res := addSheet(t, h, "12"); code != http.StatusBadGateway || res.OK {
			t.Fatalf("%s: %d %+v", name, code, res)
		}
	}
	fake.score = []byte("not a zip")
	if code, _ := addSheet(t, h, "359"); code != http.StatusBadGateway {
		t.Fatalf("bad zip: %d", code)
	}
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("cs1-let.pdf")
	_, _ = w.Write([]byte("<html>not a pdf</html>"))
	_ = zw.Close()
	fake.score = zbuf.Bytes()
	if code, _ := addSheet(t, h, "359"); code != http.StatusBadGateway {
		t.Fatalf("zip of non-PDFs: %d", code)
	}
	fake.score, fake.scoreErr = nil, errors.New("network down")
	if code, _ := addSheet(t, h, "2247"); code != http.StatusBadGateway {
		t.Fatalf("network failure: %d", code)
	}
	_ = filepath.WalkDir(filepath.Join(root, "Sheet Music"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("left behind: %s", p)
		}
		if err == nil && d.IsDir() && strings.HasPrefix(d.Name(), ".") {
			t.Errorf("temp folder left behind: %s", p)
		}
		return nil
	})
}

func TestSheetMusicAddRefusals(t *testing.T) {
	h, fake, root := readySheetHandler(t)
	for id, want := range map[string]int{"x": 400, "0": 400, "99999": 404} {
		if code, _ := addSheet(t, h, id); code != want {
			t.Fatalf("add %s = %d, want %d", id, code, want)
		}
	}
	if _, s, _, _ := fake.calls(); s != 0 {
		t.Fatalf("refused adds downloaded: %d", s)
	}
	// The hostile record's title ("../../../escape") and composer ("../..")
	// land as plain names under Sheet Music, never above it.
	if code, res := addSheet(t, h, "666"); code != 200 || !res.OK {
		t.Fatalf("hostile-named add = %d %+v", code, res)
	}
	found := ""
	_ = filepath.WalkDir(filepath.Dir(root), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(p, "mutopia-666") {
			found = p
		}
		return nil
	})
	if !strings.HasPrefix(found, filepath.Join(root, "Sheet Music")+string(filepath.Separator)) {
		t.Fatalf("hostile piece landed at %q, outside Sheet Music", found)
	}
}

func uploadPDF(t *testing.T, h *Handler, filename string, body []byte, back string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("back", back)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(body)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/sheet/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.booksSheetUpload(rec, req)
	return rec
}

func TestSheetMusicUploadFilesAPDF(t *testing.T) {
	h, _, root := readySheetHandler(t)
	rec := uploadPDF(t, h, `C:\Users\me\Downloads\IMSLP12345-Bach.pdf`, testPDF("upload"), "/books/sheet/imslp?title=X")
	loc := rec.Header().Get("Location")
	if back, n := viaCover(t, loc); rec.Code != http.StatusSeeOther || back != "/books/sheet/imslp?title=X&added=1" || n != 1 {
		t.Fatalf("upload = %d %s", rec.Code, loc)
	}
	if _, err := os.Stat(filepath.Join(root, "Sheet Music", "IMSLP12345-Bach.pdf")); err != nil {
		t.Fatal(err)
	}
	// The same name again keeps both.
	_ = uploadPDF(t, h, "IMSLP12345-Bach.pdf", testPDF("again"), "")
	if _, err := os.Stat(filepath.Join(root, "Sheet Music", "IMSLP12345-Bach (2).pdf")); err != nil {
		t.Fatal(err)
	}
}

func TestSheetMusicUploadRefusals(t *testing.T) {
	h, _, root := readySheetHandler(t)
	cases := []struct {
		name, file, back string
		body             []byte
		wantLoc          string
	}{
		{"not a pdf", "evil.pdf", "/books/sheet?q=bach", []byte("<script>alert(1)</script>"), "/books/sheet?q=bach&error="},
		{"off-site back", "x.pdf", "https://evil.example/", []byte("MZ"), "/books/sheet?error="},
		{"scheme-relative back", "x.pdf", "//evil.example/books/sheet", []byte("MZ"), "/books/sheet?error="},
	}
	for _, c := range cases {
		rec := uploadPDF(t, h, c.file, c.body, c.back)
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, c.wantLoc) {
			t.Fatalf("%s: %d %s", c.name, rec.Code, loc)
		}
	}
	rec := uploadPDF(t, h, "../../../../escape.pdf", testPDF("x"), "")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("traversal name: %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(root, "Sheet Music", "escape.pdf")); err != nil {
		t.Fatalf("a traversal name should land, as its base name, under Sheet Music: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "Sheet Music"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temp left behind: %s", e.Name())
		}
	}
}

func TestSheetMusicIMSLPWorkPage(t *testing.T) {
	h, fake, _ := readySheetHandler(t)
	fake.files = []sheetmusic.ScoreFile{
		{Name: "PMLP01-score.pdf", Description: "Complete Score", Copyright: "Public Domain"},
		{Name: "PMLP01-cello.pdf", Description: "Cello part", Copyright: "Non-PD US"},
		{Name: "PMLP01-edition.pdf", Description: "Modern edition", Copyright: "Public Domain (dedicated)"},
		{Name: "PMLP01-engraving.zip", Description: "Engraving files (XML)", Copyright: "Public Domain"},
	}
	get := func(q string) (int, string) {
		rec := httptest.NewRecorder()
		h.booksSheetIMSLP(rec, httptest.NewRequest(http.MethodGet, "/books/sheet/imslp?"+q, nil))
		return rec.Code, rec.Body.String()
	}
	code, body := get("title=" + url.QueryEscape("Cello Suite No.1, BWV 1007 (Bach, Johann Sebastian)"))
	if code != 200 || !strings.Contains(body, "<h1>Cello Suite No.1, BWV 1007|Johann Sebastian Bach</h1>") ||
		!strings.Contains(body, `href="https://imslp.org/wiki/File:PMLP01-score.pdf">Complete Score|Public Domain|pd`) ||
		!strings.Contains(body, `Cello part|Non-PD US</a>`) || !strings.Contains(body, `id="upload"`) {
		t.Fatalf("work page: %d %s", code, body)
	}
	if !strings.Contains(body, `Modern edition|Public Domain (dedicated)|pd`) {
		t.Fatalf("a dedicated public-domain file should read as public domain: %s", body)
	}
	if strings.Contains(body, "Engraving files") {
		t.Fatal("a non-PDF engraving file was listed")
	}
	fake.workErr = sheetmusic.ErrNoWork
	if _, body := get("title=Nope"); !strings.Contains(body, `id="err"`) {
		t.Fatalf("missing work: %s", body)
	}
	for _, bad := range []string{"", "title=", "title=" + url.QueryEscape("a|b")} {
		if code, _ := get(bad); code != 404 {
			t.Fatalf("?%s = %d", bad, code)
		}
	}
}

func TestBooksBackStaysOnTheCatalogTabs(t *testing.T) {
	for back, want := range map[string]string{
		"/books/sheet?q=x":       "/books/sheet?q=x",
		"/books/sheet/imslp?t=1": "/books/sheet/imslp?t=1",
		"/books/free?lang=all":   "/books/free?lang=all",
		"/books/freedom":         "/def",
		"//evil.example":         "/def",
		"https://evil.example":   "/def",
		"/books/sheet\r\nX: y":   "/def",
		"/books/sheet\\@evil":    "/def",
		"/books/sheet?q=\r\nX:y": "/def",
		"/books/sheet/\\evil":    "/def",
		"":                       "/def",
	} {
		if got := booksBack(back, "/def", ""); got != want {
			t.Errorf("booksBack(%q) = %q, want %q", back, got, want)
		}
	}
}

func TestSheetMusicRealTemplates(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: db})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	fake := &fakeSheet{files: []sheetmusic.ScoreFile{{Name: "a.pdf", Description: "Score", Copyright: "Public Domain", Edition: "Leipzig, 1890"}}}
	h.sheet = fake

	render := func(path, q string, fn http.HandlerFunc) string {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest(http.MethodGet, path+"?"+q, nil))
		if rec.Code != 200 {
			t.Fatalf("GET %s?%s = %d: %s", path, q, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := render("/books/sheet", "", h.booksSheet); !strings.Contains(body, "Set up") || !strings.Contains(body, `href="/books/sheet" aria-current="page"`) {
		t.Fatalf("setup state: %s", body)
	}
	root := filepath.Join(media, "Books")
	_ = os.MkdirAll(root, 0o755)
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.sheetCatalog.Replace(testMutopiaCatalog()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "q=bach", "q=zzzz", "style=Baroque", url.Values{"composer": {"J. S. Bach (1685–1750)"}}.Encode()} {
		body := render("/books/sheet", q, h.booksSheet)
		if !strings.Contains(body, "Sheet music") || !strings.Contains(body, "Add PDFs you downloaded") {
			t.Fatalf("?%s: tab or upload missing", q)
		}
		if q == "q=bach" && (!strings.Contains(body, "From IMSLP") || !strings.Contains(body, "Search CPDL for") || !strings.Contains(body, "BachJS/air/air-preview.svg")) {
			t.Fatalf("search page: %s", body)
		}
		if q == "style=Baroque" && !strings.Contains(body, "Add all 3") {
			t.Fatalf("style list missing Add all: %s", body)
		}
	}
	rec := httptest.NewRecorder()
	h.booksSheet(rec, httptest.NewRequest(http.MethodGet, "/books/sheet?q=bach&grid=1", nil))
	if !strings.Contains(rec.Body.String(), "data-free-card") || strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("grid fragment: %s", rec.Body)
	}
	body := render("/books/sheet/imslp", "title="+url.QueryEscape("Cello Suite (Bach, J. S.)"), h.booksSheetIMSLP)
	if !strings.Contains(body, "Public Domain") || !strings.Contains(body, "https://imslp.org/wiki/File:a.pdf") || !strings.Contains(body, "Leipzig, 1890") {
		t.Fatalf("work page: %s", body)
	}
	// The Free books tab bar gained the third tab.
	if body := render("/books", "", h.booksHome); !strings.Contains(body, `href="/books/sheet"`) {
		t.Fatal("My books has no Sheet music tab")
	}
}
