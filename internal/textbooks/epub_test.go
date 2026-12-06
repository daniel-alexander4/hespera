package textbooks

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/bookscan"
)

const (
	tBook  = "8b89d172-2927-466f-8661-01abc7ccdba4"
	tVer   = "8dbc2ce"
	tPage1 = "7cfe0552-bc12-452e-9c56-418ec508a280"
	tPage2 = "d39e9c40-7f01-4254-aaa8-8da23ce7621b"
	tOther = "11111111-2222-3333-4444-555555555555" // a page of some other book
	tImg   = "1486edccb2520b21663e69a5de20371a84b2f374"
	tGone  = "2c2546282d046a88ba13631953e931a101974c21" // a figure the archive 404s
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")

func archivePage(body string) string {
	return `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:m="http://www.w3.org/1998/Math/MathML"><head><style>p{}</style><script>alert(1)</script></head><body>` + body + `</body></html>`
}

const page1Body = `<h1 data-type="document-title"><span class="os-number">1.1</span> Functions</h1>
<p>Let <span class="os-math-in-para"><math display="inline"><semantics><mrow><mi>f</mi></mrow><annotation-xml encoding="MathML-Content"><mi>f</mi></annotation-xml></semantics></math></span> be a function.</p>
<figure><img src="../resources/` + tImg + `" alt="graph" onerror="alert(1)"/><img src="../resources/` + tGone + `" alt="gone"/></figure>
<p><a href="./` + tBook + `@` + tVer + `:` + tPage2 + `.xhtml#fs-1">next</a> <a href="./` + tBook + `@` + tVer + `:` + tOther + `.xhtml">elsewhere</a>
<a href="javascript:alert(1)">bad</a> <a href="https://example.org/x?a=1&amp;b=2">web</a> <a href="#local">here</a></p>
<table><tr><td valign="top" group-by="x">1</td></tr></table>
<pre><code>&lt;img src="../resources/` + tImg + `"&gt;</code></pre>
<iframe src="https://evil.example/"><p>inside</p></iframe><span itemprop="">x</span>`

const page2Body = `<h2 id="fs-1">Limits</h2><m:math display="block"><m:mi>x</m:mi></m:math>`

func archiveServer(t *testing.T, release string, pages map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/rex/release.json", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, release) })
	const arch = "/apps/archive/20260604.144757"
	mux.HandleFunc(arch+"/contents/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, arch+"/contents/")
		if name == tBook+"@"+tVer+".json" {
			io.WriteString(w, `{"title":"Calculus Volume 1","language":"en",
			  "license":{"url":"http://creativecommons.org/licenses/by-nc-sa/4.0/","name":"Creative Commons Attribution-NonCommercial-ShareAlike License"},
			  "tree":{"id":"`+tBook+`@`+tVer+`","title":"Calculus Volume 1","contents":[
			    {"id":"ffbaf3f1-3df0-5318-9fb4-4e53f9626e61@`+tVer+`","title":"<span class=\"os-number\">Chapter 1</span> Functions &amp; Graphs","contents":[
			      {"id":"`+tPage1+`@","title":"<span class=\"os-number\">1.1</span> Review of Functions"},
			      {"id":"`+tPage2+`@","title":"1.2 Limits"}]}]}}`)
			return
		}
		for id, body := range pages {
			if name == tBook+"@"+tVer+":"+id+".xhtml" {
				io.WriteString(w, archivePage(body))
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc(arch+"/resources/"+tImg, func(w http.ResponseWriter, r *http.Request) { w.Write(pngBytes) })
	mux.HandleFunc(arch+"/resources/"+tGone, http.NotFound)
	mux.HandleFunc("/assets/cover.svg", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s", r.URL.Path)
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

const goodRelease = `{"archiveUrl":"/apps/archive/20260604.144757","books":{"` + tBook + `":{"defaultVersion":"` + tVer + `"},"9d8df601-4f12-4ac1-8224-b450bf739e5f":{"defaultVersion":"60ff1bb","retired":true}}}`

func zipEntries(t *testing.T, data []byte) (map[string]string, []*zip.File) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out, zr.File
}

func TestEPUBBuildsTheBookFromTheOnlineEdition(t *testing.T) {
	srv := archiveServer(t, goodRelease, map[string]string{tPage1: page1Body, tPage2: page2Body})
	c := testClient(t, srv)
	b := Book{Slug: "calculus-volume-1", Title: "Calculus Volume 1", UUID: tBook, Authors: []string{"Gilbert Strang", "Edwin Herman"},
		Cover: assetsBase + "cover.svg"}
	var buf bytes.Buffer
	if err := c.EPUB(context.Background(), b, &buf); err != nil {
		t.Fatal(err)
	}
	files, order := zipEntries(t, buf.Bytes())
	if order[0].Name != "mimetype" || order[0].Method != zip.Store || files["mimetype"] != "application/epub+zip" {
		t.Fatalf("first entry = %s (method %d); EPUB needs an uncompressed mimetype first", order[0].Name, order[0].Method)
	}

	p1 := files["OEBPS/"+tPage1+".xhtml"]
	for _, want := range []string{
		`<math display="inline" xmlns="http://www.w3.org/1998/Math/MathML">`, // namespace added: an EPUB is XML
		`src="images/` + tImg + `.png"`,                                      // figure fetched and pointed into the book
		`href="` + tPage2 + `.xhtml#fs-1"`,                                   // in-book link
		`href="https://example.org/x?a=1&amp;b=2"`, `href="#local"`,
		`&lt;img src="../resources/` + tImg + `"&gt;`, // text is never rewritten
		`<td>1</td>`,
	} {
		if !strings.Contains(p1, want) {
			t.Errorf("page 1 lacks %s", want)
		}
	}
	for _, gone := range []string{"<script", "<style", "<iframe", "inside", "onerror", "javascript:", "annotation-xml",
		tOther, `alt="gone" src=`, "../resources/" + tGone, "valign", "group-by", `itemprop=""`} {
		if strings.Contains(p1, gone) {
			t.Errorf("page 1 still holds %q", gone)
		}
	}
	if !strings.Contains(files["OEBPS/"+tPage2+".xhtml"], `<m:math display="block">`) {
		t.Error("a prefixed math element must pass through as it is")
	}
	if files["OEBPS/images/"+tImg+".png"] != string(pngBytes) {
		t.Error("figure missing from the book")
	}
	opf := files["OEBPS/content.opf"]
	for _, want := range []string{
		`urn:uuid:` + tBook, `<dc:creator>Gilbert Strang</dc:creator>`,
		`href="` + tPage1 + `.xhtml" media-type="application/xhtml+xml" properties="mathml"`,
		`properties="cover-image"`, `Creative Commons Attribution-NonCommercial-ShareAlike License (http://creativecommons.org/licenses/by-nc-sa/4.0/)`,
	} {
		if !strings.Contains(opf, want) {
			t.Errorf("package lacks %s", want)
		}
	}
	nav := files["OEBPS/nav.xhtml"]
	if !strings.Contains(nav, `<li><span>Chapter 1 Functions &amp; Graphs</span><ol><li><a href="`+tPage1+`.xhtml">1.1 Review of Functions</a></li>`) {
		t.Errorf("contents aren't nested the way the book is:\n%s", nav)
	}
	if tp := files["OEBPS/titlepage.xhtml"]; !strings.Contains(tp, "Access for free at") || !strings.Contains(tp, "NonCommercial-ShareAlike") {
		t.Errorf("title page lacks OpenStax's attribution and licence:\n%s", tp)
	}

	// The reader opens it the way it opens any EPUB.
	path := filepath.Join(t.TempDir(), "b.epub")
	os.WriteFile(path, buf.Bytes(), 0o644)
	m, err := bookscan.ParseEPUB(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"OEBPS/titlepage.xhtml", "OEBPS/" + tPage1 + ".xhtml", "OEBPS/" + tPage2 + ".xhtml"}
	if m.Title != "Calculus Volume 1" || m.Author != "Gilbert Strang" || strings.Join(m.Spine, ",") != strings.Join(want, ",") || m.CoverEntry == "" {
		t.Fatalf("parsed = %+v", m)
	}
}

func TestEPUBRefusals(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		release string
		pages   map[string]string
		book    Book
		want    error
		says    string
	}{
		"no archive id":       {release: goodRelease, book: Book{Title: "X"}, want: errNoOnlineBook},
		"not in the release":  {release: goodRelease, book: Book{Title: "X", UUID: tOther}, want: errNoOnlineBook},
		"retired":             {release: goodRelease, book: Book{Title: "X", UUID: "9d8df601-4f12-4ac1-8224-b450bf739e5f"}, want: errNoOnlineBook},
		"odd archive address": {release: strings.Replace(goodRelease, "/apps/archive/20260604.144757", "//evil.example/x", 1), book: Book{Title: "X", UUID: tBook}, want: errArchiveFormat},
		"odd version":         {release: strings.Replace(goodRelease, `"`+tVer+`"`, `"../../x"`, 1), book: Book{Title: "X", UUID: tBook}, want: errArchiveFormat},
		"a page missing":      {release: goodRelease, pages: map[string]string{tPage1: page1Body}, book: Book{Title: "X", UUID: tBook}, says: "has no such file"},
		"a page not XML":      {release: goodRelease, pages: map[string]string{tPage1: page1Body, tPage2: "<p>unclosed"}, book: Book{Title: "X", UUID: tBook}, says: "isn't well-formed"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := archiveServer(t, tc.release, tc.pages)
			err := testClient(t, srv).EPUB(ctx, tc.book, io.Discard)
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.says != "" && (err == nil || !strings.Contains(err.Error(), tc.says)) {
				t.Fatalf("err = %v, want it to say %q", err, tc.says)
			}
		})
	}
}

func TestParseCatalogKeepsTheArchiveID(t *testing.T) {
	books, err := ParseCatalog(catalogJSON(
		strings.Replace(item("a-book", "A Book", "live", pdfA), `"license_name"`, `"book_uuid":"8B89D172-2927-466F-8661-01ABC7CCDBA4","license_name"`, 1),
		strings.Replace(item("b-book", "B Book", "live", pdfA), `"license_name"`, `"book_uuid":"../x","license_name"`, 1),
	))
	if err != nil || len(books) != 2 {
		t.Fatalf("books = %+v, %v", books, err)
	}
	if books[0].UUID != tBook || books[1].UUID != "" {
		t.Fatalf("uuids = %q, %q; want the lowercased id and nothing for a malformed one", books[0].UUID, books[1].UUID)
	}
}
