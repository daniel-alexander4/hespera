package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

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
	hrefs := map[string]bool{}
	for _, m := range regexp.MustCompile(`<a href="([^"]+)" class="card"`).FindAllStringSubmatch(page, -1) {
		hrefs[strings.SplitN(m[1], "?", 2)[0]] = true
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
	// Every tile leads to a page that answers, and that page sits under Free
	// Resources in the breadcrumb, whatever its media type.
	crumbs := regexp.MustCompile(`(?s)<nav class="breadcrumb".*?</nav>`)
	link := regexp.MustCompile(`<a href="([^"]+)">([^<]+)</a>`)
	// ...and its tab bar is the Free Resources bar: every collection, in hub
	// order, with exactly this one active.
	bar := regexp.MustCompile(`(?s)<nav class="subtabs subtabs--wrap" aria-label="Free Resources">.*?</nav>`)
	tab := regexp.MustCompile(`<a class="subtab( active)?" href="([^"]+)"`)
	var order []string
	for _, c := range freeCollections() {
		order = append(order, html.EscapeString(c.Href))
	}
	for _, s := range freeSections {
		for _, it := range s.Items {
			body := get(it.Href)
			var hrefs, active []string
			for _, m := range tab.FindAllStringSubmatch(bar.FindString(body), -1) {
				hrefs = append(hrefs, m[2])
				if m[1] != "" {
					active = append(active, m[2])
				}
			}
			if strings.Join(hrefs, " ") != strings.Join(order, " ") {
				t.Errorf("%s tab bar = %v, want every free collection %v", it.Href, hrefs, order)
			}
			if len(active) != 1 || active[0] != html.EscapeString(it.Href) {
				t.Errorf("%s active tab = %v, want only its own", it.Href, active)
			}
			nav := crumbs.FindString(body)
			var trail []string
			for _, m := range link.FindAllStringSubmatch(nav, -1) {
				trail = append(trail, m[2]+" "+m[1])
			}
			if strings.Join(trail, " › ") != "Home / › Free Resources /free" {
				t.Errorf("%s breadcrumb = %q, want Home › Free Resources", it.Href, trail)
			}
		}
	}
	for _, want := range []string{
		`<h3 class="section-title">Education</h3>`,
		`<a href="/tv/free?src=ocw" class="card">`,
		`<a href="/tv/free?src=prelinger" class="card">`,
		// Classic films shares Free movies' setup route, so the router scan
		// above can't see it.
		`<a href="/movies/free?src=classic" class="card">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("/free lacks %s", want)
		}
	}
	if !strings.Contains(get("/"), `<a href="/free" class="card">`) {
		t.Fatal("the home page has no Free Resources card")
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
