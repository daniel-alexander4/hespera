package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
	"hespera/internal/gutenberg"
)

// My books sorts in Go now (a series is grouped before it sorts), so the Go
// key must order exactly as the SQL key Free books still uses.
func TestTitleSortKeyMatchesTheSQLKey(t *testing.T) {
	_, db := newTestHandler(t)
	titles := []string{"zebra", "Zebra", "“Quoted”", "'Apostrophe", "apple", "Apple", "(Paren) b", "émile", "Émile",
		"Éclair", "the Hobbit", "The hobbit", "_under", "…Ellipsis", "10 Things", "2 Things", "Ärger", "aardvark", "Pepper&Carrot"}
	for i, title := range titles {
		if _, err := db.Exec("INSERT INTO libraries(name,type,root_path) SELECT 'B','books','/b' WHERE NOT EXISTS (SELECT 1 FROM libraries)"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(1,?,'epub',?)", fmt.Sprintf("/b/%d.epub", i), title); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query("SELECT title FROM books ORDER BY " + gutenberg.TitleSort("title") + ", id")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		want = append(want, s)
	}
	rows.Close()
	got := append([]string(nil), titles...)
	sort.SliceStable(got, func(i, j int) bool { return gutenberg.TitleSortKey(got[i]) < gutenberg.TitleSortKey(got[j]) })
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Go order differs from SQL:\n go: %q\nsql: %q", got, want)
	}
}

func TestGroupSeriesMakesOneCardPerFolderOfComics(t *testing.T) {
	rows := []bookListRow{
		{id: 1, libID: 1, title: "Red Nails", author: "Howard", path: "/b/Howard/Red Nails.epub", format: "epub"},
		{id: 2, libID: 1, title: "Episode 10", path: "/b/Comics/P&C/Episode 10.cbz", format: "cbz", thumb: "t2"},
		{id: 3, libID: 1, title: "Lone", path: "/b/Comics/Lone/Lone.cbz", format: "cbz"},
		{id: 4, libID: 1, title: "Episode 2", path: "/b/Comics/P&C/Episode 2.cbz", format: "cbz", thumb: "t4"},
		{id: 5, libID: 1, title: "Notes", path: "/b/Comics/P&C/Notes.epub", format: "epub"},
		{id: 6, libID: 1, title: "Episode 1", path: "/b/Comics/P&C/Episode 1.cbr", format: "cbr", thumb: "unavailable"},
		{id: 7, libID: 2, title: "Episode 1", path: "/b/Comics/P&C/Episode 1.cbz", format: "cbz"},
	}
	cards := groupSeries(rows)
	var got []string
	for _, c := range cards {
		got = append(got, fmt.Sprintf("%d:%s:%d:%s:%v", c.ID, c.Title, c.Episodes, c.Href, c.HasThumb))
	}
	want := []string{
		"1:Red Nails:0:/book/reader?id=1:false",
		"6:P&C:3:/book/series?id=6:false",       // at its first member's place, first episode's id and cover
		"3:Lone:0:/book/reader?id=3:false",      // one comic in a folder is just a book
		"5:Notes:0:/book/reader?id=5:false",     // an EPUB beside the comics stays a book
		"7:Episode 1:0:/book/reader?id=7:false", // the same folder in another library is not this series
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("cards:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The grid shows the series once, sorted by the folder's name, and pages by
// cards (not rows): 59 books + a 3-episode series is exactly one page of 60.
func TestBooksGridShowsASeriesAsOneCard(t *testing.T) {
	db := openTestDB(t)
	media := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: media}, DB: db})
	if err != nil {
		t.Fatalf("New (embedded templates): %v", err)
	}
	defer h.Shutdown()
	if _, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Books','books',?)", media); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < listPageSize-1; i++ {
		insertBook(t, db, filepath.Join(media, fmt.Sprintf("b%02d.epub", i)), "epub", fmt.Sprintf("Book %02d", i), "", 1)
	}
	dir := filepath.Join(media, "Comics", "Pepper&Carrot")
	var first int64
	for _, n := range []string{"Episode 10 - Summer", "Episode 1 - Flight", "Episode 2 - Rainbow"} {
		id := insertBook(t, db, filepath.Join(dir, n+".cbz"), "cbz", n, "", 3)
		if strings.HasPrefix(n, "Episode 1 ") {
			first = id
		}
	}
	rr := httptest.NewRecorder()
	h.booksHome(rr, httptest.NewRequest(http.MethodGet, "/books", nil))
	body := rr.Body.String()
	if n := strings.Count(body, "book-card--series"); n != 1 {
		t.Fatalf("one series card, got %d", n)
	}
	if !strings.Contains(body, `href="/book/series?id=`+strconv.FormatInt(first, 10)+`"`) || !strings.Contains(body, "3 episodes") {
		t.Fatal("the series card opens /book/series from episode 1 and counts its episodes")
	}
	if strings.Contains(body, "Episode 2 - Rainbow") {
		t.Fatal("episodes are not listed one by one")
	}
	if strings.Contains(body, "page=2") {
		t.Fatal("60 cards is one page — the grid must page by cards, not rows")
	}
	if strings.Index(body, "Book 58") > strings.Index(body, "Pepper&amp;Carrot") {
		t.Fatal("the series sorts by its folder's name, after the B titles")
	}
}

// Opening a series resumes it: nothing read → episode 1 from the top; the
// latest episode touched, at its page; a finished one hands on to the next.
func TestBookSeriesOpensWhereReadingLeftOff(t *testing.T) {
	h, db := newTestHandler(t)
	ep := map[int]int64{}
	for _, n := range []int{1, 2, 3} {
		ep[n] = insertBook(t, db, fmt.Sprintf("/b/Comics/S/Episode %d.cbz", n), "cbz", fmt.Sprintf("E%d", n), "", 3)
	}
	lone := insertBook(t, db, "/b/Comics/S/Notes.epub", "epub", "X", "", 1) // an EPUB in the series' folder
	open := func(id int64) string {
		rr := httptest.NewRecorder()
		h.bookSeries(rr, httptest.NewRequest(http.MethodGet, "/book/series?id="+strconv.FormatInt(id, 10), nil))
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("series %d = %d", id, rr.Code)
		}
		return rr.Header().Get("Location")
	}
	reader := func(id int64, q string) string { return "/book/reader?id=" + strconv.FormatInt(id, 10) + q }
	progress := func(id int64, done int, at string) {
		if _, err := db.Exec(`INSERT INTO book_reading_progress(book_id,spine_index,completed,updated_at) VALUES(?,1,?,?)
			ON CONFLICT(book_id) DO UPDATE SET completed=excluded.completed, updated_at=excluded.updated_at`, id, done, at); err != nil {
			t.Fatal(err)
		}
	}
	if got := open(ep[3]); got != reader(ep[1], "&begin=1") {
		t.Fatalf("nothing read: %s", got)
	}
	progress(ep[2], 0, "2026-01-01 10:00:00")
	if got := open(ep[1]); got != reader(ep[2], "") {
		t.Fatalf("an unfinished episode resumes at its page: %s", got)
	}
	progress(ep[1], 1, "2026-01-01 11:00:00")
	if got := open(ep[1]); got != reader(ep[2], "&begin=1") {
		t.Fatalf("the latest touch wins, and a finished episode hands on to the next: %s", got)
	}
	progress(ep[2], 0, "2026-01-01 11:00:00")
	if got := open(ep[1]); got != reader(ep[2], "") {
		t.Fatalf("a tie goes to the later episode (crossing writes both in one second): %s", got)
	}
	progress(ep[3], 1, "2026-01-01 12:00:00")
	if got := open(ep[1]); got != reader(ep[3], "") {
		t.Fatalf("the last episode finished stays on it: %s", got)
	}
	if got := open(lone); got != reader(lone, "") {
		t.Fatalf("a book that isn't a comic just opens: %s", got)
	}
}

// Home's Recently Added shows a series once, where its newest episode falls.
func TestRecentlyAddedBooksGroupsASeries(t *testing.T) {
	h, db := newTestHandler(t)
	a := insertBook(t, db, "/b/a.epub", "epub", "A", "", 1)
	var first int64
	for i := 1; i <= 4; i++ {
		id := insertBook(t, db, fmt.Sprintf("/b/Comics/S/Episode %d.cbz", i), "cbz", "E", "", 1)
		if i == 1 {
			first = id
		}
	}
	z := insertBook(t, db, "/b/z.epub", "epub", "Z", "", 1)
	if _, err := db.Exec("UPDATE books SET created_at = datetime('2026-01-01', '+' || id || ' minutes')"); err != nil {
		t.Fatal(err)
	}
	cards, err := h.loadBookRecentlyAdded(context.Background(), allLibraries, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || cards[0].ID != z || cards[1].ID != first || cards[1].Episodes != 4 {
		t.Fatalf("got %+v (want Z, then the series; A is past the limit — a=%d)", cards, a)
	}
}
