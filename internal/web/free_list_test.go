package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"hespera/internal/openmovies"
)

var testCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Year", Key: "year", Num: true, Desc: true},
	{Label: "Licence"},
	{},
}

func TestFreeListReadsTheViewAndRemembersIt(t *testing.T) {
	rec := httptest.NewRecorder()
	fl := newFreeList(rec, httptest.NewRequest("GET", "/x?view=list&page=3", nil), testCols, "")
	if !fl.List {
		t.Fatal("?view=list did not choose the list")
	}
	c := rec.Result().Cookies()
	if len(c) != 1 || c[0].Name != freeViewCookie || c[0].Value != "list" || c[0].MaxAge <= 0 {
		t.Fatalf("cookie = %+v", c)
	}
	// The cookie alone keeps the list on the next visit.
	req := httptest.NewRequest("GET", "/x", nil)
	req.AddCookie(c[0])
	if !newFreeList(httptest.NewRecorder(), req, testCols, "").List {
		t.Fatal("the cookie did not keep the list")
	}
	// ?view=cards overrides the cookie and resets it.
	req = httptest.NewRequest("GET", "/x?view=cards", nil)
	req.AddCookie(c[0])
	rec = httptest.NewRecorder()
	if newFreeList(rec, req, testCols, "").List {
		t.Fatal("?view=cards kept the list")
	}
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].Value != "cards" {
		t.Fatalf("cards cookie = %+v", c)
	}
	// No cookie, no param: cards, and nothing is set.
	rec = httptest.NewRecorder()
	if newFreeList(rec, httptest.NewRequest("GET", "/x", nil), testCols, "").List || len(rec.Result().Cookies()) != 0 {
		t.Fatal("a first visit is not cards-without-a-cookie")
	}
	// A switch link drops the page and keeps the rest.
	if fl.CardsHref != "/x?view=cards" {
		t.Fatalf("CardsHref = %q", fl.CardsHref)
	}
}

func TestFreeListSortTakesOnlyItsOwnColumns(t *testing.T) {
	get := func(target string) freeList {
		return newFreeList(httptest.NewRecorder(), httptest.NewRequest("GET", target, nil), testCols, "title")
	}
	fl := get("/x?q=a&page=2")
	if fl.Sort != "title" || fl.Desc {
		t.Fatalf("default = %q desc %v", fl.Sort, fl.Desc)
	}
	// The active heading flips; another heading starts in its own direction
	// (years high-to-low); a column with no key has no link; page is dropped.
	if h := fl.Heads[0]; !h.Sorted || h.Href != "/x?dir=desc&q=a&sort=title" {
		t.Fatalf("title head = %+v", h)
	}
	if h := fl.Heads[1]; h.Sorted || h.Href != "/x?dir=desc&q=a&sort=year" || !h.Num {
		t.Fatalf("year head = %+v", h)
	}
	if fl.Heads[2].Href != "" || fl.Heads[3].Href != "" {
		t.Fatal("an unsortable column got a link")
	}
	if fl := get("/x?sort=year"); fl.Sort != "year" || !fl.Desc {
		t.Fatalf("sort=year without dir = %q desc %v, want the column's own desc", fl.Sort, fl.Desc)
	}
	if fl := get("/x?sort=year&dir=asc"); fl.Sort != "year" || fl.Desc {
		t.Fatalf("dir=asc ignored: %+v", fl)
	}
	// A key that isn't a column, or a column without a key, keeps the default.
	for _, bad := range []string{"licence", "Licence", "title+desc", "1"} {
		if fl := get("/x?sort=" + bad); fl.Sort != "title" {
			t.Errorf("sort=%q gave %q", bad, fl.Sort)
		}
	}
}

func TestCmpPutsEmptyLastBothWays(t *testing.T) {
	for _, desc := range []bool{false, true} {
		if cmpText("", "x", desc) <= 0 || cmpText("x", "", desc) >= 0 || cmpText("", "", desc) != 0 {
			t.Errorf("desc %v: an empty text doesn't sort after a real one", desc)
		}
		if cmpNum(0, 5, desc) <= 0 || cmpNum(5, 0, desc) >= 0 || cmpNum(0, 0, desc) != 0 {
			t.Errorf("desc %v: an unknown number doesn't sort after a real one", desc)
		}
		s := []string{"", "Beta", "alpha", ""}
		slices.SortStableFunc(s, func(a, b string) int { return cmpText(a, b, desc) })
		want := []string{"alpha", "Beta", "", ""}
		if desc {
			want = []string{"Beta", "alpha", "", ""}
		}
		if !slices.Equal(s, want) {
			t.Errorf("desc %v: %q", desc, s)
		}
		n := []int{0, 2008, 0, 1993}
		slices.SortStableFunc(n, func(a, b int) int { return cmpNum(a, b, desc) })
		if desc && !slices.Equal(n, []int{2008, 1993, 0, 0}) || !desc && !slices.Equal(n, []int{1993, 2008, 0, 0}) {
			t.Errorf("desc %v: %v", desc, n)
		}
	}
}

func TestFreeMoviesListViewSortsTheWholeCatalog(t *testing.T) {
	h, _, _ := newOpenMoviesHandler(t, true)
	saved := openmovies.Films
	openmovies.Films = []openmovies.Film{
		{Title: "Sintel", Year: 2010, Minutes: 15, Credit: "Blender Foundation", Licence: "CC BY 3.0", ArchiveID: "Sintel", File: "s.mp4", Size: 3 << 20},
		{Title: "Big Buck Bunny", Year: 2008, Minutes: 10, Credit: "Blender Foundation", Licence: "CC BY 3.0", ArchiveID: "BBB", File: "b.mp4", Size: 9 << 20},
	}
	t.Cleanup(func() { openmovies.Films = saved })

	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/movies/free?view=list&sort=year&dir=desc", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid") {
		t.Fatalf("list view: %d, table missing or grid shown", rec.Code)
	}
	if i, j := strings.Index(body, `data-free-card="Sintel"`), strings.Index(body, `data-free-card="BBB"`); i < 0 || j < 0 || i > j {
		t.Fatalf("year desc should put Sintel (2010) first: %d %d", i, j)
	}
	if !strings.Contains(body, `aria-sort="descending"><a href="/movies/free?dir=asc&amp;sort=year">Year`) {
		t.Error("the Year heading isn't marked descending with a link to flip it")
	}
	if !strings.Contains(body, `name="id" value="BBB"`) || !strings.Contains(body, "9.0 MiB") {
		t.Error("a row lacks its Add form or its size")
	}
	// The cookie brings the list back with no param; ?view=cards leaves it.
	req := httptest.NewRequest(http.MethodGet, "/movies/free?sort=size", nil)
	req.AddCookie(rec.Result().Cookies()[0])
	rec = httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	body = rec.Body.String()
	if !strings.Contains(body, `<table class="free-list">`) {
		t.Fatal("the cookie didn't keep the list")
	}
	if i, j := strings.Index(body, `data-free-card="BBB"`), strings.Index(body, `data-free-card="Sintel"`); i > j {
		t.Fatal("size sorts largest first by default")
	}
	_, body = getPage(t, h, "/movies/free?view=cards")
	if strings.Contains(body, `<table class="free-list">`) || !strings.Contains(body, "band-albums-grid") {
		t.Fatal("?view=cards did not show the cards")
	}
}

func TestFreeListCarriesOnlyAChosenOrder(t *testing.T) {
	carry := func(target string) string {
		r := httptest.NewRequest("GET", target, nil)
		fl := newFreeList(httptest.NewRecorder(), r, testCols, "title")
		return fl.carry(r, url.Values{"q": {"a"}}).Encode()
	}
	if got := carry("/x?sort=year"); got != "dir=desc&q=a&sort=year" {
		t.Errorf("chosen order: %q", got)
	}
	if got := carry("/x"); got != "q=a" {
		t.Errorf("the default order leaked into the links: %q", got)
	}
	if got := carry("/x?sort=bogus"); got != "q=a" {
		t.Errorf("a refused key was carried: %q", got)
	}
}
