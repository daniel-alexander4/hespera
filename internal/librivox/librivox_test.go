package librivox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

func names(fs []iarchive.File) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return strings.Join(out, " | ")
}

func TestPartsAreTheM4BFilesInReadingOrder(t *testing.T) {
	// Real names from archive.org (Dec 2026), shuffled, plus a Part10.
	files := []iarchive.File{
		{Name: "BountyPart2_32kb_librivox.m4b"},
		{Name: "BountyPart10_32kb_librivox.m4b"},
		{Name: "bounty_01_64kb.mp3"},
		{Name: "BountyPart1_32kb_librivox.m4b"},
		{Name: "Bounty_1104.jpg"},
	}
	parts, err := Parts(files)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(parts); got != "BountyPart1_32kb_librivox.m4b | BountyPart2_32kb_librivox.m4b | BountyPart10_32kb_librivox.m4b" {
		t.Fatalf("parts = %s", got)
	}
	// No "Part": the last number decides, not the name ("_9-15" < "_16-22").
	parts, _ = Parts([]iarchive.File{{Name: "NaturalHistory_16-22_librivox.m4b"}, {Name: "NaturalHistory_9-15_librivox.m4b"}})
	if got := names(parts); got != "NaturalHistory_9-15_librivox.m4b | NaturalHistory_16-22_librivox.m4b" {
		t.Fatalf("no-Part names = %s", got)
	}
	if _, err := Parts([]iarchive.File{{Name: "a.mp3"}, {Name: "sub/b.m4b"}}); err != ErrNoM4B {
		t.Fatalf("no m4b = %v", err)
	}
	many := make([]iarchive.File, MaxParts+1)
	for i := range many {
		many[i] = iarchive.File{Name: "p" + strings.Repeat("x", i) + ".m4b"}
	}
	if _, err := Parts(many); err == nil {
		t.Fatal("too many parts were accepted")
	}
}

func TestCoverFileSkipsThumbnailsAndPicksTheLargest(t *testing.T) {
	files := []iarchive.File{
		{Name: "__ia_thumb.jpg", Size: 900},
		{Name: "Pride_Prejudice_1104_thumb.jpg", Size: 800},
		{Name: "Pride_Prejudice_1104.jpg", Size: 500},
		{Name: "small.jpg", Size: 100},
		{Name: "spectrogram.png", Size: 9000},
		{Name: "huge.jpg", Size: MaxCoverBytes + 1},
	}
	if got := CoverFile(files); got != "Pride_Prejudice_1104.jpg" {
		t.Fatalf("cover = %q", got)
	}
	if got := CoverFile([]iarchive.File{{Name: "__ia_thumb.jpg"}}); got != "" {
		t.Fatalf("thumb-only cover = %q", got)
	}
}

func TestBookText(t *testing.T) {
	b := fromDoc(iarchive.Doc{ID: "x", Title: "Alice's Adventures in Wonderland, by Lewis Carroll", Creator: "Lewis Carroll", Language: "ger", Runtime: "2:58:51"})
	if b.Title != "Alice's Adventures in Wonderland" || b.Author != "Lewis Carroll" {
		t.Fatalf("book = %+v", b)
	}
	if b.RuntimeText() != "2h 58m" || b.LanguageName() != "German" {
		t.Fatalf("runtime %q language %q", b.RuntimeText(), b.LanguageName())
	}
	for rt, want := range map[string]string{"47:10": "47m", "0:05:00": "5m", "x": "", "1:2:3:4": ""} {
		if got := (Book{Runtime: rt}).RuntimeText(); got != want {
			t.Errorf("RuntimeText(%q) = %q, want %q", rt, got, want)
		}
	}
	if (Book{Language: "eng"}).LanguageName() != "" || (Book{Language: "xyz"}).LanguageName() != "xyz" {
		t.Fatal("language names")
	}
}

// The list view's order reaches the archive's sort[], and the year and
// download count the archive returns survive into the Book.
func TestSearchSortsTheWholeResultAndKeepsTheYear(t *testing.T) {
	var sorts [][]string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sorts = append(sorts, r.URL.Query()["sort[]"])
		w.Write([]byte(`{"response":{"numFound":1,"docs":[{"identifier":"faust_librivox","title":"Faust","creator":"Goethe","year":"2009","downloads":4321}]}}`))
	}))
	defer srv.Close()
	ia := iarchive.NewClientAt(srv.URL, "Hespera/test")
	ia.Transport(srv.Client().Transport)
	c := &Client{IA: ia}

	books, _, err := c.Search(context.Background(), "", iarchive.SortParam("year", false), 5, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sorts[0], "|"); got != "year asc|downloads desc" {
		t.Fatalf("sort[] = %q", got)
	}
	if len(books) != 1 || books[0].Year != "2009" || books[0].Downloads != 4321 {
		t.Fatalf("books = %+v", books)
	}
	if _, _, err := c.Search(context.Background(), "", "", 5, 1); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sorts[1], "|"); got != "downloads desc" {
		t.Fatalf("no order: sort[] = %q", got)
	}
}

func TestLanguageTextNamesEnglishToo(t *testing.T) {
	for code, want := range map[string]string{"eng": "English", " EN ": "English", "": "", "ger": "German", "xyz": "xyz"} {
		if got := (Book{Language: code}).LanguageText(); got != want {
			t.Errorf("LanguageText(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestFilterIsLibriVoxsOwnAudioUploads(t *testing.T) {
	// Each clause keeps out something real (Dec 2026): other people's bundles
	// in the collection, and LibriVox's own image items of covers.
	for _, clause := range []string{`collection:(librivoxaudio)`, `uploader:"info@librivox.org"`, `mediatype:(audio)`} {
		if !strings.Contains(Filter, clause) {
			t.Errorf("Filter lacks %s", clause)
		}
	}
}

func TestSearchAndLookupStayInsideLibriVoxUploads(t *testing.T) {
	var queries []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		queries = append(queries, q)
		if strings.Contains(q, `identifier:"art_of_war_librivox"`) {
			w.Write([]byte(`{"response":{"docs":[{"identifier":"art_of_war_librivox","title":"The Art of War","creator":"Sun Tzu"}]}}`))
			return
		}
		w.Write([]byte(`{"response":{"docs":[]}}`))
	}))
	defer srv.Close()
	ia := iarchive.NewClientAt(srv.URL, "Hespera/test")
	ia.Transport(srv.Client().Transport)
	c := &Client{IA: ia}

	if _, _, err := c.Search(context.Background(), `war" OR *`, "", 5, 1); err != nil {
		t.Fatal(err)
	}
	if want := "(title:(war) OR creator:(war)) AND (title:(or) OR creator:(or)) AND " + Filter; queries[0] != want {
		t.Fatalf("search q = %q", queries[0])
	}
	b, ok, err := c.Lookup(context.Background(), "art_of_war_librivox")
	if err != nil || !ok || b.Title != "The Art of War" {
		t.Fatalf("lookup = %+v %v %v", b, ok, err)
	}
	if !strings.HasPrefix(queries[1], Filter+" AND ") {
		t.Fatalf("lookup left the LibriVox filter: %q", queries[1])
	}
	if _, ok, _ := c.Lookup(context.Background(), "someone_elses_item"); ok {
		t.Fatal("an item the search didn't return was accepted")
	}
	n := len(queries)
	if _, ok, _ := c.Lookup(context.Background(), `x" OR "y`); ok || len(queries) != n {
		t.Fatal("a malformed identifier reached the search")
	}
}
