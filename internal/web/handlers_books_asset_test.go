package web

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestBookAssetSandboxesActiveContent: an EPUB's XHTML/HTML/SVG is served from
// Hespera's origin, and a direct navigation to /book/asset/... has no reader
// iframe around it. The response itself must keep script off (sandbox without
// allow-scripts, script-src 'none') while keeping the same origin the reader
// needs to reach into the frame's document and paginate it.
func TestBookAssetSandboxesActiveContent(t *testing.T) {
	h, db := newTestHandler(t)
	root := h.cfg.MediaRoot
	res, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", root)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ := res.LastInsertId()
	file := filepath.Join(root, "evil.epub")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{
		"OEBPS/ch1.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml"><body><script>fetch('/poweroff',{method:'POST'})</script></body></html>`,
		"OEBPS/ch2.html":  `<html><body><script>alert(1)</script></body></html>`,
		"OEBPS/pic.svg":   `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	res, err = db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?,'epub','Evil')", libID, file)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()

	for _, entry := range []string{"OEBPS/ch1.xhtml", "OEBPS/ch2.html", "OEBPS/pic.svg"} {
		rr := httptest.NewRecorder()
		h.bookAsset(rr, httptest.NewRequest(http.MethodGet, "/book/asset/"+strconv.FormatInt(id, 10)+"/"+entry, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status %d", entry, rr.Code)
		}
		if got := rr.Header().Get("Content-Security-Policy"); got != "sandbox allow-same-origin; script-src 'none'; object-src 'none'" {
			t.Errorf("%s: CSP %q", entry, got)
		}
		if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: nosniff missing", entry)
		}
	}
}
