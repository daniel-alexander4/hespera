package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/config"
)

var spaces = regexp.MustCompile(`\s+`)

// words is a page's text without tags, for reading what it says.
func words(body string) string {
	return spaces.ReplaceAllString(html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, "")), " ")
}

// TestAddingALibraryOutsideTheMediaFolder walks a first run whose media is on
// a second drive: the refusal explains itself and leads to the media folder,
// the saved change stays visible until a restart, and after it the library
// can be added.
func TestAddingALibraryOutsideTheMediaFolder(t *testing.T) {
	db := openTestDB(t)
	home, drive := t.TempDir(), t.TempDir()
	music := filepath.Join(drive, "music")
	if err := os.Mkdir(music, 0o755); err != nil {
		t.Fatal(err)
	}
	start := func(appMode bool) *Handler {
		t.Helper()
		h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: home}, DB: db, AppMode: appMode})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Shutdown)
		<-h.displayBootDone
		return h
	}
	h := start(false)
	add := func() (int, string) {
		t.Helper()
		rr := postForm(t, h.Router(), "/libraries/new", url.Values{"name": {"Drive & music"}, "type": {"books"}, "root_path": {music}})
		return rr.Code, rr.Body.String()
	}
	settings := func(h *Handler) string {
		t.Helper()
		_, body := getPage(t, h, "/settings?open=libraries")
		return body
	}
	setFolder := func(dir string) {
		t.Helper()
		if rr := postForm(t, h.Router(), "/libraries/media-root", url.Values{"media_root": {dir}}); rr.Code != http.StatusSeeOther {
			t.Fatalf("save media folder = %d", rr.Code)
		}
	}
	const restart = "Restart Hespera to use "

	// Refused: the form comes back filled in, says why, and links the fix.
	code, body := add()
	if code != http.StatusBadRequest {
		t.Fatalf("outside folder = %d", code)
	}
	if !strings.Contains(words(body), music+" isn't inside your media folder, "+home+".") ||
		!strings.Contains(body, `<a href="/settings?open=libraries">change the media folder</a>`) {
		t.Fatalf("the refusal doesn't explain itself:\n%s", words(body))
	}
	for _, kept := range []string{`value="Drive &amp; music"`, `value="` + music + `"`, `<option value="books" selected>`} {
		if !strings.Contains(body, kept) {
			t.Errorf("the form lost %s", kept)
		}
	}
	if b := settings(h); strings.Contains(words(b), restart) {
		t.Fatal("a restart is asked for with nothing changed")
	}

	// Saved, not in force: said on every later visit, with the saved folder
	// in the box, so saving again can't put the old one back.
	if _, err := h.createLibrary(context.Background(), "Old one", "music", filepath.Join(home, "m")); err != nil {
		t.Fatal(err)
	}
	setFolder(drive)
	b := settings(h)
	if !strings.Contains(words(b), restart+drive+" as the media folder. This library is outside it and will stop working: Old one.") {
		t.Fatalf("no word of the waiting change:\n%s", words(b))
	}
	if strings.Contains(words(b), "Close this window") {
		t.Error("a server is restarted by closing a window")
	}
	if !strings.Contains(b, `name="media_root" class="input" value="`+drive+`"`) {
		t.Error("the box doesn't show the saved folder")
	}
	code, body = add()
	if code != http.StatusBadRequest || !strings.Contains(words(body), "Restart Hespera first, then add it.") {
		t.Fatalf("before the restart: %d\n%s", code, words(body))
	}

	// Cleared: back to the default, which is the one in force.
	setFolder("")
	if strings.Contains(words(settings(h)), restart) {
		t.Fatal("clearing the change still asks for a restart")
	}

	// Restarted.
	setFolder(drive)
	h = start(true)
	if strings.Contains(words(settings(h)), restart) {
		t.Fatal("still asks for a restart after it")
	}
	if code, body := add(); code != http.StatusSeeOther {
		t.Fatalf("after the restart: %d\n%s", code, words(body))
	}
	// Clearing it now does change what the next start uses.
	setFolder("")
	if w := words(settings(h)); !strings.Contains(w, restart+home+" as the media folder. Close this window, then open Hespera again. This library is outside it and will stop working: Drive & music.") {
		t.Fatalf("cleared back to the default:\n%s", w)
	}

	// The drive is gone at the next start.
	setFolder(drive)
	if err := os.Rename(drive, drive+"-away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(drive + "-away") })
	h = start(false)
	w := words(settings(h))
	if !strings.Contains(w, "The saved media folder "+drive+" can't be opened, so Hespera is using "+home+".") || strings.Contains(w, restart) {
		t.Fatalf("missing drive:\n%s", w)
	}

	// Any other refusal comes back on the form too.
	rr := postForm(t, h.Router(), "/libraries/new", url.Values{"name": {""}, "type": {"music"}, "root_path": {home}})
	if rr.Code != http.StatusBadRequest || !strings.Contains(words(rr.Body.String()), "Fill in a name, a type and a folder.") || strings.Contains(words(rr.Body.String()), "isn't inside") {
		t.Fatalf("no name: %d\n%s", rr.Code, words(rr.Body.String()))
	}
}
