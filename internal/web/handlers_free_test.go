package web

import (
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"hespera"
	"hespera/internal/config"
)

// The hub reaches every free collection, and the home page reaches the hub.
// Every free catalog registers a ".../setup" route (it creates the library an
// add lands in), so the router's own list of those is the list of free tabs:
// a new one added without a tile on /free fails here. Real (embedded)
// templates, so the tiles and the home card are what ships.
func TestFreeResourcesLinksEveryFreeTab(t *testing.T) {
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t), Version: "9.9.9"})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	h.radioSrc = &fakeRadio{} // Old-time radio searches on render; never live
	get := func(path string) string {
		t.Helper()
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rr.Code)
		}
		return rr.Body.String()
	}
	page := html.UnescapeString(get("/free"))
	tiles := map[string]bool{}
	for _, m := range regexp.MustCompile(`<a href="([^"]+)" class="card"`).FindAllStringSubmatch(page, -1) {
		tiles[m[1]] = true
	}
	// A tab is reached when it is some collection's catalog page (its Browse)
	// and the hub links that collection's home.
	hrefs := map[string]bool{}
	for _, c := range freeCollections() {
		if tiles[c.Home()] {
			hrefs[strings.SplitN(c.Href, "?", 2)[0]] = true
		}
	}

	src, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	tabs := regexp.MustCompile(`HandleFunc\("(/[a-z]+/[a-z]+)/setup"`).FindAllStringSubmatch(string(src), -1)
	if len(tabs) < 7 {
		t.Fatalf("found %d free tabs in router.go, want at least the 7 that exist", len(tabs))
	}
	for _, m := range tabs {
		if !hrefs[m[1]] {
			t.Errorf("/free has no tile for the free tab %s", m[1])
		}
	}
	// Every tile leads to the collection's home, and the home and its catalog
	// page both answer and sit under Free Resources in the breadcrumb,
	// whatever their media type.
	crumbs := regexp.MustCompile(`(?s)<nav class="breadcrumb".*?</nav>`)
	link := regexp.MustCompile(`<a href="([^"]+)">([^<]+)</a>`)
	// ...and its tab bar is the Free Resources bar: every collection, in hub
	// order, with exactly this one active.
	bar := regexp.MustCompile(`(?s)<nav class="subtabs subtabs--wrap" aria-label="Free Resources">.*?</nav>`)
	tab := regexp.MustCompile(`<a class="subtab( active)?" href="([^"]+)"`)
	// Each collection's own row: Browse is its catalog page.
	browse := regexp.MustCompile(`<a class="subtab( active)?" href="([^"]+)"[^>]*>Browse</a>`)
	var order []string
	for _, c := range freeCollections() {
		order = append(order, html.EscapeString(c.Home()))
	}
	for _, s := range freeSections {
		for _, it := range s.Items {
			if !tiles[it.Home()] {
				t.Errorf("/free has no tile linking %s's home %s", it.Name, it.Home())
			}
			for _, target := range []string{it.Home(), it.Href} {
				body := get(target)
				var hrefs, active []string
				for _, m := range tab.FindAllStringSubmatch(bar.FindString(body), -1) {
					hrefs = append(hrefs, m[2])
					if m[1] != "" {
						active = append(active, m[2])
					}
				}
				if strings.Join(hrefs, " ") != strings.Join(order, " ") {
					t.Errorf("%s tab bar = %v, want every free collection's home %v", target, hrefs, order)
				}
				if len(active) != 1 || active[0] != html.EscapeString(it.Home()) {
					t.Errorf("%s active tab = %v, want only its own", target, active)
				}
				b := browse.FindStringSubmatch(body)
				if b == nil || b[2] != html.EscapeString(it.Href) {
					t.Errorf("%s: Browse tab = %v, want a link to %s", target, b, it.Href)
				} else if (b[1] != "") != (target == it.Href) {
					t.Errorf("%s: Browse active = %v, want it active on the catalog page only", target, b[1] != "")
				}
				nav := crumbs.FindString(body)
				var trail []string
				for _, m := range link.FindAllStringSubmatch(nav, -1) {
					trail = append(trail, m[2]+" "+m[1])
				}
				if strings.Join(trail, " › ") != "Home / › Free Resources /free" {
					t.Errorf("%s breadcrumb = %q, want Home › Free Resources", target, trail)
				}
			}
		}
	}
	for _, want := range []string{
		`<h3 class="section-title">Education</h3>`,
		`<a href="/free/ocw" class="card">`,
		`<a href="/free/prelinger" class="card">`,
		// Classic films shares Free movies' setup route, so the router scan
		// above can't see it.
		`<a href="/free/classic" class="card">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("/free lacks %s", want)
		}
	}
	home := get("/")
	if !strings.Contains(home, `<a href="/free" class="card card--free">`) {
		t.Fatal("the home page has no Free Resources card")
	}
	if !strings.Contains(home, `</svg>Free Resources</h3>`) {
		t.Error("the home card doesn't say Free Resources")
	}
	// The card is one of the grid's own and its last: app.css then holds it to
	// the last column, so it is always bottom right.
	_, grid, _ := strings.Cut(home, `<div class="card-grid">`)
	grid, _, _ = strings.Cut(grid, `</div>`)
	if n := strings.Count(grid, `class="card`); n != 9 || strings.LastIndex(grid, `<a href=`) != strings.Index(grid, `<a href="/free"`) {
		t.Errorf("home's card grid has %d cards, want 9 with Free Resources last", n)
	}
	css, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if _, rule, ok := strings.Cut(string(css), ".card.card--free {"); !ok || !strings.Contains(strings.SplitN(rule, "}", 2)[0], "grid-column: -2 / -1;") {
		t.Error("app.css doesn't hold the Free Resources card to the last column")
	}
}

func TestFreeResourcesOnlyServesItsOwnPath(t *testing.T) {
	h, _ := newTestHandler(t)
	for path, want := range map[string]int{"/free/x": http.StatusNotFound} {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rr.Code, want)
		}
	}
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/free", nil))
	if rr.Code == http.StatusOK {
		t.Errorf("POST /free = 200, want a refusal")
	}
}
