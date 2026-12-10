package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// nibEPUB is what nib's export writes: titled "Document", no author, the
// whole book in one spine document.
func nibEPUB() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range [][2]string{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{"OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Document</dc:title></metadata>` +
			`<manifest><item id="content" href="content.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="content"/></spine></package>`},
		{"OEBPS/content.xhtml", "<html><body><p>Text</p></body></html>"},
	} {
		w, _ := zw.Create(f[0])
		_, _ = w.Write([]byte(f[1]))
	}
	_ = zw.Close()
	return buf.Bytes()
}

// fakeNib writes a shell script that answers like nib: --version, version
// --json (commands), and export, whose body runs with $out set to -o's
// argument. Every call's arguments are appended to the returned log.
func fakeNib(t *testing.T, dir, version, commands, export string) (path, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake nib is a shell script")
	}
	log = filepath.Join(dir, "nib.log")
	path = filepath.Join(dir, "nib")
	script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$1" in
--version) echo "nib %s"; exit 0;;
version) echo '{"version":"%s","api":1,"commands":[%s],"capabilities":[]}'; exit 0;;
export)
  out=""
  while [ $# -gt 0 ]; do [ "$1" = "-o" ] && out="$2"; shift; done
  %s
  ;;
esac
exit 1
`, log, version, version, commands, export)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

// exportOK copies epub to -o and prints facts, as nib does on success.
func exportOK(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "made.epub")
	if err := os.WriteFile(src, nibEPUB(), 0o644); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`cp %q "$out"; echo '{"v":1,"formulasPicture":2,"formulasDegraded":0}'; exit 0`, src)
}

const exportRefusesScan = `echo '{"v":1}'; echo "nib: export refused: no-text: every page is a picture with no text (a scan); run OCR in Nib first" >&2; exit 3`

// epubFixture: a library (collection coll) holding one PDF with a title,
// author, page count and a place on page 50 of 100, read over the real
// templates. nibPath is what h.nibExport answers.
func epubFixture(t *testing.T, coll, nibPath string) (h *Handler, root string, pdfID int64) {
	t.Helper()
	h = newPagesHandler(t)
	h.nibExport = func() string { return nibPath }
	root = filepath.Join(h.cfg.MediaRoot, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := h.db.Exec("INSERT INTO libraries(name,type,root_path,collection) VALUES('Books','books',?,?)", root, coll)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ := res.LastInsertId()
	pdf := filepath.Join(root, "Psychology 2e.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = h.db.Exec("INSERT INTO books(library_id,abs_path,format,title,author,page_count) VALUES(?,?,'pdf','Psychology 2e','OpenStax',100)", libID, pdf)
	if err != nil {
		t.Fatal(err)
	}
	pdfID, _ = res.LastInsertId()
	if _, err := h.db.Exec("INSERT INTO book_reading_progress(book_id,spine_index,scroll_fraction) VALUES(?,49,0)", pdfID); err != nil {
		t.Fatal(err)
	}
	return h, root, pdfID
}

func postMakeEPUB(t *testing.T, h *Handler, id int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/book/epub", strings.NewReader("id="+strconv.FormatInt(id, 10)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.bookEPUBRoute(rr, req)
	return rr
}

type epubStatus struct {
	State string `json:"state"`
	EPUB  int64  `json:"epub"`
	Error string `json:"error"`
}

func getEPUBStatus(t *testing.T, h *Handler, id int64) epubStatus {
	t.Helper()
	code, body := getPage(t, h, "/book/epub?id="+strconv.FormatInt(id, 10))
	if code != http.StatusOK {
		t.Fatalf("GET /book/epub = %d", code)
	}
	var st epubStatus
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatalf("status %q: %v", body, err)
	}
	return st
}

func readerPage(t *testing.T, h *Handler, id int64) string {
	t.Helper()
	code, body := getPage(t, h, bookReaderHref(id))
	if code != http.StatusOK {
		t.Fatalf("reader = %d", code)
	}
	return body
}

func TestMakeEPUBPutsTheBookBesideThePDF(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export","version"`, exportOK(t, dir))
	h, root, pdfID := epubFixture(t, "", nib)

	if body := readerPage(t, h, pdfID); !strings.Contains(body, `id="bookEpubBtn"`) {
		t.Fatal("the PDF reader offers no Make EPUB")
	}
	if rr := postMakeEPUB(t, h, pdfID); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != bookReaderHref(pdfID) {
		t.Fatalf("POST = %d %q", rr.Code, rr.Header().Get("Location"))
	}
	waitJobsDrained(t, h)

	epub := filepath.Join(root, "Psychology 2e.epub")
	if _, err := os.Stat(epub); err != nil {
		t.Fatalf("no EPUB beside the PDF: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".Psychology 2e.epub.part")); !os.IsNotExist(err) {
		t.Fatalf("the temp is left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Psychology 2e.pdf")); err != nil {
		t.Fatalf("the PDF is gone: %v", err)
	}
	var epubID int64
	var title, author, format string
	if err := h.db.QueryRow("SELECT id, title, author, format FROM books WHERE abs_path=?", epub).Scan(&epubID, &title, &author, &format); err != nil {
		t.Fatalf("the EPUB is not on the shelf: %v", err)
	}
	if title != "Psychology 2e" || author != "OpenStax" || format != "epub" {
		t.Fatalf("EPUB row = %q / %q / %q, want the PDF's title and author", title, author, format)
	}
	var spine int
	var frac float64
	if err := h.db.QueryRow("SELECT spine_index, scroll_fraction FROM book_reading_progress WHERE book_id=?", epubID).Scan(&spine, &frac); err != nil {
		t.Fatalf("the place did not carry over: %v", err)
	}
	if spine != 0 || math.Abs(frac-49.0/99.0) > 1e-9 {
		t.Fatalf("place = %d / %v, want 0 / %v (page 50 of 100)", spine, frac, 49.0/99.0)
	}
	if st := getEPUBStatus(t, h, pdfID); st.State != "done" || st.EPUB != epubID {
		t.Fatalf("status = %+v, want done → %d", st, epubID)
	}
	body := readerPage(t, h, pdfID)
	if !strings.Contains(body, `id="bookEpubLink" href="/book/reader?id=`+strconv.FormatInt(epubID, 10)+`"`) || strings.Contains(body, `id="bookEpubBtn"`) {
		t.Fatal("the PDF reader does not link the EPUB in place of Make EPUB")
	}
}

func TestMakeEPUBShowsNibsReasonAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export"`, exportRefusesScan)
	h, root, pdfID := epubFixture(t, "", nib)

	postMakeEPUB(t, h, pdfID)
	waitJobsDrained(t, h)

	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatalf("the folder holds %d files after a refusal, want only the PDF", len(entries))
	}
	want := "every page is a picture with no text (a scan); run OCR in Nib first"
	if st := getEPUBStatus(t, h, pdfID); st.State != "failed" || st.Error != want {
		t.Fatalf("status = %+v, want failed with nib's words", st)
	}
	body := readerPage(t, h, pdfID)
	if !strings.Contains(body, "Couldn&#39;t make an EPUB: "+want) && !strings.Contains(body, "Couldn't make an EPUB: "+want) {
		t.Fatal("the reader does not say why")
	}
	if !strings.Contains(body, `id="bookEpubBtn"`) {
		t.Fatal("Make EPUB is not offered again after a refusal")
	}
}

func TestMakeEPUBIsOfferedOnlyForAPDFOfTextWithNib(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export"`, exportOK(t, dir))

	h, _, pdfID := epubFixture(t, "", "")
	if strings.Contains(readerPage(t, h, pdfID), `id="bookEpubBtn"`) {
		t.Fatal("Make EPUB shown with no nib that exports")
	}
	if rr := postMakeEPUB(t, h, pdfID); rr.Code != http.StatusConflict {
		t.Fatalf("POST with no nib = %d, want 409", rr.Code)
	}

	for _, coll := range []string{"sheet", "comics"} {
		h, _, pdfID := epubFixture(t, coll, nib)
		if strings.Contains(readerPage(t, h, pdfID), `id="bookEpubBtn"`) {
			t.Fatalf("Make EPUB shown for %s", coll)
		}
		if rr := postMakeEPUB(t, h, pdfID); rr.Code != http.StatusConflict {
			t.Fatalf("POST for %s = %d, want 409", coll, rr.Code)
		}
	}

	h, root, _ := epubFixture(t, "textbooks", nib)
	epub := filepath.Join(root, "Other.epub")
	_ = os.WriteFile(epub, nibEPUB(), 0o644)
	res, _ := h.db.Exec("INSERT INTO books(library_id,abs_path,format,title) SELECT library_id,?,'epub','Other' FROM books LIMIT 1", epub)
	epubID, _ := res.LastInsertId()
	if strings.Contains(readerPage(t, h, epubID), `id="bookEpubBtn"`) {
		t.Fatal("Make EPUB shown on an EPUB")
	}
}

func TestMakeEPUBStartsOneJobPerBook(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export"`, "sleep 1; "+exportOK(t, dir))
	h, _, pdfID := epubFixture(t, "", nib)

	postMakeEPUB(t, h, pdfID)
	postMakeEPUB(t, h, pdfID)
	// Two presses racing past the page's check: the claim alone stops the second.
	b, _ := h.loadBook(t.Context(), pdfID)
	if err := h.startBookEPUB(b); err != nil {
		t.Fatal(err)
	}
	if body := readerPage(t, h, pdfID); !strings.Contains(body, `id="bookEpubStatus"`) || strings.Contains(body, `id="bookEpubBtn"`) {
		t.Fatal("the reader does not say an EPUB is being made")
	}
	if st := getEPUBStatus(t, h, pdfID); st.State != "making" {
		t.Fatalf("status while making = %+v", st)
	}
	var n int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='book_epub'").Scan(&n)
	if n != 1 {
		t.Fatalf("%d book_epub jobs for three presses, want 1", n)
	}
	waitJobsDrained(t, h)
}

// A cover the user chose for the PDF goes with the book, as a copy of its own.
func TestMakeEPUBCarriesAChosenCover(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export"`, exportOK(t, dir))
	h, root, pdfID := epubFixture(t, "", nib)
	thumbs := filepath.Join(h.cfg.DataDir, "thumbs", "books")
	_ = os.MkdirAll(thumbs, 0o755)
	pdfThumb := filepath.Join(thumbs, "book_"+strconv.FormatInt(pdfID, 10)+".webp")
	if err := os.WriteFile(pdfThumb, []byte("chosen cover"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("UPDATE books SET thumb_path=?, cover_manual=1 WHERE id=?", pdfThumb, pdfID); err != nil {
		t.Fatal(err)
	}

	postMakeEPUB(t, h, pdfID)
	waitJobsDrained(t, h)

	var epubID int64
	var thumb string
	var manual int
	if err := h.db.QueryRow("SELECT id, thumb_path, cover_manual FROM books WHERE abs_path=?", filepath.Join(root, "Psychology 2e.epub")).Scan(&epubID, &thumb, &manual); err != nil {
		t.Fatal(err)
	}
	if manual != 1 || thumb == pdfThumb || filepath.Base(thumb) != "book_"+strconv.FormatInt(epubID, 10)+".webp" {
		t.Fatalf("EPUB cover = %q manual=%d, want its own copy, chosen", thumb, manual)
	}
	if b, _ := os.ReadFile(thumb); string(b) != "chosen cover" {
		t.Fatalf("the EPUB's cover holds %q", b)
	}
}

func TestMakeEPUBNeverOverwritesAFile(t *testing.T) {
	dir := t.TempDir()
	nib, log := fakeNib(t, dir, "2.67.8", `"export"`, exportOK(t, dir))
	h, root, pdfID := epubFixture(t, "", nib)
	theirs := filepath.Join(root, "Psychology 2e.epub")
	if err := os.WriteFile(theirs, []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}

	postMakeEPUB(t, h, pdfID)
	waitJobsDrained(t, h)

	if b, _ := os.ReadFile(theirs); string(b) != "not ours" {
		t.Fatal("an existing file was overwritten")
	}
	if st := getEPUBStatus(t, h, pdfID); st.State != "failed" || !strings.Contains(st.Error, "already a file named Psychology 2e.epub") {
		t.Fatalf("status = %+v", st)
	}
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "export") {
		t.Fatal("nib ran although the name was already taken")
	}
}

// A file that appears under the EPUB's name while nib works is still never
// overwritten: the EPUB is linked into place, which refuses an existing name.
func TestMakeEPUBNeverOverwritesAFileThatAppearsMeanwhile(t *testing.T) {
	dir := t.TempDir()
	nib, _ := fakeNib(t, dir, "2.67.8", `"export"`, `echo "not ours" > "$(dirname "$out")/Psychology 2e.epub"; `+exportOK(t, dir))
	h, root, pdfID := epubFixture(t, "", nib)

	postMakeEPUB(t, h, pdfID)
	waitJobsDrained(t, h)

	if b, _ := os.ReadFile(filepath.Join(root, "Psychology 2e.epub")); strings.TrimSpace(string(b)) != "not ours" {
		t.Fatal("a file that appeared meanwhile was overwritten")
	}
	if st := getEPUBStatus(t, h, pdfID); st.State != "failed" || !strings.Contains(st.Error, "already a file named") {
		t.Fatalf("status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, ".Psychology 2e.epub.part")); !os.IsNotExist(err) {
		t.Fatalf("the temp is left behind: %v", err)
	}
}

func TestProbeNibNeverAsksAnOldNibAndNeedsExport(t *testing.T) {
	cases := []struct {
		version, commands string
		ok, askedJSON     bool
	}{
		{"2.10.0", `"export"`, false, false}, // older than version --json: never asked it
		{"2.61.4", `"images","version"`, false, true},
		{"2.67.8", `"export","version"`, true, true},
	}
	for _, c := range cases {
		dir := t.TempDir()
		nib, log := fakeNib(t, dir, c.version, c.commands, "exit 0")
		ok, version, err := probeNib(nib)
		if ok != c.ok || version != c.version || err != nil {
			t.Fatalf("%s: probe = %v %q %v, want %v", c.version, ok, version, err, c.ok)
		}
		calls, _ := os.ReadFile(log)
		if strings.Contains(string(calls), "version --json") != c.askedJSON {
			t.Fatalf("%s: calls %q, asked version --json want %v", c.version, calls, c.askedJSON)
		}
		if strings.Contains(string(calls), "export") {
			t.Fatalf("%s: the probe ran export", c.version)
		}
	}
}

func TestInstalledNibIsAskedOncePerBinary(t *testing.T) {
	dir := t.TempDir()
	nib, log := fakeNib(t, dir, "2.67.8", `"export"`, "exit 0")
	t.Setenv("PATH", dir)
	h := &Handler{}
	if got := h.installedNib(); got != nib {
		t.Fatalf("installedNib = %q, want %q", got, nib)
	}
	h.installedNib()
	if calls, _ := os.ReadFile(log); strings.Count(string(calls), "--version") != 1 {
		t.Fatalf("probed again for the same binary: %q", calls)
	}
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(nib, later, later) // a new nib installed under the same name
	h.installedNib()
	if calls, _ := os.ReadFile(log); strings.Count(string(calls), "--version") != 2 {
		t.Fatalf("a changed binary was not asked again: %q", calls)
	}
}
