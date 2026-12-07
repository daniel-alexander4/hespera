package oldradio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"hespera/internal/iarchive"
)

// item reads a fixture: a real set's metadata (fetched 2026-12-07), cut down
// to a few episodes, decoded the way iarchive.Item decodes the live answer.
func item(t *testing.T, name string) iarchive.Item {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	c := iarchive.NewClientAt(srv.URL, "test")
	c.Transport(srv.Client().Transport)
	it, err := c.Item(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func names(files []iarchive.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name)
	}
	return out
}

// Boston Blackie's names run the episode number into the title
// ("…49-02-09" "213" "50000Dollars…"), so read as numbers they put episode
// 213 after 214. Its track numbers are right, and win.
func TestEpisodesFollowTrackNumbers(t *testing.T) {
	eps, by := Episodes(item(t, "boston_blackie.json").Files)
	if by != "track" {
		t.Fatalf("ordered by %s, want track", by)
	}
	got := names(eps)
	want := []string{
		"BostonBlackie49-01-19210ABoatInTheStreet.mp3",
		"BostonBlackie49-01-26211JohnFrawleyReadsThatHeIsDead.mp3",
		"BostonBlackie49-02-02212MurderInThePianoRoom.mp3",
		"BostonBlackie49-02-0921350000DollarsInBondsToBeDivided.mp3",
		"BostonBlackie49-02-16214FredPalmersDockRacket.mp3",
		"BostonBlackie49-02-23215ArchieGrantsClub77.mp3",
		"BostonBlackie49-03-02216FakeAccidentRacket.mp3",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Theater Five's files carry no track numbers; the name, read with its
// numbers as numbers, is broadcast order. Derivatives and the non-MP3
// original are not episodes.
func TestEpisodesFallBackToNamesAndKeepOnlyOriginalMP3s(t *testing.T) {
	it := item(t, "theater_five.json")
	eps, by := Episodes(it.Files)
	if by != "name" {
		t.Fatalf("ordered by %s, want name", by)
	}
	got := names(eps)
	if len(got) != 7 || got[0] != "Theater_Five_64-08-03_ep001_Hit_and_Run.mp3" ||
		got[4] != "Theater_Five_64-08-07_ep005_The_245000_Dollar_Smile.mp3" || got[6] != "Theater_Five_65-07-30_ep260_Joey.mp3" {
		t.Fatalf("episodes = %v", got)
	}
	for _, f := range eps {
		if f.Source != "original" || !strings.HasSuffix(f.Name, ".mp3") {
			t.Errorf("%s (%s) is not an original MP3", f.Name, f.Source)
		}
	}
	if len(it.Files) <= len(eps) {
		t.Fatalf("fixture has no file to drop: %d files", len(it.Files))
	}
}

// One repeated track number is enough to stop trusting them.
func TestEpisodesDropTracksWhenOneRepeats(t *testing.T) {
	files := []iarchive.File{
		{Name: "b_ep2.mp3", Source: "original", Track: "1"},
		{Name: "a_ep10.mp3", Source: "original", Track: "2"},
		{Name: "a_ep9.mp3", Source: "original", Track: "2"},
	}
	eps, by := Episodes(files)
	if by != "name" || strings.Join(names(eps), " ") != "a_ep9.mp3 a_ep10.mp3 b_ep2.mp3" {
		t.Fatalf("by %s: %v", by, names(eps))
	}
	files[2].Track = "3/3"
	eps, by = Episodes(files)
	if by != "track" || strings.Join(names(eps), " ") != "b_ep2.mp3 a_ep10.mp3 a_ep9.mp3" {
		t.Fatalf("by %s: %v", by, names(eps))
	}
	files[0].Track = ""
	if _, by = Episodes(files); by != "name" {
		t.Fatalf("a missing track still ordered by %s", by)
	}
}

func TestBuildFeed(t *testing.T) {
	f, by, err := BuildFeed("OTRR_Theater_Five_Singles", item(t, "theater_five.json"))
	if err != nil || by != "name" {
		t.Fatal(by, err)
	}
	if f.Title != "Theater Five" || f.Author != Author || f.Link != "https://archive.org/details/OTRR_Theater_Five_Singles" ||
		f.ImageURL != "https://archive.org/services/img/OTRR_Theater_Five_Singles" {
		t.Fatalf("feed = %+v", f)
	}
	if strings.Contains(f.Description, "<") || !strings.Contains(f.Description, "Theater Five") {
		t.Fatalf("description = %q", f.Description)
	}
	if len(f.Episodes) != 7 {
		t.Fatalf("%d episodes", len(f.Episodes))
	}
	e := f.Episodes[0]
	if e.GUID != "Theater_Five_64-08-03_ep001_Hit_and_Run.mp3" || e.Title != "Hit and Run" || e.EpisodeNo != 1 ||
		e.AudioURL != "https://archive.org/download/OTRR_Theater_Five_Singles/Theater_Five_64-08-03_ep001_Hit_and_Run.mp3" ||
		e.AudioType != "audio/mpeg" || e.Duration != 1210 || e.AudioBytes <= 0 ||
		!e.Published.Equal(time.Date(1964, 8, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("first episode = %+v", e)
	}
	if last := f.Episodes[6]; last.EpisodeNo != 7 || last.Title != "Joey" {
		t.Fatalf("last episode = %+v", last)
	}
	for _, e := range f.Episodes {
		if _, err := url.Parse(e.AudioURL); err != nil || e.AudioURL == "" {
			t.Errorf("%s: audio URL %q", e.GUID, e.AudioURL)
		}
	}

	if _, _, err := BuildFeed("x", iarchive.Item{Files: []iarchive.File{{Name: "set.zip", Source: "original"}}}); err != ErrNoEpisodes {
		t.Fatalf("a set of ZIPs built a show: %v", err)
	}
}

func TestBuildFeedKeepsEveryEpisodeUpToTheCap(t *testing.T) {
	var it iarchive.Item
	for i := 1; i <= MaxEpisodes+5; i++ {
		it.Files = append(it.Files, iarchive.File{Name: "ep" + strings.Repeat("0", 5) + itoa(i) + ".mp3", Source: "original", Track: itoa(i)})
	}
	f, _, err := BuildFeed("x", it)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Episodes) != MaxEpisodes || f.Episodes[2220].EpisodeNo != 2221 {
		t.Fatalf("%d episodes kept, want %d", len(f.Episodes), MaxEpisodes)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestAirDate(t *testing.T) {
	for name, want := range map[string]string{
		"Escape_47-07-07_-001-_Trees.mp3":                 "1947-07-07",
		"BostonBlackie49-02-0921350000DollarsInBonds.mp3": "1949-02-09",
		"TheLoneRanger42-01-231405CrystalCanyon.mp3":      "1942-01-23",
		"Ranger_Bill_50-10-02_epxxx_First_Snow.mp3":       "1950-10-02",
		"Whistler_49-xx-xx_ep300_Unknown.mp3":             "",
		"Show_50-02-30_Bad_Day.mp3":                       "",
		"Show 44-13-01 Bad Month.mp3":                     "",
		"X Minus One 55-04-24 (001) No Contact.mp3":       "1955-04-24",
		"LoneRanger_1938-01-31.mp3":                       "",
	} {
		got := ""
		if d := AirDate(name); !d.IsZero() {
			got = d.Format("2006-01-02")
		}
		if got != want {
			t.Errorf("AirDate(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestShowNameAndFeedURL(t *testing.T) {
	for in, want := range map[string]string{
		"Escape - Single Episodes":                                "Escape",
		"Lux Radio Theatre - Single Episodes - Season 12":         "Lux Radio Theatre - Season 12",
		"The Singles and Doubles Collection: Single Episodes A-C": "The Singles and Doubles Collection: Single Episodes A-C",
	} {
		if got := ShowName(in); got != want {
			t.Errorf("ShowName(%q) = %q, want %q", in, got, want)
		}
	}
	if id, ok := IDFromFeedURL(FeedURL("OTRR_Escape_Singles")); !ok || id != "OTRR_Escape_Singles" {
		t.Fatalf("round trip = %q %v", id, ok)
	}
	for _, u := range []string{"https://example.com/details/OTRR_Escape_Singles", "https://archive.org/details/a/b",
		"http://archive.org/details/OTRR_Escape_Singles", "https://feeds.example.com/rss", "OTRR_Escape_Singles"} {
		if id, ok := IDFromFeedURL(u); ok {
			t.Errorf("IDFromFeedURL(%q) = %q", u, id)
		}
	}
}

// The filter is the trust anchor: each clause keeps out something real.
func TestFilterNamesTheGroupsSingleEpisodeSets(t *testing.T) {
	for _, clause := range []string{"collection:(lumedwards)", "mediatype:(audio)",
		`creator:("Old Time Radio Researchers Group")`, "identifier:*ingle*"} {
		if !strings.Contains(Filter, clause) {
			t.Errorf("Filter lacks %s", clause)
		}
	}
}

// Lookup accepts only an id the filtered search returns.
func TestLookupRefusesAnItemOutsideTheFilter(t *testing.T) {
	var queries []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		queries = append(queries, q)
		docs := `[]`
		if strings.Contains(q, `identifier:"OTRR_Escape_Singles"`) && strings.HasPrefix(q, Filter) {
			docs = `[{"identifier":"OTRR_Escape_Singles","title":"Escape - Single Episodes","downloads":5}]`
		}
		w.Write([]byte(`{"response":{"numFound":1,"docs":` + docs + `}}`))
	}))
	defer srv.Close()
	ia := iarchive.NewClientAt(srv.URL, "test")
	ia.Transport(srv.Client().Transport)
	c := &Client{IA: ia}
	s, ok, err := c.Lookup(context.Background(), "OTRR_Escape_Singles")
	if err != nil || !ok || s.Title != "Escape" || s.Downloads != 5 {
		t.Fatalf("Lookup = %+v %v %v", s, ok, err)
	}
	if _, ok, _ := c.Lookup(context.Background(), "some_other_item"); ok {
		t.Fatal("an item outside the filter was accepted")
	}
	n := len(queries)
	if _, ok, _ := c.Lookup(context.Background(), `x" OR "y`); ok || len(queries) != n {
		t.Fatal("a malformed id was searched for")
	}
}

// A name with no date leaves the title tag to give one.
func TestAirDateFallsBackToTheTitle(t *testing.T) {
	f, _, err := BuildFeed("x", iarchive.Item{Files: []iarchive.File{
		{Name: "lr_ep0763.mp3", Source: "original", Title: "The Lone Ranger 37-12-17 (0763) The Osage Bank Robbery"},
		{Name: "Escape_47-07-07_x.mp3", Source: "original", Title: "Trees 99-99-99"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range f.Episodes {
		got[e.GUID] = e.Published.Format("2006-01-02")
	}
	if got["lr_ep0763.mp3"] != "1937-12-17" || got["Escape_47-07-07_x.mp3"] != "1947-07-07" {
		t.Fatalf("dates = %v", got)
	}
}
