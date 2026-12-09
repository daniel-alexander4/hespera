package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/comics"
	"hespera/internal/config"
	"hespera/internal/textbooks"
)

// The list views of Textbooks, Sheet music and Comics, against the real
// templates: the columns, the card's own action in each row, a sort that
// orders the whole collection, and link-out rows that keep their attributes.

// inOrder fails unless every needle is in body, each after the one before.
func inOrder(t *testing.T, body string, needles ...string) {
	t.Helper()
	rest := body
	for _, n := range needles {
		i := strings.Index(rest, n)
		if i < 0 {
			t.Fatalf("%q not on the page after the needles before it in %q", n, needles)
		}
		rest = rest[i+len(n):]
	}
}

// realTemplateHandler is a handler on the embedded templates, a Books
// library under its media root.
func realTemplateHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	root := filepath.Join(h.cfg.MediaRoot, "Books")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.createLibrary(context.Background(), "Books", "books", root); err != nil {
		t.Fatal(err)
	}
	return h, root
}

func serveBody(t *testing.T, h *Handler, target string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestTextbooksListView(t *testing.T) {
	h, fake, _ := readyTextbooksHandler(t)
	// Biology is downloading: its row says so, like its card.
	bio, _ := h.openstax.Book("biology-2e")
	base, err := textbookBase(bookLibrary{Root: tbRoot(h)}, bio)
	if err != nil {
		t.Fatal(err)
	}
	h.claimTextbook(base)
	defer h.releaseTextbook(base)

	body := getTextbooks(t, h, "view=list")
	if !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "textbook-card") {
		t.Fatal("the list view shows no table, or still shows cards")
	}
	inOrder(t, body,
		`<a href="/books/textbooks?dir=asc&amp;sort=title">Title</a>`,
		`<a href="/books/textbooks?dir=asc&amp;sort=authors">Authors</a>`,
		`<a href="/books/textbooks?dir=asc&amp;sort=subject">Subject</a>`,
		`<th scope="col">Licence</th>`,
		`<th scope="col">Format</th>`,
		`<span class="visually-hidden">Action</span>`)
	// Format is what Add makes: the EPUB where the catalog gives an archive
	// id (Calculus), the PDF where it doesn't (Biology).
	inOrder(t, body, `<tr data-free-card="calculus-volume-1">`, `<td>Ann Author</td>`, `<td>Math</td>`, `<td class="nw">EPUB</td>`,
		`data-free-add`, `name="id" value="calculus-volume-1"`, `name="back" value="/books/textbooks"`, `free-add-error`)
	inOrder(t, body, `<tr data-free-card="biology-2e">`, `<td class="nw">PDF</td>`, `Downloading…`)

	// Subject orders the whole list: Matemáticas, Math, Science — not the
	// catalog's Calculus, Biology, Cálculo.
	body = getTextbooks(t, h, "view=list&sort=subject")
	inOrder(t, body, `data-free-card="cálculo-volumen-1"`, `data-free-card="calculus-volume-1"`, `data-free-card="biology-2e"`)
	if !strings.Contains(body, `aria-sort="ascending"><a href="/books/textbooks?dir=desc&amp;sort=subject">Subject`) {
		t.Error("the Subject heading isn't marked ascending with a link to flip it")
	}
	body = getTextbooks(t, h, "view=list&sort=subject&dir=desc")
	inOrder(t, body, `data-free-card="biology-2e"`, `data-free-card="calculus-volume-1"`, `data-free-card="cálculo-volumen-1"`)

	// The Open Textbook Library keeps its own order, headings that don't
	// sort, and links that open in the browser armed for the Downloads pickup.
	fake.otl = []textbooks.OTLBook{
		{Title: "Zoology Now", Author: "Zed", Year: "2019", License: "CC BY", Href: "https://open.umn.edu/opentextbooks/textbooks/zoology"},
		{Title: "Algebra", Href: "https://open.umn.edu/opentextbooks/textbooks/algebra"},
	}
	body = getTextbooks(t, h, "view=list&q=calculus&sort=title")
	otl := body[strings.Index(body, "From the Open Textbook Library"):]
	inOrder(t, otl, `<th scope="col">Title</th>`, `<th scope="col">Author</th>`, `<th scope="col" class="num">Year</th>`, `<th scope="col">Licence</th>`)
	inOrder(t, otl,
		`<a href="https://open.umn.edu/opentextbooks/textbooks/zoology" target="_blank" rel="noopener noreferrer" data-incoming="textbooks">Zoology Now</a>`,
		`<td class="num">2019</td>`,
		`<a href="https://open.umn.edu/opentextbooks/textbooks/algebra" target="_blank" rel="noopener noreferrer" data-incoming="textbooks">Algebra</a>`,
		`<td class="dim"></td>`)

	// Cards stay cards.
	if body := getTextbooks(t, h, "view=cards"); strings.Contains(body, `<table class="free-list">`) || !strings.Contains(body, "textbook-card") {
		t.Fatal("?view=cards did not show the cards")
	}
}

// sheetRecord is mutopiaRecord with the date, opus and arranger filled in.
func sheetRecord(id int, title, composer, opus, date, arranger, style string) string {
	l := make([]string, 32)
	name := fmt.Sprintf("p%d", id)
	l[0], l[1], l[2] = fmt.Sprint(id), "TestC/", name
	l[8], l[6] = name+"-let.pdf", name+"-let.pdf"
	l[9] = name + "-preview.svg"
	l[10], l[11] = "0", "0"
	l[12], l[13], l[14], l[16], l[17], l[18], l[20], l[22] = title, composer, opus, "Piano", date, style, arranger, "Public Domain"
	return "**********\n" + strings.Join(l, "\n") + "\n"
}

func TestSheetMusicListView(t *testing.T) {
	h, root := realTemplateHandler(t)
	_ = root
	h.sheet = &fakeSheet{}
	// 106 Baroque pieces: titles Piece 000…104 run the opposite way to their
	// dates (c. 1900 down to c. 1796), and one piece has no date at all.
	var body strings.Builder
	for i := 0; i <= 104; i++ {
		opus := ""
		if i == 7 {
			opus = "BWV 7"
		}
		body.WriteString(sheetRecord(1000+i, fmt.Sprintf("Piece %03d", i), "Test Composer", opus, fmt.Sprintf("c. %d", 1900-i), "", "Baroque"))
	}
	body.WriteString(sheetRecord(2000, "Piece 050b", "Another", "", "", "Arr. Someone", "Baroque"))
	table := "0001:0000000\n"
	if _, _, err := h.sheetCatalog.Replace([]byte(fmt.Sprintf("%012d\n", 13+len(table)) + table + body.String())); err != nil {
		t.Fatal(err)
	}

	page := serveBody(t, h, "/books/sheet?view=list&style=Baroque")
	if !strings.Contains(page, `<table class="free-list">`) || strings.Contains(page, "sheet-card") {
		t.Fatal("the list view shows no table, or still shows cards")
	}
	inOrder(t, page,
		`sort=title&amp;style=Baroque">Title</a>`, `sort=composer&amp;style=Baroque">Composer</a>`, `<th scope="col">Opus</th>`, `<th scope="col">Instruments</th>`,
		`<th scope="col">Style</th>`, `sort=date&amp;style=Baroque">Date</a>`, `<th scope="col">Arranger</th>`, `<th scope="col">Licence</th>`,
		`<span class="visually-hidden">Action</span>`)
	if n := strings.Count(page, "<tr data-free-card="); n != freeListRows {
		t.Fatalf("the list's first page has %d rows, want %d", n, freeListRows)
	}
	inOrder(t, page, `<tr data-free-card="1007">`, `<td>BWV 7</td>`, `<td>Piano</td>`, `<td>Baroque</td>`, `<td class="nw">c. 1893</td>`,
		`<td class="dim"></td>`, `<td class="nw">Public Domain</td>`, `data-free-add`, `name="id" value="1007"`, `name="back" value="/books/sheet?style=Baroque&amp;view=list"`, `free-add-error`)
	if strings.Contains(page, "data-free-add-all") {
		t.Error("Add all offered for more pieces than the page holds")
	}

	// Date orders all 106, not the page on screen: the oldest (Piece 104,
	// c. 1796) leads page one, and the undated piece ends page two.
	page = serveBody(t, h, "/books/sheet?view=list&style=Baroque&sort=date")
	inOrder(t, page, `<tr data-free-card="1104">`, `<tr data-free-card="1103">`)
	if !strings.Contains(page, `href="/books/sheet?dir=asc&amp;sort=date&amp;style=Baroque&page=2"`) {
		t.Error("the pager doesn't carry the sort to page two")
	}
	page = serveBody(t, h, "/books/sheet?view=list&style=Baroque&sort=date&page=2")
	if n := strings.Count(page, "<tr data-free-card="); n != 6 {
		t.Fatalf("page two has %d rows, want 6", n)
	}
	inOrder(t, page, `<tr data-free-card="1004">`, `<tr data-free-card="1000">`, `<tr data-free-card="2000">`)
	// …and still last when the newest come first.
	page = serveBody(t, h, "/books/sheet?view=list&style=Baroque&sort=date&dir=desc&page=2")
	inOrder(t, page, `<tr data-free-card="1100">`, `<tr data-free-card="1104">`, `<tr data-free-card="2000">`)
	// The cards keep their 60 a page, and so do the grid pager's fragments
	// even when the list is the device's view.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/books/sheet?style=Baroque&grid=1&page=2", nil)
	req.AddCookie(&http.Cookie{Name: freeViewCookie, Value: "list"})
	h.Router().ServeHTTP(rec, req)
	if n := strings.Count(rec.Body.String(), `free-card sheet-card" data-free-card=`); n != 106-listPageSize {
		t.Fatalf("grid fragment page two has %d cards, want %d", n, 106-listPageSize)
	}
	page = serveBody(t, h, "/books/sheet?view=cards&style=Baroque")
	if n := strings.Count(page, `class="band-album-card band-album-card--poster free-card sheet-card"`); n != listPageSize {
		t.Fatalf("cards page has %d cards, want %d", n, listPageSize)
	}
}

func TestSheetMusicListViewIMSLP(t *testing.T) {
	h, _ := realTemplateHandler(t)
	h.sheet = &fakeSheet{}
	if _, _, err := h.sheetCatalog.Replace(testMutopiaCatalog()); err != nil {
		t.Fatal(err)
	}
	page := serveBody(t, h, "/books/sheet?view=list&q=bach")
	imslp := page[strings.Index(page, "From IMSLP"):]
	inOrder(t, imslp, `<th scope="col">Work</th>`, `<th scope="col">Composer</th>`, `<span class="visually-hidden">Action</span>`,
		`<a href="/books/sheet/imslp?title=Cello`, `<td>Johann Sebastian Bach</td>`, `Files</a>`)
	if !strings.Contains(page, `<tr data-free-card="359">`) {
		t.Error("Mutopia's results aren't listed")
	}
}

func TestComicsListView(t *testing.T) {
	h, _ := realTemplateHandler(t)
	fake := &fakeComics{}
	h.comicsSrc = fake
	if _, err := h.episodes.Replace([]byte(`[
	 {"name":"ep01_Zebra","total_pages":3,"translated_languages":["en"]},
	 {"name":"ep02_Apple","total_pages":2,"translated_languages":["en"]},
	 {"name":"ep03_Mango","total_pages":4,"translated_languages":["en"]}
	]`)); err != nil {
		t.Fatal(err)
	}
	// Episode 3 is already in the library.
	eps := h.episodes.Episodes()
	lib, err := h.openLibrary(context.Background(), "comics", "books")
	if err != nil {
		t.Fatal(err)
	}
	dst, err := episodeDestination(lib, eps[2])
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	if err := os.WriteFile(dst, testCBZ("000.jpg"), 0o644); err != nil {
		t.Fatal(err)
	}

	page := serveBody(t, h, "/books/comics?view=list")
	if !strings.Contains(page, `<table class="free-list">`) || strings.Contains(page, "comic-card") {
		t.Fatal("the list view shows no table, or still shows cards")
	}
	inOrder(t, page, `sort=episode">Episode</a>`, `sort=title">Title</a>`, `<th scope="col" class="num">Pages</th>`,
		`<span class="visually-hidden">Action</span>`)
	inOrder(t, page, `<tr data-free-card="1">`, `<td class="num">1</td>`, `Zebra`, `<td class="num">3</td>`,
		`data-free-add`, `name="id" value="1"`, `name="back" value="/books/comics"`, `free-add-error`)
	inOrder(t, page, `<tr data-free-card="3">`, `In library`)
	if !strings.Contains(page, "data-free-add-all") {
		t.Error("Add all is gone from the list")
	}
	// Title orders every episode: Apple, Mango, Zebra.
	page = serveBody(t, h, "/books/comics?view=list&sort=title")
	inOrder(t, page, `<tr data-free-card="2">`, `<tr data-free-card="3">`, `<tr data-free-card="1">`)
	page = serveBody(t, h, "/books/comics?view=list&sort=episode&dir=desc")
	inOrder(t, page, `<tr data-free-card="3">`, `<tr data-free-card="2">`, `<tr data-free-card="1">`)

	// The Internet Archive's results sort here, by their own keys, which
	// leave Pepper&Carrot in episode order.
	fake.items = []comics.ArchiveItem{
		{ID: "mango-1950", Title: "Mango", Creator: "Zed", Year: "1950"},
		{ID: "apple-1940", Title: "apple", Year: "1940-01-01"},
		{ID: "kiwi", Title: "Kiwi", Creator: "Amy"},
	}
	ia := func(target string) string {
		p := serveBody(t, h, target)
		return p[strings.Index(p, "From the Internet Archive"):strings.Index(p, "From Pepper&amp;Carrot")]
	}
	// Pepper&Carrot's own sort leaves the archive's results in its order.
	inOrder(t, ia("/books/comics?view=list&q=pepper&sort=title"), `details/mango-1950"`, `details/apple-1940"`, `details/kiwi"`)
	page = ia("/books/comics?view=list&q=pepper")
	inOrder(t, page, `<a href="/books/comics?dir=asc&amp;q=pepper&amp;sort=ia-title">Title</a>`, `sort=ia-creator">Creator</a>`, `sort=ia-year">Year</a>`)
	inOrder(t, page,
		`<a href="https://archive.org/details/mango-1950" target="_blank" rel="noopener noreferrer" data-incoming="comics">Mango</a>`,
		`details/apple-1940`, `details/kiwi`)
	inOrder(t, ia("/books/comics?view=list&q=pepper&sort=ia-creator"), `details/kiwi"`, `details/mango-1950"`, `details/apple-1940"`)
	inOrder(t, ia("/books/comics?view=list&q=pepper&sort=ia-year"), `details/apple-1940"`, `details/mango-1950"`, `details/kiwi"`)
	inOrder(t, ia("/books/comics?view=list&q=pepper&sort=ia-year&dir=desc"), `details/mango-1950"`, `details/apple-1940"`, `details/kiwi"`)
	inOrder(t, ia("/books/comics?view=list&q=pepper&sort=ia-title"), `details/apple-1940"`, `details/kiwi"`, `details/mango-1950"`)
	page = serveBody(t, h, "/books/comics?view=list&q=pepper&sort=ia-title")
	inOrder(t, page[strings.Index(page, "From Pepper&amp;Carrot"):], `<tr data-free-card="1">`, `<tr data-free-card="2">`, `<tr data-free-card="3">`)
}
