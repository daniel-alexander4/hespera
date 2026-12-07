package web

import (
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

// The cover page lists the PDFs it was given, with their first pages left to
// the script, and nothing else.
func TestCoverPageListsOnlyPDFs(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	pdf := addBook(t, h, root, "Field Notes.pdf", testPDF("x"))
	epub := addBook(t, h, root, "Novel.epub", testEPUB())
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/cover?"+q, nil))
		return rec
	}
	back := url.QueryEscape("/books/sheet?error=" + url.QueryEscape("Not added: a.txt: no.") + "&added=3")
	rec := get(fmt.Sprintf("id=%d&id=%d&id=999&back=%s", pdf, epub, back))
	body := rec.Body.String()
	if rec.Code != 200 || strings.Count(body, "data-cover-book=") != 1 || !strings.Contains(body, fmt.Sprintf(`data-cover-book="%d"`, pdf)) {
		t.Fatalf("cover page = %d: %s", rec.Code, body)
	}
	for _, want := range []string{`data-pages="5"`, "/static/vendor/pdfjs/pdf.min.mjs", "Field Notes", "Added 3 books.", "Not added: a.txt: no.", `href="/books/sheet?error=`} {
		if !strings.Contains(body, want) {
			t.Fatalf("cover page lacks %q", want)
		}
	}
	if rec := get(fmt.Sprintf("id=%d", epub)); rec.Code != http.StatusNotFound {
		t.Fatalf("no PDF = %d", rec.Code)
	}
	// Done never leaves the site.
	for _, b := range []string{"https://evil.example/", "//evil.example/books", "/settings"} {
		if body := get(fmt.Sprintf("id=%d&back=%s", pdf, url.QueryEscape(b))).Body.String(); !strings.Contains(body, `class="btn btn-primary" href="/books">Done`) {
			t.Fatalf("back %q was kept", b)
		}
	}
	// The book page offers it for a PDF only.
	view := func(id int64) string {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/books/view?id=%d", id), nil))
		return rec.Body.String()
	}
	if !strings.Contains(view(pdf), "Choose cover") || strings.Contains(view(epub), "Choose cover") {
		t.Fatal("Choose cover should show for a PDF and only a PDF")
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
	epub := addBook(t, h, root, "Novel.epub", testEPUB())

	if rec, body := postCover(t, h, epub, pagePNG(t)); rec.Code != http.StatusBadRequest || body["ok"] != false {
		t.Fatalf("an EPUB's cover = %d %v", rec.Code, body)
	}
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
