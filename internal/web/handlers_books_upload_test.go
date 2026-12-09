package web

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type upFile struct {
	name string
	body []byte
}

// uploadFiles posts every file under the one "file" field, the way a
// <input type=file multiple> sends them.
func uploadFiles(t *testing.T, h *Handler, target, back string, files ...upFile) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("back", back)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("file", f.name)
		_, _ = fw.Write(f.body)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	return rec
}

// viaCover reads a redirect through the cover page: where its Done returns,
// and how many PDFs it offers. Any other location comes back unchanged.
func viaCover(t *testing.T, loc string) (string, int) {
	t.Helper()
	if !strings.HasPrefix(loc, "/books/cover?") {
		return loc, 0
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("back"), len(u.Query()["id"])
}

func zipOf(files ...upFile) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, _ := zw.Create(f.name)
		_, _ = w.Write(f.body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func countBooks(t *testing.T, h *Handler) int {
	t.Helper()
	var n int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func noTemps(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), ".hespera-dl-") {
			t.Fatalf("temp left behind: %s", p)
		}
		return nil
	})
}

// Several files in one upload are all added, and the tab says how many.
func TestSheetUploadTakesSeveralPDFs(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	rec := uploadFiles(t, h, "/books/sheet/upload", "/books/sheet?q=bach",
		upFile{"Prelude.pdf", testPDF("1")}, upFile{"Fugue.pdf", testPDF("2")}, upFile{"Gigue.pdf", testPDF("3")})
	if back, n := viaCover(t, rec.Header().Get("Location")); rec.Code != http.StatusSeeOther || back != "/books/sheet?q=bach&added=3" || n != 3 {
		t.Fatalf("upload = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	sheet := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Sheet Music")
	for _, n := range []string{"Prelude.pdf", "Fugue.pdf", "Gigue.pdf"} {
		if _, err := os.Stat(filepath.Join(sheet, n)); err != nil {
			t.Fatal(err)
		}
	}
	if n := countBooks(t, h); n != 3 {
		t.Fatalf("%d books in the library, want 3", n)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("sheet music landed in the user's own Books library: %v", entries)
	}
	noTemps(t, sheet)
}

// A zip of PDFs is unpacked flat; what isn't a PDF is skipped by name or
// refused by its bytes, and the refusal names the file.
func TestSheetUploadUnpacksAZipOfPDFs(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	z := zipOf(
		upFile{"scores/Bach/Prelude.pdf", testPDF("1")},
		upFile{"../../escape.pdf", testPDF("2")},
		upFile{"readme.txt", []byte("hello")},
		upFile{"__MACOSX/scores/._Prelude.pdf", []byte("apple")},
		upFile{"fake.pdf", []byte("<script>")},
	)
	rec := uploadFiles(t, h, "/books/sheet/upload", "/books/sheet", upFile{"scores.zip", z})
	loc, _ := viaCover(t, rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/books/sheet?error=") || !strings.HasSuffix(loc, "&added=2") {
		t.Fatalf("upload = %d %s", rec.Code, loc)
	}
	u, _ := url.Parse(loc)
	msg := u.Query().Get("error")
	if msg != "Not added: fake.pdf: that file isn't a PDF." {
		t.Fatalf("error = %q", msg)
	}
	sheet := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Sheet Music")
	for _, n := range []string{"Prelude.pdf", "escape.pdf"} {
		if _, err := os.Stat(filepath.Join(sheet, n)); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(sheet)
	if len(entries) != 2 {
		t.Fatalf("Sheet Music holds %d entries, want the 2 PDFs", len(entries))
	}
	if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, "escape.pdf")); err == nil {
		t.Fatal("a zip entry escaped the folder")
	}
	if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, openMediaDir, "escape.pdf")); err == nil {
		t.Fatal("a zip entry escaped the folder")
	}
	noTemps(t, sheet)
	noTemps(t, root)
}

// A zip with nothing the tab takes is refused as a file, not as an empty
// success; a zip holding exactly one book opens it like a single upload.
func TestUploadZipEdges(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	rec := uploadFiles(t, h, "/books/sheet/upload", "/books/sheet", upFile{"notes.zip", zipOf(upFile{"a.txt", []byte("x")})})
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/books/sheet?error=") || strings.Contains(loc, "added=") ||
		!strings.Contains(loc, "Not+added%3A+notes.zip%3A+that+file+isn%27t+a+PDF%2C+and+holds+no+PDFs") {
		t.Fatalf("empty zip: %s", loc)
	}
	rec = uploadFiles(t, h, "/books/sheet/upload", "/books/sheet", upFile{"one.zip", zipOf(upFile{"Only.pdf", testPDF("x")})})
	if back, n := viaCover(t, rec.Header().Get("Location")); back != "/books/sheet?added=1" || n != 1 {
		t.Fatalf("one-book zip: %s", rec.Header().Get("Location"))
	}
	// Comics: a zip of comics is unpacked, but a zip of pages is one comic.
	rec = uploadFiles(t, h, "/books/comics/upload", "/books/comics",
		upFile{"issues.zip", zipOf(upFile{"Issue 1.cbz", testCBZ("p1.jpg")}, upFile{"Issue 2.cbz", testCBZ("p1.jpg")})})
	if loc := rec.Header().Get("Location"); loc != "/books/comics?added=2" {
		t.Fatalf("zip of comics: %s", loc)
	}
	rec = uploadFiles(t, h, "/books/comics/upload", "/books/comics", upFile{"Issue 3.zip", testCBZ("p1.jpg", "p2.jpg")})
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/book/reader?id=") {
		t.Fatalf("a CBZ named .zip: %s", loc)
	}
	for _, n := range []string{"Issue 1.cbz", "Issue 2.cbz", "Issue 3.cbz"} {
		if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, openMediaDir, "Comics", n)); err != nil {
			t.Fatal(err)
		}
	}
	// Textbooks: an EPUB stays one book; a zip of an EPUB and a PDF is two.
	rec = uploadFiles(t, h, "/books/textbooks/upload", "/books/textbooks",
		upFile{"both.zip", zipOf(upFile{"Algebra.epub", testEPUB()}, upFile{"Calculus.pdf", testPDF("c")})})
	if back, n := viaCover(t, rec.Header().Get("Location")); back != "/books/textbooks?added=2" || n != 1 {
		t.Fatalf("zip of textbooks (one PDF to cover): %s", rec.Header().Get("Location"))
	}
	for _, n := range []string{"Algebra.epub", "Calculus.pdf"} {
		if _, err := os.Stat(filepath.Join(h.cfg.MediaRoot, openMediaDir, "Textbooks", n)); err != nil {
			t.Fatal(err)
		}
	}
	noTemps(t, filepath.Join(h.cfg.MediaRoot, openMediaDir))
	noTemps(t, root)
}

// My books and Free books take the user's own PDFs and EPUBs, filed at the
// top of the library.
func TestMyBooksUpload(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	rec := uploadFiles(t, h, "/books/upload", "/books",
		upFile{"My Notes.pdf", testPDF("n")}, upFile{"A Novel.zip", testEPUB()}, upFile{"photo.jpg", []byte("\xff\xd8\xff")})
	loc, _ := viaCover(t, rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/books?error=") || !strings.HasSuffix(loc, "&added=2") {
		t.Fatalf("upload = %d %s", rec.Code, loc)
	}
	for _, n := range []string{"My Notes.pdf", "A Novel.epub"} {
		if _, err := os.Stat(filepath.Join(root, n)); err != nil {
			t.Fatal(err)
		}
	}
	// One EPUB opens it; a PDF goes to its cover first; Free books returns to
	// Free books; an off-site back falls to My books.
	rec = uploadFiles(t, h, "/books/upload", "/books/free?q=x", upFile{"Solo.epub", testEPUB()})
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/book/reader?id=") {
		t.Fatalf("one EPUB: %s", loc)
	}
	rec = uploadFiles(t, h, "/books/upload", "/books/free?q=x", upFile{"a.pdf", testPDF("a")}, upFile{"b.pdf", testPDF("b")})
	if back, n := viaCover(t, rec.Header().Get("Location")); back != "/books/free?q=x&added=2" || n != 2 {
		t.Fatalf("free books back: %s", rec.Header().Get("Location"))
	}
	rec = uploadFiles(t, h, "/books/upload", "//evil.example/books", upFile{"x.txt", []byte("x")})
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/books?error=") {
		t.Fatalf("off-site back: %s", loc)
	}
	// No file chosen.
	rec = uploadFiles(t, h, "/books/upload", "/books")
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/books?error=Choose") {
		t.Fatalf("no file: %s", loc)
	}
	noTemps(t, root)
}

// Every Books tab but Free books offers an upload that takes several files,
// and the page an upload returns to says what it added. Free books has no
// upload of its own: the user's own books are added on My books.
func TestEveryBooksTabOffersAMultiFileUpload(t *testing.T) {
	h, _, _ := readyTextbooksHandler(t)
	if _, _, err := h.sheetCatalog.Replace(testMutopiaCatalog()); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = (&fakeGutenberg{}).Catalog(context.Background(), &buf)
	if _, _, err := h.catalog.Replace(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := h.episodes.Replace(testEpisodeList()); err != nil {
		t.Fatal(err)
	}
	for page, action := range map[string]string{
		"/books":           "/books/upload",
		"/books/sheet":     "/books/sheet/upload",
		"/books/comics":    "/books/comics/upload",
		"/books/textbooks": "/books/textbooks/upload",
	} {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, page+"?added=4", nil))
		body := rec.Body.String()
		if rec.Code != 200 {
			t.Fatalf("%s = %d", page, rec.Code)
		}
		form := fmt.Sprintf(`action="%s"`, action)
		i := strings.Index(body, form)
		if i < 0 {
			t.Fatalf("%s has no upload posting to %s", page, action)
		}
		if end := strings.Index(body[i:], "</form>"); end < 0 || !strings.Contains(body[i:i+end], " multiple") {
			t.Fatalf("%s: the upload takes one file only", page)
		}
		if !strings.Contains(body, "Added 4 books.") {
			t.Fatalf("%s doesn't say what the upload added", page)
		}
	}
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/free?added=4", nil))
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, `action="/books/upload"`) {
		t.Fatalf("/books/free = %d, and offers My books' upload", rec.Code)
	} else if !strings.Contains(body, "Added 4 books.") {
		t.Fatal("/books/free doesn't say what an upload returning to it added")
	}
}

// The caps hold however the bytes arrive: one file past the tab's cap is
// refused and the rest go on; a whole upload past its budget stops.
func TestReceiveUploadCaps(t *testing.T) {
	dir := t.TempDir()
	k := intakeSheet
	k.MaxBytes = 64
	big := append(testPDF("big"), bytes.Repeat([]byte("x"), 100)...)

	budget := int64(1 << 20)
	placed, failed, err := k.receiveUpload(bytes.NewReader(zipOf(upFile{"big.pdf", big}, upFile{"ok.pdf", testPDF("ok")})), dir, "z.zip", &budget)
	if err != nil || len(placed) != 1 || len(failed) != 1 || !strings.Contains(failed[0], "big.pdf: that file is larger than") {
		t.Fatalf("placed=%v failed=%v err=%v", placed, failed, err)
	}
	budget = 1 << 20
	_, failed, err = k.receiveUpload(bytes.NewReader(big), dir, "big.pdf", &budget)
	if err != nil || len(failed) != 1 {
		t.Fatalf("a big PDF: failed=%v err=%v", failed, err)
	}

	budget = 10
	if _, _, err := k.receiveUpload(bytes.NewReader(testPDF("over")), dir, "over.pdf", &budget); !errors.Is(err, errUploadTooBig) {
		t.Fatalf("over the budget: %v", err)
	}
	// The budget counts what a zip unpacks to, not what it weighs.
	k.MaxBytes = 1 << 20
	bomb := zipOf(upFile{"a.pdf", append(testPDF("a"), make([]byte, 4000)...)}, upFile{"b.pdf", append(testPDF("b"), make([]byte, 4000)...)})
	budget = int64(len(bomb)) + 4100
	if _, _, err := k.receiveUpload(bytes.NewReader(bomb), dir, "bomb.zip", &budget); !errors.Is(err, errUploadTooBig) {
		t.Fatalf("unpacking past the budget: %v", err)
	}

	// At most maxZipParts files come out of one zip.
	var many []upFile
	for i := 0; i <= maxZipParts; i++ {
		many = append(many, upFile{fmt.Sprintf("p%03d.pdf", i), testPDF("p")})
	}
	budget = 1 << 30
	placed, failed, err = k.receiveUpload(bytes.NewReader(zipOf(many...)), dir, "many.zip", &budget)
	if err != nil || len(placed) != maxZipParts || len(failed) != 1 || !strings.Contains(failed[0], "only the first") {
		t.Fatalf("many: placed=%d failed=%v err=%v", len(placed), failed, err)
	}
	noTemps(t, dir)
}
