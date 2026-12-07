package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// Zoom (nib's group: out, level, in, Fit width, Fit page) is offered where a
// page can overflow the window — comics and PDF — with Fit page on; an EPUB is
// already laid out as pages and gets none.
func TestBookReaderOffersZoom(t *testing.T) {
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
	comic := filepath.Join(media, "c.cbz")
	writeTestCBZ(t, comic)
	pdf := filepath.Join(media, "d.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func(id int64) string {
		rr := httptest.NewRecorder()
		h.bookReader(rr, httptest.NewRequest(http.MethodGet, "/book/reader?id="+strconv.FormatInt(id, 10), nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("reader %d = %d", id, rr.Code)
		}
		return rr.Body.String()
	}

	pdfID := insertBook(t, db, pdf, "pdf", "D", "", 0)
	for name, body := range map[string]string{
		"comic": read(insertBook(t, db, comic, "cbz", "C", "", 2)),
		"pdf":   read(pdfID),
	} {
		for _, want := range []string{`id="bookZoomOut"`, `id="bookZoomPct"`, `id="bookZoomIn"`, `id="bookFitWidth" aria-pressed="false"`, `id="bookFitPage" aria-pressed="true"`, `data-fit="page"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: zoom group lacks %s", name, want)
			}
		}
	}
	if body := read(pdfID); !strings.Contains(body, `href="/books/cover?id=`+strconv.FormatInt(pdfID, 10)+`&amp;back=%2Fbook%2Freader%3Fid%3D`+strconv.FormatInt(pdfID, 10)+`"`) {
		t.Fatal("the PDF reader has no way to change the cover")
	}
	if body := read(pdfID); !strings.Contains(body, `action="/books/delete" class="book-reader-delete" data-book-delete`) || !strings.Contains(body, `name="id" value="`+strconv.FormatInt(pdfID, 10)+`"`) {
		t.Fatal("the PDF reader has no way to delete the book")
	}
	epub := filepath.Join(media, "e.epub")
	if err := os.WriteFile(epub, testEPUB(), 0o644); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	h.bookReader(rr, httptest.NewRequest(http.MethodGet, "/book/reader?id="+strconv.FormatInt(insertBook(t, db, epub, "epub", "E", "", 1), 10), nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `data-kind="epub"`) {
		t.Fatalf("the EPUB must open for this check to mean anything: %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "bookZoom") || strings.Contains(rr.Body.String(), "bookFit") {
		t.Fatal("an EPUB (already paged) gets no zoom")
	}
	if !strings.Contains(rr.Body.String(), `id="bookCoverLink"`) || !strings.Contains(rr.Body.String(), `data-book-delete`) {
		t.Fatal("the EPUB reader has no way to change the cover or delete the book")
	}
}
