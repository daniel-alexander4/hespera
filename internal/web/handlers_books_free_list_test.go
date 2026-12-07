package web

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/config"
)

// freeListCSV: odd author forms in Novels, and 120 books in Bulk (more than a
// list page) whose Issued order runs opposite to nothing the title order
// gives — Book 119 is the newest and the last by title; Book 000 has no date.
func freeListCSV() string {
	var b strings.Builder
	b.WriteString("Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves\n")
	b.WriteString(`1342,Text,1998-06-01,Pride and Prejudice,en,"Austen, Jane, 1775-1817",Courtship -- Fiction; Sisters -- Fiction,PR,Category: Novels` + "\n")
	b.WriteString(`1497,Text,1998-10-01,The Republic,en,"Plato, 428? BCE-348? BCE",Utopias,PR,Category: Novels` + "\n")
	b.WriteString(`70,Text,2004-01-01,Old Tales,en; fr,"Doe, John, ?-1850",,PR,Category: Novels` + "\n")
	b.WriteString(`71,Text,,Two Hands,en,"Smith, Ann, 1800?-1870; Jones, Bob, 1810-1880",Poetry,PR,Category: Novels` + "\n")
	b.WriteString(`72,Text,2011-02-02,Nobody's Book,en,Anonymous,Folklore,PR,Category: Novels` + "\n")
	for i := 0; i < 120; i++ {
		issued := ""
		if i > 0 {
			issued = fmt.Sprintf("%04d-01-01", 1900+i)
		}
		fmt.Fprintf(&b, "%d,Text,%s,Book %03d,en,\"Writer, A., 1850-1900\",Bulk,PR,Category: Bulk\n", 10000+i, issued, i)
	}
	return b.String()
}

// realFreeListHandler is Free books on the embedded templates with a Books
// library; buildCatalog builds the fixture catalog directly.
func realFreeListHandler(t *testing.T, dataDir string, buildCatalog bool) (*Handler, *fakeGutenberg) {
	t.Helper()
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dataDir, MediaRoot: media}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	fake := &fakeGutenberg{csv: freeListCSV()}
	h.gutenberg = fake
	root := filepath.Join(media, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	if buildCatalog {
		var buf bytes.Buffer
		_ = fake.Catalog(context.Background(), &buf)
		if _, _, err := h.catalog.Replace(context.Background(), &buf); err != nil {
			t.Fatal(err)
		}
	}
	return h, fake
}

func renderFree(t *testing.T, h *Handler, rawQuery string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.booksFree(rec, httptest.NewRequest(http.MethodGet, "/books/free?"+rawQuery, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET ?%s = %d: %s", rawQuery, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

var (
	rowRe  = regexp.MustCompile(`(?s)<tr data-free-card="(\d+)">(.*?)</tr>`)
	cellRe = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)
	tagRe  = regexp.MustCompile(`<[^>]*>`)
)

// listRows is the page's list rows in order: ebook id → its cells' text.
func listRows(body string) (ids []string, cells map[string][]string) {
	cells = map[string][]string{}
	for _, m := range rowRe.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
		for _, c := range cellRe.FindAllStringSubmatch(m[2], -1) {
			text := html.UnescapeString(strings.Join(strings.Fields(tagRe.ReplaceAllString(c[1], " ")), " "))
			cells[m[1]] = append(cells[m[1]], text)
		}
	}
	return ids, cells
}

func TestFreeBooksListViewShowsTheColumns(t *testing.T) {
	h, _ := realFreeListHandler(t, t.TempDir(), true)

	body := renderFree(t, h, "view=list&category=Novels")
	if !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid book-grid") {
		t.Fatal("?view=list did not render the table in place of the grid")
	}
	thead := body[strings.Index(body, "<thead>"):strings.Index(body, "</thead>")]
	var heads []string
	for _, m := range regexp.MustCompile(`(?s)<th[^>]*>(.*?)</th>`).FindAllStringSubmatch(thead, -1) {
		heads = append(heads, strings.Join(strings.Fields(tagRe.ReplaceAllString(m[1], " ")), " "))
	}
	if strings.Join(heads, "|") != "Title ▲|Author|Lived|Language|Subject|Released|Action" {
		t.Fatalf("headings = %q (a category list is by title, so Title is marked)", heads)
	}
	for _, sortable := range []string{"sort=title", "sort=author", "sort=lived", "sort=released"} {
		if !strings.Contains(thead, sortable) {
			t.Errorf("no %s heading link", sortable)
		}
	}
	if strings.Contains(thead, "sort=language") || strings.Contains(thead, "sort=subject") {
		t.Error("Language or Subject sorts")
	}

	_, cells := listRows(body)
	for id, want := range map[string]string{
		"1342": "Pride and Prejudice|Jane Austen|1775–1817|English|Courtship -- Fiction|1998|Add",
		"1497": "The Republic|Plato|428?–348? BCE|English|Utopias|1998|Add",
		"70":   "Old Tales|John Doe|?–1850|English, French|—|2004|Add",
		"71":   "Two Hands|Ann Smith|1800?–1870|English|Poetry|—|Add",
		"72":   "Nobody's Book|Anonymous|—|English|Folklore|2011|Add",
	} {
		if got := strings.Join(cells[id], "|"); got != want {
			t.Errorf("row %s = %q, want %q", id, got, want)
		}
	}
	if !strings.Contains(body, `<span class="dim">—</span>`) {
		t.Error("an empty field is not a dim dash")
	}

	// A search's own order is none of the columns: nothing marked.
	if body := renderFree(t, h, "view=list&q=book"); !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "aria-sort") {
		t.Fatal("search list: no table, or a column marked as the search's order")
	}
	// The cards view is as it was.
	if body := renderFree(t, h, "view=cards&category=Novels"); strings.Contains(body, "<table") || !strings.Contains(body, "band-albums-grid book-grid") {
		t.Fatal("?view=cards did not render the grid")
	}
	// The landing view's category tiles have no switch and no table.
	if body := renderFree(t, h, "view=list"); strings.Contains(body, "<table") || !strings.Contains(body, "free-category") {
		t.Fatal("the category tiles changed in list view")
	}
}

func TestFreeBooksListSortsTheWholeResult(t *testing.T) {
	h, _ := realFreeListHandler(t, t.TempDir(), true)

	body := renderFree(t, h, "view=list&category=Bulk&sort=released&dir=desc")
	ids, _ := listRows(body)
	if len(ids) != freeListRows || ids[0] != "10119" || ids[1] != "10118" {
		t.Fatalf("released desc page 1 = %d rows starting %v; want %d starting with Book 119, the last by title", len(ids), ids[:2], freeListRows)
	}
	if !strings.Contains(body, "Page 1 of 2") {
		t.Fatal("list pager is not freeListRows to a page")
	}
	next := regexp.MustCompile(`href="([^"]*)" rel="next"`).FindStringSubmatch(body)
	if next == nil || !strings.Contains(next[1], "sort=released") || !strings.Contains(next[1], "dir=desc") {
		t.Fatalf("next link %v does not carry the order", next)
	}
	ids, cells := listRows(renderFree(t, h, "view=list&category=Bulk&sort=released&dir=desc&page=2"))
	if len(ids) != 20 || ids[len(ids)-1] != "10000" || cells["10000"][5] != "—" {
		t.Fatalf("released desc page 2 = %v; want 20 rows ending with the undated Book 000", ids)
	}
	ids, _ = listRows(renderFree(t, h, "view=list&category=Bulk&sort=released&dir=asc"))
	if ids[0] != "10001" {
		t.Fatalf("released asc starts %s, want Book 001 (the undated one goes last)", ids[0])
	}
	ids, _ = listRows(renderFree(t, h, "view=list&category=Novels&sort=lived"))
	if strings.Join(ids, ",") != "1497,1342,71,72,70" {
		t.Fatalf("lived asc = %v (BCE first, unknown births last)", ids)
	}
	ids, _ = listRows(renderFree(t, h, "view=list&category=Novels&sort=author&dir=desc"))
	if strings.Join(ids, ",") != "71,1497,70,1342,72" {
		t.Fatalf("author desc = %v (surname order)", ids)
	}
	// The cards view keeps its own page length and grid pager.
	if body := renderFree(t, h, "view=cards&category=Bulk"); !strings.Contains(body, `data-total-pages="2"`) || strings.Count(body, `class="band-album-card`) != listPageSize {
		t.Fatal("cards view page changed")
	}
}

// TestFreeBooksRefillsAnOldCatalog: a catalog built before Issued was kept is
// rebuilt on the next visit, and its list then shows Released.
func TestFreeBooksRefillsAnOldCatalog(t *testing.T) {
	dataDir := t.TempDir()
	old, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "gutenberg-catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE books (id INTEGER PRIMARY KEY, title TEXT NOT NULL, author TEXT NOT NULL, language TEXT NOT NULL)`,
		`CREATE TABLE facets (kind TEXT NOT NULL, value TEXT NOT NULL, book_id INTEGER NOT NULL)`,
		`INSERT INTO books VALUES (1342, 'Pride and Prejudice', 'Austen, Jane, 1775-1817', 'en')`,
		`INSERT INTO facets VALUES ('category', 'Novels', 1342)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()

	h, fake := realFreeListHandler(t, dataDir, false)
	_, cells := listRows(renderFree(t, h, "view=list&category=Novels"))
	if got := strings.Join(cells["1342"], "|"); got != "Pride and Prejudice|Jane Austen|1775–1817|English|—|—|Add" {
		t.Fatalf("old catalog row = %q (Released and Subject unknown until the refill)", got)
	}
	waitForJobTerminal(t, h.db, gutenbergCatalogJob)
	if c, _ := fake.calls(); c != 1 {
		t.Fatalf("catalog downloads = %d, want the one refill", c)
	}
	_, cells = listRows(renderFree(t, h, "view=list&category=Novels"))
	if got := cells["1342"]; len(got) < 6 || got[5] != "1998" || got[4] != "Courtship -- Fiction" {
		t.Fatalf("after the refill row = %q", got)
	}
	renderFree(t, h, "view=list&category=Novels")
	waitForJobTerminal(t, h.db, gutenbergCatalogJob)
	if c, _ := fake.calls(); c != 1 {
		t.Fatalf("a refilled catalog was downloaded again (%d)", c)
	}
}

func TestGutenbergLanguagesAreNamed(t *testing.T) {
	for in, want := range map[string]string{
		"en": "English", "en; fr": "English, French", "FR": "French", "xx": "xx", "": "", "de;;la": "German, Latin",
	} {
		if got := gutenbergLanguages(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}
