package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// A series is the comics in one folder, in the order a file manager lists
// them. Every trap here is a way a looser lookup would pull in a stranger.
func TestComicNeighborsOrderTheFolder(t *testing.T) {
	h, db := newTestHandler(t)
	dir := "/b/Comics/Pépé & Carrot"
	ep10 := insertBook(t, db, dir+"/Episode 10 - Summer.cbz", "cbz", "Ep 10", "", 3)
	ep2 := insertBook(t, db, dir+"/Episode 2 - Rainbow.cbz", "cbz", "Ep 2", "", 3)
	ep1 := insertBook(t, db, dir+"/Episode 1 - Flight.cbr", "cbr", "Ep 1", "", 3)
	insertBook(t, db, dir+"/Episode 3 - Notes.epub", "epub", "not a comic", "", 1)
	insertBook(t, db, dir+"/extras/Episode 4 - Sketches.cbz", "cbz", "a subfolder", "", 1)
	insertBook(t, db, "/b/Comics/Pépé & Carrot 2/Episode 5.cbz", "cbz", "a sibling whose name starts the same", "", 1)
	res, err := db.Exec("INSERT INTO libraries(name,type,root_path) VALUES('Other','books','/b2')")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := res.LastInsertId()
	if _, err := db.Exec("INSERT INTO books(library_id,abs_path,format,title) VALUES(?,?,'cbz','another library')", other, dir+"/Episode 6.cbz"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		id, prev, next int64
		pos            int
	}{
		{ep1, 0, ep2, 1},
		{ep2, ep1, ep10, 2},
		{ep10, ep2, 0, 3},
	}
	for _, c := range cases {
		b, err := h.loadBook(context.Background(), c.id)
		if err != nil {
			t.Fatal(err)
		}
		if p, want := h.comicNeighbors(context.Background(), b), (comicPlace{c.prev, c.next, c.pos, 3}); p != want {
			t.Fatalf("%s: place = %+v want %+v", b.title, p, want)
		}
	}
	alone := insertBook(t, db, "/b/Comics/One/Only.cbz", "cbz", "Only", "", 3)
	b, err := h.loadBook(context.Background(), alone)
	if err != nil {
		t.Fatal(err)
	}
	if p := h.comicNeighbors(context.Background(), b); p != (comicPlace{}) {
		t.Fatalf("a comic on its own is not a series: %+v", p)
	}
}

// The reader page hands the series to its script, and ?end=1 opens on the
// last page (Prev stepping back from the next episode).
func TestBookReaderCarriesTheSeries(t *testing.T) {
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
	dir := filepath.Join(media, "Comics", "Series")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, name := range []string{"Episode 1.cbz", "Episode 2.cbz", "Episode 10.cbz"} {
		p := filepath.Join(dir, name)
		writeTestCBZ(t, p)
		ids[name] = insertBook(t, db, p, "cbz", name, "", 2)
	}
	read := func(id int64, q string) string {
		req := httptest.NewRequest(http.MethodGet, "/book/reader?id="+strconv.FormatInt(id, 10)+q, nil)
		rr := httptest.NewRecorder()
		h.bookReader(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("reader %d = %d", id, rr.Code)
		}
		return rr.Body.String()
	}
	attr := func(name string, id int64) string { return name + `="` + strconv.FormatInt(id, 10) + `"` }

	body := read(ids["Episode 2.cbz"], "")
	if !strings.Contains(body, attr("data-prev-book", ids["Episode 1.cbz"])) || !strings.Contains(body, attr("data-next-book", ids["Episode 10.cbz"])) {
		t.Fatalf("episode 2 must know both neighbours: %s", body)
	}
	// The comic is named by its own title: a series can have gaps, so its place
	// in the folder is not its episode number.
	if want := `id="bookSeries">Episode 10.cbz · comic 3 of 3<`; !strings.Contains(read(ids["Episode 10.cbz"], ""), want) {
		t.Fatalf("the reader must say which comic this is (%s)", want)
	}
	lone := filepath.Join(media, "Lone.cbz")
	writeTestCBZ(t, lone)
	if body := read(insertBook(t, db, lone, "cbz", "Lone", "", 2), ""); strings.Contains(body, "bookSeries") {
		t.Fatal("a comic on its own shows no series line")
	}
	if body := read(ids["Episode 1.cbz"], ""); strings.Contains(body, "data-prev-book") {
		t.Fatal("the first episode has nothing before it")
	}
	if body := read(ids["Episode 10.cbz"], "&end=1"); !strings.Contains(body, `data-start-index="1"`) || strings.Contains(body, "data-next-book") {
		t.Fatalf("end=1 opens the last page, and the last episode has nothing after it: %s", body)
	}
}

// Opening a book from the grid goes straight into the reader.
func TestBookCardsOpenTheReader(t *testing.T) {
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
	id := insertBook(t, db, filepath.Join(media, "r.epub"), "epub", "Red Nails", "Howard", 1)
	rr := httptest.NewRecorder()
	h.booksHome(rr, httptest.NewRequest(http.MethodGet, "/books", nil))
	if want := `href="/book/reader?id=` + strconv.FormatInt(id, 10) + `"`; !strings.Contains(rr.Body.String(), want) {
		t.Fatalf("the card must open the reader (%s)", want)
	}
}
