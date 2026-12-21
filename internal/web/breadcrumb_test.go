package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/config"
)

// newPagesHandler is a handler over the real templates, so a page's
// breadcrumb is rendered as the TV's Back reads it.
func newPagesHandler(t *testing.T) *Handler {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	return h
}

var crumbHref = regexp.MustCompile(`<a href="([^"]*)">`)

// parentOf is where the remote's Back goes from a page on the TV
// (couch.js parentHref): the breadcrumb's last link, else the
// [data-couch-parent] link.
func parentOf(t *testing.T, h *Handler, target string) string {
	t.Helper()
	code, body := getPage(t, h, target)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", target, code)
	}
	if i := strings.Index(body, `<nav class="breadcrumb"`); i >= 0 {
		nav := body[i:]
		nav = nav[:strings.Index(nav, "</nav>")]
		m := crumbHref.FindAllStringSubmatch(nav, -1)
		if len(m) > 0 {
			return strings.ReplaceAll(m[len(m)-1][1], "&amp;", "&")
		}
	}
	m := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-couch-parent`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("GET %s: no breadcrumb and no data-couch-parent link", target)
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

// Every item page climbs to the page it is listed on: its media type's page
// for the household's own, its collection's page for anything added from
// Free Resources — a classic film's Back never lands on Movies, where it is not
// listed. Deletes land on the same page.
func TestItemPagesClimbToWhereTheyAreListed(t *testing.T) {
	h := newPagesHandler(t)
	ctx := context.Background()
	lib := func(kind, coll string) (int64, string) {
		t.Helper()
		if coll == "" {
			return mediaLib(t, h, kind)
		}
		ol, _ := openLibFor(coll, kind)
		l, err := h.ensureOpenLibrary(ctx, coll, ol.Type)
		if err != nil {
			t.Fatal(err)
		}
		return l.ID, l.Root
	}
	ins := func(q string, args ...any) int64 {
		t.Helper()
		res, err := h.db.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	want := func(target, parent string) {
		t.Helper()
		if got := parentOf(t, h, target); got != parent {
			t.Errorf("Back from %s goes to %q, want %q", target, got, parent)
		}
	}

	for _, c := range []struct {
		coll, shelf, deleted string
		tmdb                 int
	}{{"", "/movies", "/movies?deleted=", 101}, {"classic", "/free/classic", "/free/classic?tab=added&deleted=", 102}} {
		id, root := lib("movies", c.coll)
		seedMovieMetadata(t, h.db, c.tmdb)
		film := touch(t, filepath.Join(root, fmt.Sprintf("Film %d.mp4", c.tmdb)))
		fid := ins("INSERT INTO movie_files(library_id,abs_path,guessed_title,tmdb_id,match_status) VALUES(?,?,?,?, 'matched')", id, film, "Film", c.tmdb)
		unmatched := ins("INSERT INTO movie_files(library_id,abs_path,guessed_title) VALUES(?,?,?)", id, filepath.Join(root, fmt.Sprintf("Odd %d.mp4", c.tmdb)), "Odd")
		want(fmt.Sprintf("/movie/%d", c.tmdb), c.shelf)
		want(fmt.Sprintf("/movie/player?file=%d", fid), fmt.Sprintf("/movie/%d", c.tmdb))
		want(fmt.Sprintf("/movie/player?file=%d", unmatched), c.shelf)
		rec := postMediaDelete(t, h, "/movie/delete", url.Values{"tmdb_id": {fmt.Sprint(c.tmdb)}, "title": {"Film"}})
		if loc := rec.Header().Get("Location"); loc != c.deleted+"Film" {
			t.Errorf("deleting a film from %q lands on %q", c.coll, loc)
		}
	}

	for _, c := range []struct{ coll, shelf, series string }{{"", "/tv", "local-1"}, {"classic", "/free/classic", "local-2"}, {"ocw", "/free/ocw", "local-3"}} {
		id, root := lib("tv", c.coll)
		var files []int64
		for ep := 1; ep <= 2; ep++ {
			f := ins("INSERT INTO tv_series_files(library_id,abs_path) VALUES(?,?)", id, touch(t, filepath.Join(root, c.series, fmt.Sprintf("S01E0%d.mp4", ep))))
			ins("INSERT INTO tv_series_identities(file_id,status,provider,series_id,season_number,episode_numbers_csv,guessed_title) VALUES(?, 'matched', 'local', ?, 1, ?, 'Show')", f, c.series, fmt.Sprint(ep))
			files = append(files, f)
		}
		want("/tv/series/"+c.series, c.shelf)
		want(fmt.Sprintf("/tv/season/?series=%s&season=1", c.series), "/tv/series/"+c.series)
		rec := postMediaDelete(t, h, "/tv/series/delete", url.Values{"series_id": {c.series}, "name": {"Show"}})
		landing := c.shelf + "?deleted=Show"
		if c.coll != "" {
			landing = c.shelf + "?tab=added&deleted=Show"
		}
		if loc := rec.Header().Get("Location"); loc != landing {
			t.Errorf("deleting a show from %q lands on %q, want %q", c.coll, loc, landing)
		}
	}

	for _, c := range []struct{ coll, shelf string }{{"", "/books"}, {"comics", "/free/comics"}} {
		id, root := lib("books", c.coll)
		b := ins("INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?,'pdf','Book')", id, touch(t, filepath.Join(root, "Book "+c.coll+".pdf")))
		want(fmt.Sprintf("/book/reader?id=%d", b), c.shelf)
		want(fmt.Sprintf("/books/view?id=%d", b), c.shelf)
		want(fmt.Sprintf("/books/cover?id=%d&back=%s", b, url.QueryEscape(fmt.Sprintf("/book/reader?id=%d", b))), fmt.Sprintf("/book/reader?id=%d", b))
		_, body := getPage(t, h, fmt.Sprintf("/book/reader?id=%d", b))
		if !strings.Contains(body, fmt.Sprintf(`href="/books/view?id=%d"`, b)) {
			t.Error("the reader has no way to the book's own page")
		}
		rec := postMediaDelete(t, h, "/books/delete", url.Values{"id": {fmt.Sprint(b)}})
		landing := c.shelf + "?deleted=Book"
		if c.coll != "" {
			landing = c.shelf + "?tab=added&deleted=Book"
		}
		if loc := rec.Header().Get("Location"); loc != landing {
			t.Errorf("deleting a book from %q lands on %q, want %q", c.coll, loc, landing)
		}
	}

	for _, c := range []struct{ coll, shelf string }{{"", "/audiobooks"}, {"audiobooks", "/free/audiobooks"}} {
		id, root := lib("audiobooks", c.coll)
		a := ins("INSERT INTO audiobooks(library_id,abs_path,title) VALUES(?,?,'Tale')", id, touch(t, filepath.Join(root, "Tale "+c.coll+".m4b")))
		want(fmt.Sprintf("/audiobook/player?file=%d", a), c.shelf)
		_, body := getPage(t, h, fmt.Sprintf("/audiobook/player?file=%d", a))
		if !strings.Contains(body, `<h1><a href="`+c.shelf+`"`) {
			t.Errorf("the audiobook header doesn't link %s", c.shelf)
		}
		rec := postMediaDelete(t, h, "/audiobook/delete", url.Values{"id": {fmt.Sprint(a)}})
		landing := c.shelf + "?deleted=Tale"
		if c.coll != "" {
			landing = c.shelf + "?tab=added&deleted=Tale"
		}
		if loc := rec.Header().Get("Location"); loc != landing {
			t.Errorf("deleting an audiobook from %q lands on %q, want %q", c.coll, loc, landing)
		}
	}

	// A clip climbs to the list it was played from.
	pid, proot := lib("home_media", "")
	clip := ins("INSERT INTO photos (library_id, abs_path, kind, container, taken_at, dir_rel) VALUES (?, ?, 'video', 'mp4', '2026-01-01 10:00:00', 'Trip')", pid, touch(t, filepath.Join(proot, "Trip", "a.mp4")))
	want(fmt.Sprintf("/photo/player?file=%d&tab=videos&dir=Trip", clip), "/photos?dir=Trip&tab=videos")
	want(fmt.Sprintf("/photos/view?id=%d&tab=videos&dir=Trip", clip), "/photos?dir=Trip&tab=videos")

	// Podcasts: a feed's show climbs to Podcasts, old-time radio's and
	// concerts' to their own pages; Podcasts itself to Home.
	want("/podcasts", "/")
	want("/podcasts/explore", "/podcasts")
	for _, c := range []struct{ source, shelf string }{{"rss", "/podcasts"}, {podcastSourceArchive, "/free/radio"}, {podcastSourceConcert, "/free/concerts"}} {
		p := ins("INSERT INTO podcasts (feed_url, source, title) VALUES (?, ?, 'Show')", "https://example.com/"+c.source, c.source)
		want(fmt.Sprintf("/podcasts/show?id=%d", p), c.shelf)
		rec := postMediaDelete(t, h, "/podcasts/unsubscribe", url.Values{"id": {fmt.Sprint(p)}})
		if loc := rec.Header().Get("Location"); loc != c.shelf {
			t.Errorf("unfollowing a %s show lands on %q, want %q", c.source, loc, c.shelf)
		}
	}
}
