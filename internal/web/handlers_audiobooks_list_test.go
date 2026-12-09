package web

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/librivox"
	"hespera/internal/opencourses"
)

// Free audiobooks' list view, against the real template: LibriVox's order
// goes to the archive's search, Open Yale's is sorted in Go.

// rowOf is the list row for data-free-card id, "" when there is none.
func rowOf(body, id string) string {
	i := strings.Index(body, `<tr data-free-card="`+id+`"`)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], "</tr>")
	if j < 0 {
		return ""
	}
	return body[i : i+j]
}

func TestFreeAudiobooksListViewSortsTheWholeSearch(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	fake.books = []librivox.Book{
		{ID: "art_of_war_librivox", Title: "The Art of War", Author: "Sun Tzu", Language: "eng", Runtime: "1:12:14", Year: "2009", Downloads: 4321},
		{ID: "faust_librivox", Title: "Faust", Author: "Goethe", Language: "ger", Runtime: "4:05:00", Downloads: 77},
		{ID: "odyssey_librivox", Title: "The Odyssey", Author: "Homer", Year: "2010", Downloads: 12},
	}
	// Faust is being added; The Odyssey is already in the library.
	lib, ok, err := h.findOpenLibrary(context.Background(), "audiobooks", "audiobooks")
	if err != nil || !ok {
		t.Fatal(lib, ok, err)
	}
	libs := []bookLibrary{lib}
	dst, _ := librivoxDestination(libs[0], fake.books[1])
	if !h.claimFreeAdd(dst) {
		t.Fatal("claim")
	}
	t.Cleanup(func() { h.releaseFreeAdd(dst) })
	have, _ := librivoxDestination(libs[0], fake.books[2])
	if err := os.MkdirAll(filepath.Dir(have), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(have, []byte("m4b"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(have)
	res, err := h.db.Exec("INSERT INTO audiobooks(library_id,abs_path,title) VALUES(?,?,?)", libs[0].ID, resolved, "The Odyssey")
	if err != nil {
		t.Fatal(err)
	}
	abID, _ := res.LastInsertId()

	code, body := getPage(t, h, "/audiobooks/free?view=list&sort=year")
	if code != 200 || !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid") {
		t.Fatalf("list view: %d, table missing or grid shown", code)
	}
	if len(fake.sorts) != 1 || fake.sorts[0] != iarchive.SortParam("year", true) {
		t.Fatalf("the archive was asked for order %q, want year high-to-low", fake.sorts)
	}
	for _, head := range []string{">Title</a>", ">Author</a>", ">Language</th>", ">Length</th>", ">Downloads</a>"} {
		if !strings.Contains(body, head) {
			t.Errorf("the header lacks %s", head)
		}
	}
	if !strings.Contains(body, `aria-sort="descending"><a href="/audiobooks/free?dir=asc&amp;sort=year">Recorded`) {
		t.Error("the Year heading isn't marked descending with a link to flip it")
	}
	war := rowOf(body, "art_of_war_librivox")
	for _, want := range []string{"The Art of War", "<td>Sun Tzu</td>", "English", "1h 12m", ">2009<", ">4,321<",
		`<form method="post" action="/audiobooks/free/add" data-free-add data-free-done="Listen">`,
		`name="back" value="/audiobooks/free?dir=desc&amp;sort=year"`, `<p class="form-error free-add-error" hidden>`} {
		if !strings.Contains(war, want) {
			t.Errorf("The Art of War's row lacks %q", want)
		}
	}
	faust := rowOf(body, "faust_librivox")
	if !strings.Contains(faust, "German") || !strings.Contains(faust, `<td class="num dim"></td>`) || !strings.Contains(faust, "Adding…") {
		t.Errorf("Faust's row: no language, no empty year cell, or no Adding…: %s", faust)
	}
	odyssey := rowOf(body, "odyssey_librivox")
	listen := `href="/audiobook/player?file=` + strconv.FormatInt(abID, 10) + `"`
	if !strings.Contains(odyssey, `<td class="dim"></td>`) || strings.Count(odyssey, listen) != 2 || !strings.Contains(odyssey, "Listen") {
		t.Errorf("The Odyssey's row: no empty language cell, or the title and Listen don't both link to the book: %s", odyssey)
	}

	// No ?sort= is today's order, most downloaded first, marked as such.
	_, body = getPage(t, h, "/audiobooks/free?view=list")
	if fake.sorts[1] != "downloads desc" {
		t.Fatalf("the default order is %q", fake.sorts[1])
	}
	if !strings.Contains(body, `aria-sort="descending"><a href="/audiobooks/free?dir=asc&amp;sort=downloads">Downloads`) {
		t.Error("the default doesn't mark Downloads as sorted high-to-low")
	}
	// A key that isn't one of the archive's sort columns never reaches it.
	for _, bad := range []string{"identifier", "language", "identifier+desc", "downloads%20desc"} {
		getPage(t, h, "/audiobooks/free?view=list&sort="+bad)
		if got := fake.sorts[len(fake.sorts)-1]; got != "downloads desc" {
			t.Errorf("sort=%q reached the archive as %q", bad, got)
		}
	}

	// The pager keeps the order and the search.
	fake.total = 500
	_, body = getPage(t, h, "/audiobooks/free?view=list&q=war&sort=title&page=2")
	if got := fake.sorts[len(fake.sorts)-1]; got != iarchive.SortParam("title", false) {
		t.Fatalf("page 2 asked for %q", got)
	}
	if !strings.Contains(body, `href="/audiobooks/free?dir=asc&amp;q=war&amp;sort=title&page=3"`) {
		t.Fatalf("the pager drops the order: %s", body)
	}
}

func TestYaleLecturesListViewSortsEveryCourse(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	course := func(id, title, lecturer string, seconds int, size int64) opencourses.AudioCourse {
		return opencourses.AudioCourse{ID: id, Title: title, Lecturer: lecturer, Seconds: seconds,
			Lectures: []opencourses.Lecture{{N: 1, Title: "One", File: "1.mp3", Size: size}, {N: 2, Title: "Two", File: "2.mp3", Size: size}}}
	}
	saved := opencourses.YaleAudio
	opencourses.YaleAudio = []opencourses.AudioCourse{
		course("oyc_Game_Theory", "Game Theory", "Ben Polak", 30000, 300<<20),
		course("oyc_Death", "Death", "Shelly Kagan", 90000, 100<<20),
		course("oyc_Milton", "Milton", "", 60000, 200<<20),
	}
	t.Cleanup(func() { opencourses.YaleAudio = saved })
	h.setCourseState(yaleAudioStateKey("oyc_Milton"), func(a *courseAdd) { *a = courseAdd{Running: true, Total: 2} })

	order := func(body string, ids ...string) bool {
		last := -1
		for _, id := range ids {
			i := strings.Index(body, `<tr data-free-card="`+id+`"`)
			if i < last {
				return false
			}
			last = i
		}
		return last >= 0
	}
	code, body := getPage(t, h, "/audiobooks/free?src=yale&view=list")
	if code != 200 || !strings.Contains(body, `<table class="free-list">`) || strings.Contains(body, "band-albums-grid") {
		t.Fatalf("list view: %d, table missing or grid shown", code)
	}
	for _, head := range []string{">Course", ">Lecturer</a>", ">Lectures</th>", ">Length</a>", ">Size</a>"} {
		if !strings.Contains(body, head) {
			t.Errorf("the header lacks %s", head)
		}
	}
	if !order(body, "oyc_Death", "oyc_Game_Theory", "oyc_Milton") {
		t.Error("the default isn't by title")
	}
	game := rowOf(body, "oyc_Game_Theory")
	for _, want := range []string{"<td>Ben Polak</td>", `<td class="num">2</td>`, "8h 20m", "600.0 MiB",
		`action="/audiobooks/free/yale/add"`, `name="back" value="/audiobooks/free?src=yale"`} {
		if !strings.Contains(game, want) {
			t.Errorf("Game Theory's row lacks %q", want)
		}
	}
	milton := rowOf(body, "oyc_Milton")
	if !strings.Contains(milton, `<td class="dim"></td>`) || !strings.Contains(milton, `data-free-pending="/audiobooks/free/yale/status?id=oyc_Milton"`) {
		t.Errorf("Milton's row: no empty lecturer cell or no pending add: %s", milton)
	}

	_, body = getPage(t, h, "/audiobooks/free?src=yale&view=list&sort=size")
	if !order(body, "oyc_Game_Theory", "oyc_Milton", "oyc_Death") {
		t.Error("size doesn't sort largest first")
	}
	if !strings.Contains(rowOf(body, "oyc_Death"), `name="back" value="/audiobooks/free?dir=desc&amp;sort=size&amp;src=yale"`) {
		t.Error("an Add doesn't come back to the sorted list")
	}
	_, body = getPage(t, h, "/audiobooks/free?src=yale&view=list&sort=length")
	if !order(body, "oyc_Game_Theory", "oyc_Milton", "oyc_Death") {
		t.Error("length doesn't sort shortest first")
	}
	_, body = getPage(t, h, "/audiobooks/free?src=yale&view=list&sort=lecturer&dir=desc")
	if !order(body, "oyc_Death", "oyc_Game_Theory", "oyc_Milton") {
		t.Error("lecturer desc isn't Shelly Kagan, Ben Polak, then the blank")
	}
	if len(fake.searches) != 0 {
		t.Fatalf("the Yale list searched the archive: %v", fake.searches)
	}
	// The cards keep the order too.
	_, body = getPage(t, h, "/audiobooks/free?src=yale&view=cards&sort=size")
	if strings.Contains(body, `<table class="free-list">`) || strings.Index(body, `data-free-card="oyc_Game_Theory"`) > strings.Index(body, `data-free-card="oyc_Death"`) {
		t.Error("the cards aren't shown, or aren't in the chosen order")
	}
}
