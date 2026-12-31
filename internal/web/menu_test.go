package web

import (
	"bytes"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"hespera"
	"hespera/internal/config"
)

// The menu drawer is on every page but the players and readers, with one Menu
// button to open it by hand.
func TestMenuOnEveryPageButPlayersAndReaders(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: openTestDB(t), AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	plays := regexp.MustCompile(`player|reader|slideshow`)
	layout, err := fs.ReadFile(hespera.WebFS(), "templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{{template "menu"}}`, `{{template "page-menu"}}`} {
		if !strings.Contains(string(layout), want) {
			t.Errorf("layout.html lacks %s", want)
		}
	}
	with, without := 0, 0
	for page, tpl := range h.tpls {
		var drawer, button bytes.Buffer
		if err := tpl.ExecuteTemplate(&drawer, "menu", nil); err != nil {
			t.Fatal(page, err)
		}
		if err := tpl.ExecuteTemplate(&button, "page-menu", nil); err != nil {
			t.Fatal(page, err)
		}
		has := strings.Contains(drawer.String(), `id="menu-drawer"`)
		if want := !plays.MatchString(page); has != want {
			t.Errorf("%s: menu drawer = %v, want %v", page, has, want)
		}
		// Home's button is in its own header.
		if b := strings.Contains(button.String(), `id="menu-btn"`); b != (has && page != "home.html") {
			t.Errorf("%s: Menu button by the breadcrumb = %v", page, b)
		}
		if has {
			with++
		} else {
			without++
		}
	}
	if with < 40 || without != 8 {
		t.Errorf("%d pages with the menu and %d without, want 40+ and 8", with, without)
	}
}

// The drawer opens with the logo and name, and has no title or Close button:
// Back presses its shade. Home shows them too, in a button that opens the
// drawer, with no Menu button and no library counts, and its first shuffle is
// Shuffle Most Popular.
func TestTheNameIsOnHomeAndInTheDrawer(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t)
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	seedMusicData(t, db)
	_, body := getPage(t, h, "/")
	at := strings.Index(body, `id="menu-drawer"`)
	end := strings.Index(body[max(at, 0):], "</nav>")
	if at < 0 || end < 0 {
		t.Fatal("no drawer on home")
	}
	drawer, page := body[at:at+end], body[:at]+body[at+end:]
	page = page[strings.Index(page, `class="page-header`):strings.Index(page, "<footer")] // not the tab's title or the footer
	name, grid := strings.Index(drawer, "<span>Hespera</span>"), strings.Index(drawer, `class="card-grid"`)
	if name < 0 || name > grid || !strings.Contains(drawer[:grid], "hespera-icon.svg") {
		t.Error("the logo and name aren't at the top of the drawer")
	}
	if strings.Contains(drawer, "<button") || strings.Contains(drawer, ">Menu<") {
		t.Error("the drawer has a Close button or a Menu title")
	}
	if strings.Count(drawer, "data-couch-dismiss") != 1 {
		t.Error("Back has nothing to press in the drawer")
	}
	_, brand, _ := strings.Cut(page, `<button type="button" id="menu-btn"`)
	brand, _, _ = strings.Cut(brand, "</button>")
	if !strings.Contains(brand, "<span>Hespera</span>") || !strings.Contains(brand, "hespera-icon.svg") {
		t.Error("home's logo and name don't open the drawer")
	}
	if strings.Contains(page, "<span>Menu</span>") || strings.Contains(page, " artists · ") {
		t.Error("home still shows a Menu button or the counts")
	}
	popular, all := strings.Index(page, ">Shuffle Most Popular<"), strings.Index(page, ">Shuffle All<")
	if !strings.Contains(page, ">Music Quick Play<") || popular < 0 || all < popular {
		t.Error("want Music Quick Play, with Shuffle Most Popular first")
	}
}
