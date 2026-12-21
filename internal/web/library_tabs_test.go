package web

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// namedLib adds one of the user's own libraries of kind named name.
func namedLib(t *testing.T, h *Handler, kind, name string) (int64, string) {
	t.Helper()
	root := filepath.Join(h.cfg.MediaRoot, name)
	res, err := h.db.Exec("INSERT INTO libraries(name,type,root_path) VALUES(?,?,?)", name, kind, root)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id, root
}

func dbExec(t *testing.T, h *Handler, q string, args ...any) int64 {
	t.Helper()
	res, err := h.db.Exec(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

var libTabRow = regexp.MustCompile(`(?s)<nav class="subtabs library-tabs" aria-label="Libraries">(.*?)</nav>`)
var libTab = regexp.MustCompile(`<a class="subtab( active)?" href="([^"]*)"[^>]*>([^<]*)</a>`)

// tabsOf is the page's library row as "Name=href" in order, the active one
// starred; nil when the page has no row.
func tabsOf(body string) []string {
	m := libTabRow.FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	var out []string
	for _, a := range libTab.FindAllStringSubmatch(m[1], -1) {
		s := a[3] + "=" + strings.ReplaceAll(a[2], "&amp;", "&")
		if a[1] != "" {
			s = "*" + s
		}
		out = append(out, s)
	}
	return out
}

func get200(t *testing.T, h *Handler, target string) string {
	t.Helper()
	code, body := getPage(t, h, target)
	if code != 200 {
		t.Fatalf("GET %s = %d", target, code)
	}
	return body
}

func wantTabs(t *testing.T, body, target string, want ...string) {
	t.Helper()
	if got := tabsOf(body); strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Errorf("%s library tabs = %q, want %q", target, got, want)
	}
}

func wantIn(t *testing.T, body, target string, in []string, out []string) {
	t.Helper()
	body = strings.ReplaceAll(body, "&amp;", "&")
	for _, s := range in {
		if !strings.Contains(body, s) {
			t.Errorf("%s doesn't list %q", target, s)
		}
	}
	for _, s := range out {
		if strings.Contains(body, s) {
			t.Errorf("%s lists %q", target, s)
		}
	}
}

// TestLibScopeZeroValueUnchanged pins what every existing list reads: a scope
// with no library chosen fills each mark exactly as before library tabs.
func TestLibScopeZeroValueUnchanged(t *testing.T) {
	q := "SELECT 1 FROM t f WHERE 1=1/*libscope*/ UNION SELECT 1 FROM t f WHERE 1=1/*libscope*/"
	got, args := ownLibraries.scoped(q)
	want := strings.ReplaceAll(q, scopeMark, " AND f.library_id IN (SELECT id FROM libraries WHERE collection = ?)")
	if got != want || fmt.Sprint(args) != "[ ]" {
		t.Errorf("ownLibraries.scoped = %q %q", got, args)
	}
	got, args = ownLibraries.inLibrary(7).scoped(q)
	if strings.Count(got, "AND f.library_id = ?") != 2 || fmt.Sprint(args) != "[ 7  7]" {
		t.Errorf("inLibrary(7).scoped = %q %q", got, args)
	}
	if got, args := allLibraries.scoped(q); strings.Contains(got, "library_id") || args != nil {
		t.Errorf("allLibraries.scoped = %q %q", got, args)
	}
}

// TestMediaHomeLibraryTabs walks the four homes whose default is All: the row
// lists All then each own library by name, a tab narrows every list on the
// page and its pager to that library, an Free Resources or foreign library id is
// ignored, and an Free Resources item never shows.
func TestMediaHomeLibraryTabs(t *testing.T) {
	h := newPagesHandler(t)
	ctx := context.Background()

	type home struct {
		kind, base, coll string
		add              func(t *testing.T, lib int64, root, name string, n int)
	}
	homes := []home{
		{"tv", "/tv", "prelinger", func(t *testing.T, lib int64, root, name string, n int) {
			f := dbExec(t, h, "INSERT INTO tv_series_files(library_id,abs_path) VALUES(?,?)", lib, filepath.Join(root, name, "S01E01.mp4"))
			dbExec(t, h, "INSERT INTO tv_series_identities(file_id,status,provider,series_id,season_number,episode_numbers_csv,guessed_title) VALUES(?, 'matched', 'local', ?, 1, '1', ?)",
				f, fmt.Sprintf("local-%d", n), name)
		}},
		{"movies", "/movies", "classic", func(t *testing.T, lib int64, root, name string, n int) {
			seedMovieMetadata(t, h.db, n)
			dbExec(t, h, "UPDATE movie_metadata_cache SET payload_json=json_set(payload_json,'$.title',?) WHERE entity_key=?", name, fmt.Sprintf("movie:%d", n))
			dbExec(t, h, "INSERT INTO movie_files(library_id,abs_path,guessed_title,tmdb_id,match_status) VALUES(?,?,?,?, 'matched')", lib, filepath.Join(root, name+".mp4"), name, n)
		}},
		{"books", "/books", "books", func(t *testing.T, lib int64, root, name string, n int) {
			dbExec(t, h, "INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?, 'epub', ?)", lib, filepath.Join(root, name+".epub"), name)
		}},
		{"audiobooks", "/audiobooks", "audiobooks", func(t *testing.T, lib int64, root, name string, n int) {
			dbExec(t, h, "INSERT INTO audiobooks(library_id,abs_path,title) VALUES(?,?,?)", lib, filepath.Join(root, name+".m4b"), name)
		}},
	}
	other, _ := namedLib(t, h, "music", "Some music")
	n := 100
	for _, c := range homes {
		t.Run(c.kind, func(t *testing.T) {
			kids, kroot := namedLib(t, h, c.kind, "Kids "+c.kind)
			grown, groot := namedLib(t, h, c.kind, "Grown "+c.kind)
			ol, _ := openLibFor(c.coll, c.kind)
			free, err := h.ensureOpenLibrary(ctx, c.coll, ol.Type)
			if err != nil {
				t.Fatal(err)
			}
			kidName, grownName, freeName := "Kidtitle"+c.kind, "Growntitle"+c.kind, "Freetitle"+c.kind
			n++
			c.add(t, kids, kroot, kidName, n)
			n++
			c.add(t, grown, groot, grownName, n)
			n++
			c.add(t, free.ID, free.Root, freeName, n)

			all := fmt.Sprintf("All=%s", c.base)
			g := fmt.Sprintf("Grown %s=%s?library=%d", c.kind, c.base, grown)
			k := fmt.Sprintf("Kids %s=%s?library=%d", c.kind, c.base, kids)

			body := get200(t, h, c.base)
			wantTabs(t, body, c.base, "*"+all, g, k)
			wantIn(t, body, c.base, []string{kidName, grownName}, []string{freeName})

			target := fmt.Sprintf("%s?library=%d", c.base, kids)
			body = get200(t, h, target)
			wantTabs(t, body, target, all, g, "*"+k)
			wantIn(t, body, target, []string{kidName}, []string{grownName, freeName})

			// The in-place pager's fragment reads the same parameter.
			body = get200(t, h, target+"&grid=1")
			wantIn(t, body, target+"&grid=1", []string{kidName}, []string{grownName})

			for _, bad := range []int64{free.ID, other} {
				target := fmt.Sprintf("%s?library=%d", c.base, bad)
				body := get200(t, h, target)
				wantTabs(t, body, target, "*"+all, g, k)
				wantIn(t, body, target, []string{kidName, grownName}, []string{freeName})
			}
		})
	}
}

// TestMediaHomePagerKeepsTheLibrary: page 2 of a library tab is page 2 of
// that library, on every pager the homes render.
func TestMediaHomePagerKeepsTheLibrary(t *testing.T) {
	h := newPagesHandler(t)
	kids, kroot := namedLib(t, h, "audiobooks", "Kids")
	namedLib(t, h, "audiobooks", "Grown")
	for i := 0; i <= listPageSize; i++ {
		dbExec(t, h, "INSERT INTO audiobooks(library_id,abs_path,title) VALUES(?,?,?)", kids, filepath.Join(kroot, fmt.Sprintf("b%03d.m4b", i)), fmt.Sprintf("Book %03d", i))
	}
	target := fmt.Sprintf("/audiobooks?library=%d", kids)
	body := get200(t, h, target)
	if want := fmt.Sprintf(`/audiobooks?library=%d&page=2`, kids); !strings.Contains(strings.ReplaceAll(body, "&amp;", "&"), want) {
		t.Errorf("%s pager doesn't link %s", target, want)
	}
	body = get200(t, h, target+"&page=2")
	wantIn(t, body, target+"&page=2", []string{"Book 060"}, []string{"Book 000"})
}

// TestMediaHomeOneLibraryHasNoTabs: a household with one library of a type
// sees the page it always has.
func TestMediaHomeOneLibraryHasNoTabs(t *testing.T) {
	h := newPagesHandler(t)
	for _, kind := range []string{"music", "tv", "movies", "books", "audiobooks", "home_media"} {
		namedLib(t, h, kind, "Only "+kind)
	}
	if _, err := h.ensureOpenLibrary(context.Background(), "books", "books"); err != nil {
		t.Fatal(err) // an Free Resources library is never a tab
	}
	for _, p := range []string{"/music", "/tv", "/movies", "/books", "/audiobooks", "/photos"} {
		if body := get200(t, h, p); tabsOf(body) != nil || strings.Contains(body, "library-tabs") {
			t.Errorf("%s shows a library row with one library", p)
		}
	}
}

// TestMusicLibraryTabs: Music has a tab per library and no All; the first by
// name is the default, every list on the page reads the tab's library, an id
// that isn't a music library is ignored, and an artist page climbs back to
// its own library's tab.
func TestMusicLibraryTabs(t *testing.T) {
	h := newPagesHandler(t)
	rock, _ := namedLib(t, h, "music", "Rock")
	jazz, _ := namedLib(t, h, "music", "Jazz")
	books, _ := namedLib(t, h, "books", "Books")
	artist := func(lib int64, name, status string) int64 {
		a := dbExec(t, h, "INSERT INTO music_artists(library_id,name) VALUES(?,?)", lib, name)
		dbExec(t, h, "INSERT INTO music_albums(library_id,artist_id,album_artist_id,title,year,match_status) VALUES(?,?,?,?,1970,?)", lib, a, a, name+" album", status)
		return a
	}
	rockArtist := artist(rock, "Rockartist", "unmatched")
	artist(jazz, "Jazzartist", "matched")

	j := fmt.Sprintf("Jazz=/music?library=%d", jazz)
	r := fmt.Sprintf("Rock=/music?library=%d", rock)
	for _, target := range []string{"/music", fmt.Sprintf("/music?library=%d", jazz), fmt.Sprintf("/music?library=%d", books)} {
		body := get200(t, h, target)
		wantTabs(t, body, target, "*"+j, r)
		wantIn(t, body, target, []string{"Jazzartist"}, []string{"Rockartist", "need matching"})
	}
	target := fmt.Sprintf("/music?library=%d", rock)
	body := get200(t, h, target)
	wantTabs(t, body, target, j, "*"+r)
	wantIn(t, body, target, []string{"Rockartist", "1 album need", fmt.Sprintf("library=%d", rock)}, []string{"Jazzartist"})

	if got, want := parentOf(t, h, fmt.Sprintf("/music/artist/%d", rockArtist)), fmt.Sprintf("/music?library=%d", rock); got != want {
		t.Errorf("Back from Rock's artist goes to %q, want %q", got, want)
	}
}

// TestPhotosLibraryTab: a Home Media library tab lists only its pictures, and
// the context a card carries to the viewer keeps the library, so the viewer's
// next picture is the tab's.
func TestPhotosLibraryTab(t *testing.T) {
	h := newPagesHandler(t)
	a, aroot := namedLib(t, h, "home_media", "Holidays")
	b, broot := namedLib(t, h, "home_media", "Archive")
	photo := func(lib int64, root, name, taken string) int64 {
		return dbExec(t, h, "INSERT INTO photos(library_id,abs_path,kind,taken_at) VALUES(?,?, 'photo', ?)", lib, filepath.Join(root, name+".jpg"), taken)
	}
	a1 := photo(a, aroot, "Beach", "2020-01-03 10:00:00")
	photo(b, broot, "Attic", "2020-01-02 10:00:00")
	a2 := photo(a, aroot, "Dunes", "2020-01-01 10:00:00")

	target := fmt.Sprintf("/photos?library=%d", a)
	body := get200(t, h, target)
	wantTabs(t, body, target, "All=/photos", fmt.Sprintf("Archive=/photos?library=%d", b), fmt.Sprintf("*Holidays=/photos?library=%d", a))
	wantIn(t, body, target, []string{"Beach", "Dunes", fmt.Sprintf("/photos/view?id=%d&library=%d", a1, a)}, []string{"Attic"})

	// Newest first: the viewer's next after Beach is Dunes, skipping the
	// other library's Attic, which sits between them in time.
	body = get200(t, h, fmt.Sprintf("/photos/view?id=%d&library=%d", a1, a))
	if !strings.Contains(strings.ReplaceAll(body, "&amp;", "&"), fmt.Sprintf("/photos/view?id=%d&library=%d", a2, a)) {
		t.Errorf("the viewer's next from Beach on the Holidays tab isn't Dunes")
	}

	// A tab keeps the page's own tab and drops the old library's folder.
	body = get200(t, h, fmt.Sprintf("/photos?tab=videos&dir=x&library=%d", a))
	wantTabs(t, body, "videos", "All=/photos?tab=videos", fmt.Sprintf("Archive=/photos?library=%d&tab=videos", b), fmt.Sprintf("*Holidays=/photos?library=%d&tab=videos", a))
}
