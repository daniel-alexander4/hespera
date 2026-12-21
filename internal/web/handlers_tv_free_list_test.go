package web

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/ocw"
	"hespera/internal/opencourses"
	"hespera/internal/prelinger"
)

// freeShowsLib is the Free Resources TV library the collection key adds to:
// "ocw" (College courses) or "prelinger" (Archive films).
func freeShowsLib(t *testing.T, h *Handler, key string) bookLibrary {
	t.Helper()
	lib, ok, err := h.findOpenLibrary(context.Background(), key, "tv")
	if err != nil || !ok {
		t.Fatalf("%s library: %+v %v %v", key, lib, ok, err)
	}
	return lib
}

// heads is the list's header row, as rendered.
func listHeads(t *testing.T, body string) string {
	t.Helper()
	i, j := strings.Index(body, "<thead>"), strings.Index(body, "</thead>")
	if i < 0 || j < i {
		t.Fatal("no list header")
	}
	return body[i:j]
}

func TestFreeShowsListViewForMIT(t *testing.T) {
	h, o, _, _ := newFreeShowsHandler(t, true)
	o.courses = []ocw.Course{
		{ID: course1806, Title: "MIT 18.06 Linear Algebra, Spring 2005", Year: "2005", Downloads: 1234567},
		{ID: "MIT6.006F11", Title: "MIT 6.006 Introduction to Algorithms", Downloads: 0},
		{ID: "MIT8.01F16", Title: "MIT 8.01 Classical Mechanics", Year: "2016", Downloads: 42},
	}
	o.total = 200
	lib := freeShowsLib(t, h, "ocw")
	dir, err := courseDir(lib, o.courses[2])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.setCourseState(courseStateKey("ocw", "MIT6.006F11"), func(a *courseAdd) { a.Running = true })

	code, body := getPage(t, h, "/tv/free?view=list&sort=year")
	if code != 200 || !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid") {
		t.Fatalf("list view %d: table missing or grid shown", code)
	}
	heads := listHeads(t, body)
	for _, want := range []string{
		`<a href="/tv/free?dir=asc&amp;sort=title">Course</a>`,
		`aria-sort="descending"><a href="/tv/free?dir=asc&amp;sort=year">Year`,
		`<a href="/tv/free?dir=desc&amp;sort=downloads">Downloads</a>`,
	} {
		if !strings.Contains(heads, want) {
			t.Errorf("header lacks %s", want)
		}
	}
	if n := strings.Count(heads, "<th "); n != 4 {
		t.Errorf("%d columns, want Course, Year, Downloads and the action", n)
	}
	for _, want := range []string{
		// The title links to the course page, as the card does.
		`<td class="free-list-title"><a href="/tv/free/course?id=MIT18.06S05_MP4&amp;src=ocw">MIT 18.06`,
		`<td class="num">2005</td>`,
		`<td class="num">1,234,567</td>`,
		`<td class="num dim"></td>`, // 6.006 has no year and no downloads
		`<a class="btn free-add" href="/tv/free/course?id=MIT18.06S05_MP4&amp;src=ocw">Open</a>`,
		`<a class="btn free-add" href="/tv/free/course?id=MIT6.006F11&amp;src=ocw"><span class="free-spinner" aria-hidden="true"></span> Adding…</a>`,
		`href="/tv/free/course?id=MIT8.01F16&amp;src=ocw">` + "<svg",
		"In library</a>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %s", want)
		}
	}
	// An unknown year and no downloads are each an empty dim cell.
	if !regexp.MustCompile(`MIT 6\.006 Introduction to Algorithms</a></td>\s*<td class="num dim"></td>\s*<td class="num dim"></td>`).MatchString(body) {
		t.Error("6.006's missing year and downloads aren't empty dim cells")
	}
	// The pager keeps the order.
	if !strings.Contains(body, `href="/tv/free?dir=desc&amp;sort=year&amp;src=ocw&page=2"`) {
		t.Error("the pager drops the order")
	}

	// The order reaches the archive's search, and only a column's own key does.
	for target, want := range map[string]string{
		"/tv/free?sort=year":                   "year desc",
		"/tv/free?sort=year&dir=asc":           "year asc",
		"/tv/free?sort=title":                  "titleSorter asc",
		"/tv/free?sort=downloads":              "downloads desc",
		"/tv/free?sort=downloads&dir=asc":      "downloads asc",
		"/tv/free":                             "downloads desc",
		"/tv/free?sort=creator":                "downloads desc", // the archive knows it; this page has no such column
		"/tv/free?sort=identifier":             "downloads desc",
		"/tv/free?sort=titleSorter%20desc":     "downloads desc",
		"/tv/free?src=ocw&q=algebra&sort=year": "year desc",
	} {
		n := len(o.sorts)
		if code, _ := getPage(t, h, target); code != 200 {
			t.Fatalf("%s: %d", target, code)
		}
		if len(o.sorts) != n+1 || o.sorts[n] != want {
			t.Errorf("%s: archive asked for %q, want %q", target, o.sorts[n:], want)
		}
	}
}

func TestFreeShowsListViewForPrelinger(t *testing.T) {
	h, _, p, _ := newFreeShowsHandler(t, true)
	p.films = []prelinger.Film{
		{ID: "HealthYo1953", Title: "Health: Your Posture", Year: "1953", Runtime: "10:20", Downloads: 5100},
		{ID: "Doctorin1946", Title: "Doctor in Industry", Year: "1946", Runtime: "18:47", Downloads: 900},
		{ID: "Undated0000", Title: "Undated Film"},
		{ID: "Watched1950", Title: "A Film In Hand", Year: "1950"},
	}
	lib := freeShowsLib(t, h, "prelinger")
	inLib, err := filmDestination(lib, p.films[0])
	if err != nil {
		t.Fatal(err)
	}
	scanned, err := filmDestination(lib, p.films[3])
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{inLib, scanned} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("film"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := filepath.EvalSymlinks(scanned)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.db.Exec("INSERT INTO tv_series_files(library_id, abs_path) VALUES(?, ?)", lib.ID, resolved)
	if err != nil {
		t.Fatal(err)
	}
	fileID, _ := res.LastInsertId()
	busy, err := filmDestination(lib, p.films[1])
	if err != nil {
		t.Fatal(err)
	}
	if !h.claimFreeAdd(busy) {
		t.Fatal("claim")
	}
	t.Cleanup(func() { h.releaseFreeAdd(busy) })

	code, body := getPage(t, h, "/tv/free?src=prelinger&view=list&sort=year&dir=asc")
	if code != 200 || !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid") {
		t.Fatalf("list view %d: table missing or grid shown", code)
	}
	heads := listHeads(t, body)
	for _, want := range []string{
		`<a href="/tv/free?dir=asc&amp;sort=title&amp;src=prelinger">Title</a>`,
		`aria-sort="ascending"><a href="/tv/free?dir=desc&amp;sort=year&amp;src=prelinger">Year`,
		`<th scope="col" class="num">Length</th>`, // not sortable
		`<a href="/tv/free?dir=desc&amp;sort=downloads&amp;src=prelinger">Downloads</a>`,
	} {
		if !strings.Contains(heads, want) {
			t.Errorf("header lacks %s", want)
		}
	}
	if n := strings.Count(heads, "<th "); n != 5 {
		t.Errorf("%d columns, want Title, Year, Length, Downloads and the action", n)
	}
	for _, want := range []string{
		`<tr data-free-card="HealthYo1953">`,
		`<td class="num">10:20</td>`,
		`<td class="num">5,100</td>`,
		"In library</span>",
		// Adding…, from the film being downloaded right now.
		`<span class="btn free-add" aria-disabled="true"><span class="free-spinner" aria-hidden="true"></span> Adding…</span>`,
		// Add, with book_catalog.js's hooks and a way back to this order.
		`<form method="post" action="/tv/free/film/add" data-free-add data-free-done="Watch">`,
		`<input type="hidden" name="id" value="Undated0000" />`,
		`<input type="hidden" name="back" value="/tv/free?dir=asc&amp;sort=year&amp;src=prelinger" />`,
		`<p class="form-error free-add-error" hidden></p>`,
		// Watch, and the title links to the player only for a scanned film.
		`<td class="free-list-title"><a href="/tv/player?file=` + strconv.FormatInt(fileID, 10) + `">A Film In Hand</a></td>`,
		`<td class="free-list-title">Undated Film</td>`,
		`<a class="btn free-add is-done" href="/tv/player?file=` + strconv.FormatInt(fileID, 10) + `">`,
		"Watch</a>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %s", want)
		}
	}
	if !regexp.MustCompile(`<tr data-free-card="Undated0000">\s*<td class="free-list-title">Undated Film</td>\s*<td class="num dim"></td>\s*<td class="num dim"></td>\s*<td class="num dim"></td>`).MatchString(body) {
		t.Error("an empty field isn't an empty dim cell")
	}
	if p.sorts[len(p.sorts)-1] != "year asc" {
		t.Errorf("archive asked for %q", p.sorts)
	}
	for target, want := range map[string]string{
		"/tv/free?src=prelinger&sort=title&dir=desc": "titleSorter desc",
		"/tv/free?src=prelinger&sort=downloads":      "downloads desc",
		"/tv/free?src=prelinger&sort=year":           "year desc",
		"/tv/free?src=prelinger":                     "downloads desc",
		"/tv/free?src=prelinger&sort=length":         "downloads desc", // a column, but not one that sorts
		"/tv/free?src=prelinger&sort=creator":        "downloads desc",
	} {
		n := len(p.sorts)
		if code, _ := getPage(t, h, target); code != 200 {
			t.Fatalf("%s: %d", target, code)
		}
		if len(p.sorts) != n+1 || p.sorts[n] != want {
			t.Errorf("%s: archive asked for %q, want %q", target, p.sorts[n:], want)
		}
	}
	// Cards stay the default and keep the same actions.
	_, body = getPage(t, h, "/tv/free?src=prelinger&view=cards")
	if strings.Contains(body, `<table class="free-list">`) || !strings.Contains(body, "band-albums-grid") || !strings.Contains(body, `name="id" value="Undated0000"`) {
		t.Fatal("?view=cards did not show the cards with their actions")
	}
}

var courseRow = regexp.MustCompile(`<td class="free-list-title"><a href="/tv/free/course\?id=([^&"]+)&amp;src=([a-z0-9]+)">`)

// listedCourses is the courses in the list, top to bottom.
func listedCourses(t *testing.T, body, src string) []opencourses.Course {
	t.Helper()
	var out []opencourses.Course
	for _, m := range courseRow.FindAllStringSubmatch(body, -1) {
		if m[2] != src {
			t.Fatalf("a %s row links to %s", src, m[2])
		}
		_, c, ok := opencourses.Find(src, m[1])
		if !ok {
			t.Fatalf("row %s isn't a %s course", m[1], src)
		}
		out = append(out, c)
	}
	return out
}

func TestFreeCourseListsSortAcrossAllCourses(t *testing.T) {
	h, o, _, _ := newFreeShowsHandler(t, true)
	for _, s := range opencourses.Sources {
		for _, tc := range []struct {
			query string
			// before reports whether a may not come after b.
			before func(a, b opencourses.Course) bool
		}{
			{"", func(a, b opencourses.Course) bool { return cmpText(a.Title, b.Title, false) > 0 }},
			{"&sort=title&dir=desc", func(a, b opencourses.Course) bool { return cmpText(a.Title, b.Title, true) > 0 }},
			{"&sort=lecturer", func(a, b opencourses.Course) bool { return cmpText(a.Lecturer, b.Lecturer, false) > 0 }},
			{"&sort=lectures", func(a, b opencourses.Course) bool { return len(a.Lectures) < len(b.Lectures) }},
			{"&sort=size", func(a, b opencourses.Course) bool { return a.Size() < b.Size() }},
			{"&sort=size&dir=asc", func(a, b opencourses.Course) bool { return a.Size() > b.Size() }},
		} {
			target := "/tv/free?view=list&src=" + s.Key + tc.query
			code, body := getPage(t, h, target)
			if code != 200 {
				t.Fatalf("%s: %d", target, code)
			}
			got := listedCourses(t, body, s.Key)
			if len(got) != len(s.Courses) {
				t.Fatalf("%s: %d rows, want all %d courses", target, len(got), len(s.Courses))
			}
			for i := 1; i < len(got); i++ {
				if tc.before(got[i-1], got[i]) {
					t.Errorf("%s: %s listed before %s", target, got[i-1].Key, got[i].Key)
				}
			}
		}
	}
	if len(o.searches) != 0 {
		t.Fatalf("a fixed list searched the archive: %v", o.searches)
	}
}

func TestFreeCourseListShowsLecturersAndActions(t *testing.T) {
	h, _, _, _ := newFreeShowsHandler(t, true)
	s, ok := opencourses.SourceByKey("stanford")
	if !ok {
		t.Fatal("no stanford source")
	}
	lib := freeShowsLib(t, h, "ocw")
	dir, err := catalogCourseDir(lib, s, s.Courses[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.setCourseState(courseStateKey("stanford", s.Courses[1].Key), func(a *courseAdd) { a.Running = true })

	code, body := getPage(t, h, "/tv/free?src=stanford&view=list")
	if code != 200 || !strings.Contains(body, `<table class="free-list">`) {
		t.Fatalf("list view %d", code)
	}
	heads := listHeads(t, body)
	for _, want := range []string{
		`aria-sort="ascending"><a href="/tv/free?dir=desc&amp;sort=title&amp;src=stanford">Course`,
		`<a href="/tv/free?dir=asc&amp;sort=lecturer&amp;src=stanford">Lecturer</a>`,
		`<a href="/tv/free?dir=desc&amp;sort=lectures&amp;src=stanford">Lectures</a>`,
		`<a href="/tv/free?dir=desc&amp;sort=size&amp;src=stanford">Size</a>`,
	} {
		if !strings.Contains(heads, want) {
			t.Errorf("header lacks %s", want)
		}
	}
	for _, name := range []string{"Mehran Sahami", "Julie Zelenski", "Jerry Cain", "Oussama Khatib", "Andrew Ng", "Brad Osgood", "Stephen Boyd"} {
		if !strings.Contains(body, "<td>"+name+"</td>") {
			t.Errorf("Stanford lecturer %s isn't listed", name)
		}
	}
	if strings.Contains(body, `<td class="dim"></td>`) {
		t.Error("a Stanford course has no lecturer")
	}
	c0, c1 := courseHref("stanford", s.Courses[0].Key), courseHref("stanford", s.Courses[1].Key)
	esc := func(s string) string { return strings.ReplaceAll(s, "&", "&amp;") }
	for _, want := range []string{
		`<td class="num">` + strconv.Itoa(len(s.Courses[0].Lectures)) + `</td>`,
		`<td class="num">` + humanBytes(s.Courses[0].Size()) + `</td>`,
		`<a class="btn free-add is-done" href="` + esc(c0) + `">`,
		`<a class="btn free-add" href="` + esc(c1) + `"><span class="free-spinner" aria-hidden="true"></span> Adding…</a>`,
		`<a class="btn free-add" href="` + esc(courseHref("stanford", s.Courses[2].Key)) + `">Open</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %s", want)
		}
	}
	_, body = getPage(t, h, "/tv/free?src=stanford&view=cards")
	if strings.Contains(body, `<table class="free-list">`) || !strings.Contains(body, "band-albums-grid") {
		t.Fatal("?view=cards did not show the cards")
	}
}
