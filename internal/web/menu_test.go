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
