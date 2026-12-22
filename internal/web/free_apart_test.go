package web

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// apartItem is one item seeded for TestFreeResourcesNeverMixWithYourOwn: the
// link its card carries (how a list page shows it), the page it opens, and
// the page that page's Back must reach.
type apartItem struct {
	name, kind, coll string // coll "" = the household's own
	link             string // the href a list card carries
	page             string // the item's own page
	shelf            string // where the item is listed, so where Back goes
}

// freeLinks is every free collection a page links to, home or catalog page.
func freeLinks(body string) []string {
	var out []string
	for _, c := range freeCollections() {
		for _, href := range []string{c.Home(), strings.SplitN(c.Href, "?", 2)[0]} {
			if strings.Contains(body, `href="`+href) {
				out = append(out, href+" ("+c.Name+")")
			}
		}
	}
	return out
}

// An empty media page doesn't point at Free Resources either (Dan,
// 2026-12-21: "I still see a free shows link on the tv shows page").
func TestEmptyMediaPagesDoNotLinkToFreeResources(t *testing.T) {
	h := newPagesHandler(t)
	for _, page := range []string{"/books", "/audiobooks", "/tv", "/movies", "/photos", "/podcasts"} {
		_, body := getPage(t, h, page)
		for _, l := range freeLinks(body) {
			t.Errorf("empty %s links to %s", page, l)
		}
	}
}

// Dan, 2026-12-21: "ensure that free resource libraries and paths never mix
// with the personal collection. If I'm in a textbook and hit back, it should
// take me back to textbooks, etc. Check all of them." One item of the
// household's own per media type and one in every Free Resources library:
// no household page lists a free item, each collection's page lists only
// its own, and every item page climbs to the page that lists it.
func TestFreeResourcesNeverMixWithYourOwn(t *testing.T) {
	h := newPagesHandler(t)
	ctx := context.Background()
	ins := func(q string, args ...any) int64 {
		t.Helper()
		res, err := h.db.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	var items []apartItem
	tmdb := 900
	seed := func(kind, coll string, libID int64, root string) {
		t.Helper()
		name := "own"
		shelfOwn := map[string]string{"books": "/books", "audiobooks": "/audiobooks", "tv": "/tv", "movies": "/movies", "home_media": "/photos"}[kind]
		shelfPage := shelfOwn
		if coll != "" {
			name = coll
			shelfPage = "/free/" + coll
		}
		label := fmt.Sprintf("Apart %s %s", kind, name)
		file := filepath.Join(root, strings.ReplaceAll(label, " ", "_"))
		switch kind {
		case "books":
			id := ins("INSERT INTO books (library_id, abs_path, format, title) VALUES (?, ?, 'pdf', ?)", libID, touch(t, file+".pdf"), label)
			items = append(items, apartItem{label, kind, coll, fmt.Sprintf("/book/reader?id=%d", id), fmt.Sprintf("/book/reader?id=%d", id), shelfPage})
		case "audiobooks":
			id := ins("INSERT INTO audiobooks (library_id, abs_path, title) VALUES (?, ?, ?)", libID, touch(t, file+".m4b"), label)
			p := fmt.Sprintf("/audiobook/player?file=%d", id)
			items = append(items, apartItem{label, kind, coll, p, p, shelfPage})
		case "tv":
			series := "local-" + strings.ReplaceAll(strings.ToLower(label), " ", "-")
			f := ins("INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", libID, touch(t, filepath.Join(file, "S01E01.mp4")))
			ins("INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv, guessed_title) VALUES (?, 'matched', 'local', ?, 1, '1', ?)", f, series, label)
			items = append(items, apartItem{label, kind, coll, "/tv/series/" + series, "/tv/series/" + series, shelfPage})
		case "movies":
			tmdb++
			ins("INSERT INTO movie_metadata_cache (entity_key, lang, payload_json) VALUES (?, 'en', ?)", fmt.Sprintf("movie:%d", tmdb),
				fmt.Sprintf(`{"title":%q,"release_date":"1950-01-01","genres":[],"runtime":90}`, label))
			ins("INSERT INTO movie_files (library_id, abs_path, guessed_title, tmdb_id, match_status) VALUES (?, ?, ?, ?, 'matched')", libID, touch(t, file+".mp4"), label, tmdb)
			p := fmt.Sprintf("/movie/%d", tmdb)
			items = append(items, apartItem{label, kind, coll, p, p, shelfPage})
		case "home_media":
			id := ins("INSERT INTO photos (library_id, abs_path, kind, container, taken_at, dir_rel) VALUES (?, ?, 'photo', 'jpeg', '2026-01-01 10:00:00', '')", libID, touch(t, file+".jpg"))
			if coll != "" {
				shelfPage = "/free/" + coll + "?tab=added"
			}
			items = append(items, apartItem{label, kind, coll, fmt.Sprintf("/photos/view?id=%d", id), fmt.Sprintf("/photos/view?id=%d", id), shelfPage})
		default:
			t.Fatalf("no seed for %s", kind)
		}
	}
	for _, kind := range []string{"books", "audiobooks", "tv", "movies", "home_media"} {
		id, root := mediaLib(t, h, kind)
		seed(kind, "", id, root)
	}
	for _, ol := range openLibs {
		l, err := h.ensureOpenLibrary(ctx, ol.Key, ol.Type)
		if err != nil {
			t.Fatal(err)
		}
		seed(ol.Type, ol.Key, l.ID, l.Root)
	}

	// The household's pages list its own items and none of Free Resources.
	ownPages := map[string][]string{"/": nil, "/books": {"books"}, "/audiobooks": {"audiobooks"}, "/tv": {"tv"}, "/movies": {"movies"}, "/photos": {"home_media"}, "/podcasts": nil}
	for page, kinds := range ownPages {
		_, body := getPage(t, h, page)
		// Nor does any of them but Home link to a free collection: those are
		// reached from Free Resources (Home's strip), never from a media page.
		if page != "/" {
			for _, l := range freeLinks(body) {
				t.Errorf("%s links to %s", page, l)
			}
		}
		for _, it := range items {
			listed := strings.Contains(body, `href="`+it.link+`"`) || strings.Contains(body, it.name)
			switch {
			case it.coll != "" && listed:
				t.Errorf("%s lists %q from Free Resources", page, it.name)
			case it.coll == "" && !listed && slices.Contains(kinds, it.kind):
				t.Errorf("%s does not list the household's own %q", page, it.name)
			}
		}
	}
	// Each collection's page lists its own items and nobody else's.
	for _, c := range freeCollections() {
		if c.Live() || c.PodcastSource() != "" {
			continue // webcams and the streamed collections hold no library items
		}
		_, body := getPage(t, h, "/free/"+c.Key+"?tab=added")
		for _, it := range items {
			listed := strings.Contains(body, `href="`+it.link) || strings.Contains(body, it.name)
			switch {
			case it.coll == c.Key && !listed:
				t.Errorf("/free/%s does not list its %q", c.Key, it.name)
			case it.coll != c.Key && listed:
				t.Errorf("/free/%s lists %q, which is not its own", c.Key, it.name)
			}
		}
	}
	// Every item page climbs to where it is listed; a collection's page
	// climbs to Free Resources, and that to Home.
	// Off the TV too: an item page's trail is marked to climb (couch.js),
	// a list page's is not, so its Back stays the Home shortcut.
	for _, it := range items {
		if got := parentOf(t, h, it.page); got != it.shelf {
			t.Errorf("Back from %s (%s) goes to %q, want %q", it.page, it.name, got, it.shelf)
		}
		if _, body := getPage(t, h, it.page); !strings.Contains(body, `<nav class="breadcrumb" aria-label="Breadcrumb" data-couch-climb>`) {
			t.Errorf("%s (%s) doesn't climb off the TV", it.page, it.name)
		}
	}
	lists := []string{"/free", "/books", "/audiobooks", "/tv", "/movies", "/photos"}
	for _, ol := range openLibs {
		lists = append(lists, "/free/"+ol.Key, "/free/"+ol.Key+"?tab=added")
	}
	for _, p := range lists {
		if _, body := getPage(t, h, p); strings.Contains(body, "data-couch-climb") {
			t.Errorf("list page %s climbs off the TV; its Back should go Home", p)
		}
	}
	seen := map[string]bool{}
	for _, ol := range openLibs {
		if !seen[ol.Key] {
			seen[ol.Key] = true
			if got := parentOf(t, h, "/free/"+ol.Key); got != "/free" {
				t.Errorf("Back from /free/%s goes to %q, want /free", ol.Key, got)
			}
		}
	}
	if got := parentOf(t, h, "/free"); got != "/" {
		t.Errorf("Back from /free goes to %q", got)
	}
}
