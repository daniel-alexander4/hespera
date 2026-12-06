package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/config"
)

// The remote-control residue of the v0.58.0 control audit (pending #39): the
// markup a TV remote depends on. The behaviour behind it is covered by the
// jsdom suites (confirm.test.js, couch.test.js); these pin the templates.

func readTemplate(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../web/templates", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The browser's confirm() puts OK in focus, so one Enter on the remote
// confirmed a delete. Every destructive form asks through the shell's overlay.
func TestNoTemplateUsesBrowserConfirm(t *testing.T) {
	files, err := filepath.Glob("../../web/templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("no templates found (%v)", err)
	}
	call := regexp.MustCompile(`(^|[^\w-])confirm\(`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "{{/*") || strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if call.MatchString(line) {
				t.Errorf("%s:%d calls the browser's confirm(); use data-confirm on the form", filepath.Base(f), i+1)
			}
		}
	}

	for _, c := range []struct{ file, action string }{
		{"settings.html", "/libraries/delete"},
		{"movie_detail.html", "/movie/unmatch"},
		{"movie_detail.html", "/movie/art/clear"},
		{"music_playlist.html", "/music/playlist/delete"},
		{"podcast_show.html", "/podcasts/unsubscribe"},
	} {
		src := readTemplate(t, c.file)
		re := regexp.MustCompile(`<form[^>]*action="` + regexp.QuoteMeta(c.action) + `"[^>]*>`)
		tag := re.FindString(src)
		if tag == "" {
			t.Errorf("%s: no form posting to %s", c.file, c.action)
			continue
		}
		if !strings.Contains(tag, `data-confirm="`) {
			t.Errorf("%s: the %s form does not ask first (data-confirm): %s", c.file, c.action, tag)
		}
	}
}

// The overlay lives in the shell, so every page has it and loads its script.
func TestShellCarriesConfirmOverlay(t *testing.T) {
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t), Version: "9.8.7"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/comics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/comics = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<div id="confirm-modal" class="playlist-modal hidden" data-couch-overlay>`,
		`<button id="confirm-cancel" type="button" class="btn btn-sm" data-couch-dismiss>Cancel</button>`,
		`<button id="confirm-ok" type="button"`,
		`<script src="/static/confirm.js?v=9.8.7" defer></script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page shell lacks %s", want)
		}
	}
}

// A match-review search result must be a real button: a <div> with a click
// listener is out of reach of Enter and the remote's ring.
func TestMatchReviewResultsAreButtons(t *testing.T) {
	for _, f := range []string{"tv_match_review.html", "movie_match_review.html"} {
		src := readTemplate(t, f)
		if !strings.Contains(src, `'<button type="button" class="tv-match-search-item" data-id="' + id + '">'`) {
			t.Errorf("%s: search results are not <button type=button>", f)
		}
		if strings.Contains(src, `<div class="tv-match-search-item" data-id`) {
			t.Errorf("%s: a click-only <div> result is still rendered", f)
		}
	}
}

// The pager's ‹ › are invisible unless the mouse is the input; they must not
// be in the ring (couch.js skips tabindex="-1").
func TestGridPagerArrowsOutOfTheRing(t *testing.T) {
	src := readTemplate(t, "partials_grid_pager.html")
	for _, cls := range []string{"grid-pager-prev", "grid-pager-next"} {
		tag := regexp.MustCompile(`<a class="grid-pager-btn ` + cls + `"[^>]*>`).FindString(src)
		if !strings.Contains(tag, `tabindex="-1"`) {
			t.Errorf("%s arrow is focusable by the ring: %q", cls, tag)
		}
	}
}

// Playlist Move up/down reload the page; the buttons carry the key that puts
// the ring back on the moved row's same button.
func TestPlaylistMoveButtonsReturnTheRing(t *testing.T) {
	src := readTemplate(t, "music_playlist.html")
	for _, key := range []string{`data-couch-return="up-{{$t.ID}}"`, `data-couch-return="down-{{$t.ID}}"`} {
		if !strings.Contains(src, key) {
			t.Errorf("music_playlist.html: move button lacks %s", key)
		}
	}
}

// Typing-only controls are hidden on the TV (.not-tv): PDF Search, and the
// playlist picker's new-playlist box plus Save queue, whose panel is only that
// box. Picking an existing playlist stays.
func TestTypingOnlyControlsAreNotTV(t *testing.T) {
	for _, c := range []struct{ file, tag string }{
		{"book_reader.html", `<button type="button" class="btn not-tv" id="pdfFindBtn"`},
		{"book_reader.html", `<form class="pdf-find not-tv" id="pdfFind"`},
		{"layout.html", `<form id="plpick-new" class="plpick-new not-tv">`},
		{"player.html", `<button id="player-save-btn" type="button" class="player-menu-item not-tv" data-playlist-save`},
	} {
		if !strings.Contains(readTemplate(t, c.file), c.tag) {
			t.Errorf("%s: missing %s", c.file, c.tag)
		}
	}
	if strings.Contains(readTemplate(t, "player.html"), `id="player-add-btn" type="button" class="player-menu-item not-tv"`) {
		t.Error("player.html: Add this song must stay on the TV (it picks an existing playlist)")
	}
}
