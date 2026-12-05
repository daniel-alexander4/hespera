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

// Fit to screen is offered where a page can overflow the window — comics and
// PDF — and starts on; an EPUB is already laid out as pages and gets none.
func TestBookReaderOffersFitToScreen(t *testing.T) {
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
		if !strings.Contains(body, `id="bookFitBtn"`) || !strings.Contains(body, `aria-pressed="true"`) || !strings.Contains(body, `data-fit="page"`) {
			t.Fatalf("%s: Fit to screen must be offered and start on", name)
		}
	}
	if body := read(pdfID); !strings.Contains(body, `src="/book/file/`) || !strings.Contains(body, `#view=Fit"`) {
		t.Fatal("the PDF viewer opens fitted to the page")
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
	if strings.Contains(rr.Body.String(), "bookFitBtn") {
		t.Fatal("an EPUB (already paged) gets no Fit to screen")
	}
}
