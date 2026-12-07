package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/bookscan"
)

// pagePNG is a page-shaped image, as book_cover.js would send.
func pagePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 60; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 2), 120, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func postCover(t *testing.T, h *Handler, id int64, image []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("id", fmt.Sprint(id))
	_ = mw.WriteField("page", "2")
	if image != nil {
		fw, _ := mw.CreateFormFile("image", "page-2.jpg")
		_, _ = fw.Write(image)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/cover", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

// addBook puts a file in the library and scans it.
func addBook(t *testing.T, h *Handler, root, name string, body []byte) int64 {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	var libID int64
	if err := h.db.QueryRow("SELECT id FROM libraries WHERE type='books'").Scan(&libID); err != nil {
		t.Fatal(err)
	}
	id, err := bookscan.New(h.cfg, h.db).ScanFile(context.Background(), libID, p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// epubWithPictures is an EPUB with a declared cover, a second picture (its
// name needs escaping in a URL) and an SVG that is never offered.
func epubWithPictures() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string][]byte{
		"META-INF/container.xml": []byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`),
		"OEBPS/content.opf": []byte(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Pictured</dc:title></metadata>` +
			`<manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/><item id="m" href="img/map%20one.jpg" media-type="image/jpeg"/>` +
			`<item id="s" href="img/logo.svg" media-type="image/svg+xml"/><item id="cv" href="img/cover.jpg" media-type="image/jpeg" properties="cover-image"/></manifest>` +
			`<spine><itemref idref="c1"/></spine></package>`),
		"OEBPS/ch1.xhtml":       []byte("<html/>"),
		"OEBPS/img/cover.jpg":   testJPEG(),
		"OEBPS/img/map one.jpg": testJPEG(),
		"OEBPS/img/logo.svg":    []byte("<svg/>"),
		"OEBPS/img/stray.jpg":   testJPEG(), // in the zip, not in the manifest
	}
	for name, body := range files {
		w, _ := zw.Create(name)
		_, _ = w.Write(body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

// The cover page shows every book it was given: a PDF's pages are left to the
// script, a comic's first five pages and an EPUB's pictures (its cover first)
// are on the page, and a book with neither can still take an upload.
func TestCoverPageOffersEveryBook(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	pdf := addBook(t, h, root, "Field Notes.pdf", testPDF("x"))
	epub := addBook(t, h, root, "Pictured.epub", epubWithPictures())
	plain := addBook(t, h, root, "Novel.epub", testEPUB())
	comic := addBook(t, h, root, "Issue.cbz", testCBZ("01.jpg", "02.jpg", "03.jpg", "04.jpg", "05.jpg", "06.jpg", "07.jpg"))
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/cover?"+q, nil))
		return rec
	}
	back := url.QueryEscape("/books/sheet?error=" + url.QueryEscape("Not added: a.txt: no.") + "&added=3")
	rec := get(fmt.Sprintf("id=%d&id=%d&id=%d&id=%d&id=999&back=%s", pdf, epub, plain, comic, back))
	body := rec.Body.String()
	if rec.Code != 200 || strings.Count(body, "data-cover-book=") != 4 {
		t.Fatalf("cover page = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		fmt.Sprintf(`data-cover-book="%d" data-cover-kind="pdf"`, pdf),
		fmt.Sprintf(`data-cover-book="%d" data-cover-kind="inside"`, epub),
		fmt.Sprintf(`data-cover-book="%d" data-cover-kind="upload"`, plain),
		fmt.Sprintf(`data-cover-book="%d" data-cover-kind="inside"`, comic),
		`data-pages="5"`, "/static/vendor/pdfjs/pdf.min.mjs", "Field Notes", "Added 3 books.", "Not added: a.txt: no.", `href="/books/sheet?error=`,
		fmt.Sprintf(`data-entry="OEBPS/img/cover.jpg"><img src="/book/asset/%d/OEBPS/img/cover.jpg"`, epub),
		"<span>Its cover</span>",
		fmt.Sprintf(`src="/book/asset/%d/OEBPS/img/map%%20one.jpg"`, epub),
		`data-entry="05.jpg"`, "<span>Page 5</span>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("cover page lacks %q", want)
		}
	}
	for _, not := range []string{"logo.svg", `data-entry="06.jpg"`} {
		if strings.Contains(body, not) {
			t.Fatalf("cover page offers %q", not)
		}
	}
	if strings.Count(body, "data-cover-upload") != 4 {
		t.Fatal("every book takes an uploaded picture")
	}
	// The first picture shown loads: the asset route reads the escaped name back.
	asset := httptest.NewRecorder()
	h.Router().ServeHTTP(asset, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/book/asset/%d/OEBPS/img/map%%20one.jpg", epub), nil))
	if asset.Code != 200 || !bytes.Equal(asset.Body.Bytes(), testJPEG()) {
		t.Fatalf("picture = %d", asset.Code)
	}
	if rec := get("id=999"); rec.Code != http.StatusNotFound {
		t.Fatalf("no book = %d", rec.Code)
	}
	// Done never leaves the site.
	for _, b := range []string{"https://evil.example/", "//evil.example/books", "/settings"} {
		if body := get(fmt.Sprintf("id=%d&back=%s", pdf, url.QueryEscape(b))).Body.String(); !strings.Contains(body, `class="btn btn-primary" href="/books">Done`) {
			t.Fatalf("back %q was kept", b)
		}
	}
	// Every book's page offers it.
	for _, id := range []int64{pdf, epub, plain, comic} {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/books/view?id=%d", id), nil))
		if !strings.Contains(rec.Body.String(), "Change cover") {
			t.Fatalf("book %d has no Change cover", id)
		}
	}
}

// postCoverForm sends one cover save with the given fields (and an image
// part when image is non-nil).
func postCoverForm(t *testing.T, h *Handler, fields map[string]string, image []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if image != nil {
		fw, _ := mw.CreateFormFile("image", "mine.png")
		_, _ = fw.Write(image)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/cover", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

func coverRow(t *testing.T, h *Handler, id int64) (string, int) {
	t.Helper()
	var thumb string
	var manual int
	if err := h.db.QueryRow("SELECT thumb_path, cover_manual FROM books WHERE id=?", id).Scan(&thumb, &manual); err != nil {
		t.Fatal(err)
	}
	return thumb, manual
}

// A comic's page or an EPUB's picture is taken from the book by name — only
// a name the book holds — and any book takes an upload; Remove hands the
// cover back to the cover job, which makes the book's own again.
func TestCoverFromInsideTheBookUploadAndReset(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	h, _, root := readyTextbooksHandler(t)
	epub := addBook(t, h, root, "Pictured.epub", epubWithPictures())
	plain := addBook(t, h, root, "Novel.epub", testEPUB())
	comic := addBook(t, h, root, "Issue.cbz", testCBZ("01.jpg", "02.jpg"))
	field := func(id int64, k, v string) map[string]string { return map[string]string{"id": fmt.Sprint(id), k: v} }

	for _, bad := range []string{"OEBPS/img/stray.jpg", "OEBPS/img/logo.svg", "OEBPS/ch1.xhtml", "../../etc/passwd", "OEBPS/content.opf"} {
		if rec, body := postCoverForm(t, h, field(epub, "entry", bad), nil); rec.Code != http.StatusBadRequest || body["ok"] != false {
			t.Fatalf("entry %q = %d %v", bad, rec.Code, body)
		}
	}
	if _, manual := coverRow(t, h, epub); manual != 0 {
		t.Fatal("a refused pick changed the row")
	}
	rec, body := postCoverForm(t, h, field(epub, "entry", "OEBPS/img/map one.jpg"), nil)
	if rec.Code != 200 || body["ok"] != true {
		t.Fatalf("epub picture = %d %v", rec.Code, body)
	}
	if thumb, manual := coverRow(t, h, epub); manual != 1 || filepath.Base(thumb) != fmt.Sprintf("book_%d.webp", epub) {
		t.Fatalf("epub row: %q %d", thumb, manual)
	}
	if rec, body := postCoverForm(t, h, field(comic, "entry", "02.jpg"), nil); rec.Code != 200 || body["ok"] != true {
		t.Fatalf("comic page = %d %v", rec.Code, body)
	}
	// An EPUB with no pictures takes an upload.
	if rec, body := postCoverForm(t, h, map[string]string{"id": fmt.Sprint(plain)}, pagePNG(t)); rec.Code != 200 || body["ok"] != true {
		t.Fatalf("upload = %d %v", rec.Code, body)
	}

	// Reset: the row goes back to the cover job, which writes the EPUB's own.
	thumb, _ := coverRow(t, h, epub)
	if rec, body := postCoverForm(t, h, field(epub, "reset", "1"), nil); rec.Code != 200 || body["ok"] != true || body["cover"] != "" {
		t.Fatalf("reset = %d %v", rec.Code, body)
	}
	if _, err := os.Stat(thumb); !os.IsNotExist(err) {
		t.Fatal("the chosen cover's file is still there")
	}
	waitJobsDrained(t, h)
	if after, manual := coverRow(t, h, epub); manual != 0 || after == "" || after == "unavailable" {
		t.Fatalf("after reset: %q %d", after, manual)
	}
}

// A page sent back becomes the cover, survives a rescan of changed bytes,
// and the cover job leaves it alone.
func TestCoverSaveKeepsThePickedPage(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	h, _, root := readyTextbooksHandler(t)
	pdf := addBook(t, h, root, "Field Notes.pdf", testPDF("x"))

	if rec, _ := postCover(t, h, 999, pagePNG(t)); rec.Code != http.StatusNotFound {
		t.Fatalf("no such book = %d", rec.Code)
	}
	if rec, _ := postCover(t, h, pdf, []byte("<svg onload=alert(1)>")); rec.Code != http.StatusBadRequest {
		t.Fatalf("not an image = %d", rec.Code)
	}
	if rec, _ := postCover(t, h, pdf, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("no image = %d", rec.Code)
	}

	rec, body := postCover(t, h, pdf, pagePNG(t))
	if rec.Code != 200 || body["ok"] != true || body["cover"] != fmt.Sprintf("/art/book/%d", pdf) {
		t.Fatalf("save = %d %v", rec.Code, body)
	}
	var thumb string
	var manual int
	_ = h.db.QueryRow("SELECT thumb_path, cover_manual FROM books WHERE id=?", pdf).Scan(&thumb, &manual)
	if manual != 1 || filepath.Base(thumb) != fmt.Sprintf("book_%d.webp", pdf) {
		t.Fatalf("row: thumb=%q manual=%d", thumb, manual)
	}
	art := httptest.NewRecorder()
	h.Router().ServeHTTP(art, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/art/book/%d", pdf), nil))
	if art.Code != 200 || !bytes.HasPrefix(art.Body.Bytes(), []byte("RIFF")) || art.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("art = %d %q cache=%q", art.Code, art.Body.Bytes()[:min(8, art.Body.Len())], art.Header().Get("Cache-Control"))
	}
	entries, _ := os.ReadDir(filepath.Dir(thumb))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temp left behind: %s", e.Name())
		}
	}

	// Changed bytes: a rescan keeps the picked cover, and the cover job
	// (which would mark a PDF unavailable) does not touch it.
	if err := os.WriteFile(filepath.Join(root, "Field Notes.pdf"), testPDF("edited, longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	addBook(t, h, root, "Field Notes.pdf", testPDF("edited, longer"))
	var libID int64
	_ = h.db.QueryRow("SELECT library_id FROM books WHERE id=?", pdf).Scan(&libID)
	if err := bookscan.New(h.cfg, h.db).GenerateThumbsMissing(context.Background(), 0, libID); err != nil {
		t.Fatal(err)
	}
	var after string
	_ = h.db.QueryRow("SELECT thumb_path FROM books WHERE id=?", pdf).Scan(&after)
	if after != thumb {
		t.Fatalf("after a rescan the cover is %q, want %q", after, thumb)
	}
}
