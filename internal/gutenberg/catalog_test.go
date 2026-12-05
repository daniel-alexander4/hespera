package gutenberg

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gz(t *testing.T, s string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

const fixtureHeader = "Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves\n"

func TestParseCatalog(t *testing.T) {
	csv := fixtureHeader +
		`42183,Text,2013-02-27,Queen of the Black Coast,en,"Howard, Robert E. (Robert Ervin), 1906-1936","Fantasy fiction, American; Conan (Fictitious character) -- Fiction",PS,"Category: Short Stories; Category: Science-Fiction & Fantasy; Weird Tales"` + "\n" +
		`1342,Text,1998-06-01,"Pride and Prejudice",en,"Austen, Jane, 1775-1817; Brock, C. E. (Charles Edmund), 1870-1938 [Illustrator]",Courtship -- Fiction,PR,Category: Novels` + "\n" +
		`9999,Sound,2005-01-01,An Audio Book,en,"Nobody",,,` + "\n" +
		`abc,Text,2005-01-01,Bad Id,en,,,,` + "\n"
	var got []Book
	skipped, err := ParseCatalog(gz(t, csv), func(b Book) error { got = append(got, b); return nil })
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1 (the non-numeric id)", skipped)
	}
	if len(got) != 2 {
		t.Fatalf("got %d books, want 2 (Sound row skipped): %+v", len(got), got)
	}
	q := got[0]
	if q.ID != 42183 || q.Title != "Queen of the Black Coast" || q.Language != "en" {
		t.Fatalf("book 0 = %+v", q)
	}
	if len(q.Subjects) != 2 || q.Subjects[1] != "Conan (Fictitious character) -- Fiction" {
		t.Fatalf("subjects = %q", q.Subjects)
	}
	if len(q.Categories) != 2 || q.Categories[0] != "Short Stories" || q.Categories[1] != "Science-Fiction & Fantasy" {
		t.Fatalf("categories = %q (the non-Category shelf must be dropped)", q.Categories)
	}
	p := got[1]
	if len(p.Authors) != 1 || p.Authors[0] != "Austen, Jane, 1775-1817" {
		t.Fatalf("authors = %q, want the illustrator excluded", p.Authors)
	}
}

func TestParseCatalogRejectsUnexpectedHeader(t *testing.T) {
	_, err := ParseCatalog(gz(t, "Text#,Type,Title\n1,Text,X\n"), func(Book) error { return nil })
	if !errors.Is(err, ErrHeader) {
		t.Fatalf("err = %v, want ErrHeader", err)
	}
	shifted := strings.Replace(fixtureHeader, "Subjects", "Topics", 1)
	_, err = ParseCatalog(gz(t, shifted), func(Book) error { return nil })
	if !errors.Is(err, ErrHeader) {
		t.Fatalf("renamed column: err = %v, want ErrHeader", err)
	}
}

func TestDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"Howard, Robert E. (Robert Ervin), 1906-1936": "Robert E. Howard",
		"Doyle, Arthur Conan, 1859-1930":              "Arthur Conan Doyle",
		"Scott, Walter, Sir, 1771-1832":               "Walter Scott",
		"Homer, 751? BCE-651? BCE":                    "Homer",
		"Anonymous":                                   "Anonymous",
		"United States. Army":                         "United States. Army",
	} {
		if got := DisplayName(in); got != want {
			t.Errorf("DisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd":   "etc passwd",
		"..":                 "fb",
		".hidden":            "hidden",
		"What? A: Story*":    "What A Story",
		"Ends with dots...":  "Ends with dots",
		"con":                "con_",
		"tab\there\nnewline": "tab here newline",
		"":                   "fb",
	} {
		if got := SafeName(in, "fb"); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 200)
	if got := SafeName(long, "fb"); len(got) > maxNameBytes || !strings.HasPrefix(long, got) {
		t.Errorf("long name not cut on a rune boundary: %d bytes", len(got))
	}
}

func TestRelPath(t *testing.T) {
	got := RelPath(42183, "Queen of the Black Coast\nA Conan story", "Howard, Robert E. (Robert Ervin), 1906-1936")
	want := []string{"Project Gutenberg", "Robert E. Howard", "Queen of the Black Coast (pg42183).epub"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("RelPath = %q, want %q", got, want)
	}
	if got := RelPath(7, "", ""); got[1] != "Unknown author" || got[2] != "Untitled (pg7).epub" {
		t.Fatalf("fallbacks = %q", got)
	}
}

func TestHasLanguage(t *testing.T) {
	if !HasLanguage("en; fr", "fr") || HasLanguage("enm", "en") || !HasLanguage("en", "en") {
		t.Fatal("HasLanguage mismatch")
	}
}

func TestClientCatalogSendsUserAgentAndRefusesOffHostRedirect(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bounce" {
			http.Redirect(w, r, "https://evil.example/x", http.StatusFound)
			return
		}
		ua = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte("catalog-bytes"))
	}))
	defer srv.Close()
	orig := catalogURL
	defer func() { catalogURL = orig }()

	c := NewClient("Hespera/test (+https://example)")
	catalogURL = srv.URL + "/cat"
	var buf bytes.Buffer
	if err := c.Catalog(context.Background(), &buf); err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if buf.String() != "catalog-bytes" || ua != "Hespera/test (+https://example)" {
		t.Fatalf("body %q ua %q", buf.String(), ua)
	}

	catalogURL = srv.URL + "/bounce"
	if err := c.Catalog(context.Background(), io.Discard); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("off-host redirect: err = %v", err)
	}
}

func TestCopyCapped(t *testing.T) {
	if err := copyCapped(io.Discard, strings.NewReader("12345"), 5); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	if err := copyCapped(io.Discard, strings.NewReader("123456"), 5); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("past the cap: %v", err)
	}
}

func TestShortTitle(t *testing.T) {
	for in, want := range map[string]string{
		"My First Book:\nThe Experiences of Walter Besant": "My First Book",
		"Pride and Prejudice":                              "Pride and Prejudice",
		"Who Goes There?\nA novella":                       "Who Goes There?",
		"Ends with colon:":                                 "Ends with colon:",
	} {
		if got := ShortTitle(in); got != want {
			t.Errorf("ShortTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
