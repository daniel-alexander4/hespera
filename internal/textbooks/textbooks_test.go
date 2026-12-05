package textbooks

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testClient points the package at srv for the test's length.
func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	oldO, oldT, oldA := openStaxBase, otlBase, assetsBase
	openStaxBase, otlBase, assetsBase = srv.URL, srv.URL, srv.URL+"/assets/"
	t.Cleanup(func() { openStaxBase, otlBase, assetsBase = oldO, oldT, oldA })
	c := NewClient("Hespera/test")
	c.hc.Transport = srv.Client().Transport
	return c
}

const pdfA = "https://assets.openstax.org/media/documents/a.pdf"

func catalogJSON(items ...string) []byte {
	return []byte(`{"meta":{"total_count":9},"items":[` + strings.Join(items, ",") + `]}`)
}

func item(slug, title, state, pdf string) string {
	return `{"meta":{"slug":"` + slug + `"},"title":"` + title + `","book_state":"` + state + `",` +
		`"cover_url":"https://assets.openstax.org/media/documents/` + slug + `.svg",` +
		`"high_resolution_pdf_url":"` + pdf + `","license_name":"Creative Commons Attribution License",` +
		`"authors":[{"type":"author","value":{"name":"Ann One"}},{"type":"author","value":{"name":"Bo Two"}},{"type":"author","value":{"name":"Cy Three"}}],` +
		`"book_subjects":[{"subject_name":"Math"},{"subject_name":"Math"},{"subject_name":"Science"}]}`
}

func TestParseCatalogKeepsLiveBooksWithAPDFOnOpenStax(t *testing.T) {
	books, err := ParseCatalog(catalogJSON(
		item("calculus-volume-1", "Calculus  Volume 1", "live", pdfA),
		item("algebra-1", "Algebra 1", "live", pdfA),
		item("retired-book", "Retired", "retired", pdfA),
		item("elsewhere", "Elsewhere", "live", "https://evil.example/a.pdf"),
		item("http-pdf", "Plain HTTP", "live", "http://assets.openstax.org/a.pdf"),
		item("lookalike", "Lookalike", "live", "https://assets.openstax.org.evil.example/a.pdf"),
		item("no-pdf", "No PDF", "live", ""),
		item("../etc", "Bad slug", "live", pdfA),
		item("cálculo-volumen-1", "Cálculo volumen 1", "live", pdfA),
		item("Upper", "Upper", "live", pdfA),
		item("algebra-1", "Duplicate", "live", pdfA),
		item("untitled", "  ", "live", pdfA),
	))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range books {
		got = append(got, b.Slug+"|"+b.Title)
	}
	if strings.Join(got, ",") != "algebra-1|Algebra 1,calculus-volume-1|Calculus Volume 1,cálculo-volumen-1|Cálculo volumen 1" {
		t.Fatalf("books = %v", got)
	}
	b := books[1]
	if b.Byline() != "Ann One, Bo Two and others" || strings.Join(b.Subjects, ",") != "Math,Science" ||
		b.Cover == "" || b.License != "Creative Commons Attribution License" {
		t.Fatalf("book = %+v", b)
	}
	if _, err := ParseCatalog(catalogJSON(item("r", "R", "retired", pdfA))); err == nil {
		t.Fatal("a catalog with no offerable book must be an error")
	}
	if _, err := ParseCatalog([]byte("<html>")); err == nil {
		t.Fatal("garbage must be an error")
	}
}

func TestShortLicense(t *testing.T) {
	for in, want := range map[string]string{
		"Creative Commons Attribution License":                          "CC BY",
		"Creative Commons Attribution-NonCommercial-ShareAlike License": "CC BY-NC-SA",
		"Attribution-NonCommercial-NoDerivs":                            "CC BY-NC-ND",
		"Attribution-ShareAlike":                                        "CC BY-SA",
		"GNU Free Documentation License":                                "GNU Free Documentation License",
	} {
		if got := ShortLicense(in); got != want {
			t.Errorf("ShortLicense(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchesEveryWord(t *testing.T) {
	b := Book{Title: "University Physics Volume 1", Authors: []string{"Samuel J. Ling"}, Subjects: []string{"Science"}}
	for q, want := range map[string]bool{"physics": true, "ling physics": true, "SCIENCE": true, "physics chemistry": false, "": false} {
		if b.Matches(q) != want {
			t.Errorf("Matches(%q) = %v", q, !want)
		}
	}
}

func TestStoreReplaceKeepsTheOldCatalogOnABadDownload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openstax.json")
	s := OpenStore(path)
	if s.Ready() {
		t.Fatal("empty store reports ready")
	}
	if n, err := s.Replace(catalogJSON(item("algebra-1", "Algebra 1", "live", pdfA))); err != nil || n != 1 {
		t.Fatalf("Replace = %d, %v", n, err)
	}
	if _, err := s.Replace([]byte("not json")); err == nil {
		t.Fatal("bad catalog accepted")
	}
	if b, ok := s.Book("algebra-1"); !ok || b.Title != "Algebra 1" {
		t.Fatal("bad download replaced the catalog")
	}
	re := OpenStore(path)
	if b, ok := re.Book("algebra-1"); !ok || b.PDF != pdfA || re.RefreshedAt().IsZero() {
		t.Fatalf("reopened store = %+v %v", b, ok)
	}
	if _, err := os.Stat(path + ".building"); !os.IsNotExist(err) {
		t.Fatal("temp left behind")
	}
}

func TestClientFetchesOnlyFromOpenStaxAndCapsThePDF(t *testing.T) {
	var paths []string
	big := bytes.Repeat([]byte("x"), 64)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch {
		case r.URL.Path == "/apps/cms/api/v2/pages/":
			if r.URL.Query().Get("type") != "books.Book" || !strings.Contains(r.URL.Query().Get("fields"), "high_resolution_pdf_url") {
				t.Errorf("catalog query = %s", r.URL.RawQuery)
			}
			w.Write(catalogJSON(item("algebra-1", "Algebra 1", "live", pdfA)))
		case r.URL.Path == "/assets/a.pdf":
			w.Write([]byte("%PDF-1.7 ..."))
		case r.URL.Path == "/assets/big.pdf":
			w.Write(big)
		case r.URL.Path == "/assets/away.pdf":
			http.Redirect(w, r, "https://example.com/a.pdf", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := testClient(t, srv)
	ctx := context.Background()

	var buf bytes.Buffer
	if err := c.Catalog(ctx, &buf); err != nil || !bytes.Contains(buf.Bytes(), []byte("algebra-1")) {
		t.Fatalf("Catalog = %v", err)
	}
	buf.Reset()
	if err := c.PDF(ctx, Book{PDF: srv.URL + "/assets/a.pdf"}, &buf); err != nil || !bytes.HasPrefix(buf.Bytes(), []byte("%PDF-")) {
		t.Fatalf("PDF = %v", err)
	}
	n := len(paths)
	if err := c.PDF(ctx, Book{PDF: srv.URL + "/elsewhere/a.pdf"}, &buf); err == nil || len(paths) != n {
		t.Fatalf("a PDF off the asset host was fetched: %v", err)
	}
	if err := c.PDF(ctx, Book{PDF: srv.URL + "/assets/away.pdf"}, &buf); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("redirect off the host was followed: %v", err)
	}
	if err := c.PDF(ctx, Book{PDF: srv.URL + "/assets/missing.pdf"}, &buf); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("missing PDF = %v", err)
	}
	if err := copyCapped(&bytes.Buffer{}, bytes.NewReader(big), 63); err != ErrTooLarge {
		t.Fatalf("cap = %v", err)
	}
}

func TestSearchOTL(t *testing.T) {
	var gotQ string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/opentextbooks/textbooks.json" {
			http.NotFound(w, r)
			return
		}
		gotQ = r.URL.Query().Get("q")
		w.Write([]byte(`{"data":[
		 {"title":"Calculus","url":"https://open.umn.edu/opentextbooks/textbooks/calculus","license":"Attribution-NonCommercial-ShareAlike","copyright_year":2023,
		  "contributors":[{"contribution":"Editor","first_name":"Ed","last_name":"Itor"},{"contribution":"Author","first_name":"Gilbert","middle_name":null,"last_name":"Strang"}]},
		 {"title":"Off site","url":"https://evil.example/opentextbooks/textbooks/x","license":"Attribution"},
		 {"title":"Script","url":"https://open.umn.edu/opentextbooks/textbooks/x\"><script>","license":"Attribution"},
		 {"title":"No year","url":"https://open.umn.edu/opentextbooks/textbooks/no-year","license":"","copyright_year":null,"contributors":[]}
		],"links":{"total_count":99}}`))
	}))
	defer srv.Close()
	c := testClient(t, srv)
	books, total, err := c.SearchOTL(context.Background(), "  calculus \n"+strings.Repeat("x", 200))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gotQ, "calculus x") || len([]rune(gotQ)) != maxOTLQuery {
		t.Fatalf("query sent = %q", gotQ)
	}
	if total != 99 || len(books) != 2 {
		t.Fatalf("total %d, books %+v", total, books)
	}
	want := OTLBook{Title: "Calculus", Author: "Gilbert Strang", License: "CC BY-NC-SA", Year: "2023", Href: "https://open.umn.edu/opentextbooks/textbooks/calculus"}
	if books[0] != want || books[1].Year != "" || books[1].Author != "" {
		t.Fatalf("books = %+v", books)
	}
	if b, n, err := c.SearchOTL(context.Background(), "   "); b != nil || n != 0 || err != nil {
		t.Fatal("an empty query was sent")
	}
}
