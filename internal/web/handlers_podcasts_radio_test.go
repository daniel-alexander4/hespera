package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/iarchive"
	"hespera/internal/oldradio"
	"hespera/internal/podcast"
)

// fakeRadio stands in for archive.org. Lookup accepts only the ids in sets;
// Feed builds the show from items through the real oldradio.BuildFeed.
type fakeRadio struct {
	mu        sync.Mutex
	shows     []oldradio.Show
	total     int
	searchErr error
	sets      map[string]bool
	items     map[string]iarchive.Item
	gotQ      string
	gotOrder  string
	feeds     []string
}

func (f *fakeRadio) Search(_ context.Context, q, order string, n, page int) ([]oldradio.Show, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotQ, f.gotOrder = q, order
	return f.shows, f.total, f.searchErr
}

func (f *fakeRadio) Lookup(_ context.Context, id string) (oldradio.Show, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.sets[id] {
		return oldradio.Show{}, false, nil
	}
	return oldradio.Show{ID: id, Title: "Set " + id}, true, nil
}

func (f *fakeRadio) Feed(_ context.Context, id string) (*podcast.Feed, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.feeds = append(f.feeds, id)
	return oldradio.BuildFeed(id, f.items[id])
}

func (f *fakeRadio) feedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.feeds...)
}

// radioSet is n original MP3s listed in reverse, track-numbered 1..n, plus a
// derivative copy of each that must not become an episode.
func radioSet(n int) iarchive.Item {
	it := iarchive.Item{Title: "Escape - Single Episodes", Description: "<p>High adventure.</p>"}
	for i := n; i >= 1; i-- {
		name := fmt.Sprintf("Escape_47-07-%02d_ep%04d.mp3", i%28+1, i)
		it.Files = append(it.Files,
			iarchive.File{Name: name, Source: "original", Title: fmt.Sprintf("Episode %d", i), Track: fmt.Sprint(i), Length: "1785.68", Size: 1000},
			iarchive.File{Name: "x" + name, Source: "derivative", Original: name})
	}
	return it
}

// radioTestHandler renders the real (embedded) templates, with archive.org
// and every podcast host faked.
func radioTestHandler(t *testing.T, radio *fakeRadio) (*Handler, *fakeFetcher) {
	t.Helper()
	dir := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: openTestDB(t), Version: "9.9.9"})
	if err != nil {
		t.Fatal(err)
	}
	<-h.displayBootDone
	t.Cleanup(h.Shutdown)
	pf := &fakeFetcher{feed: sampleFeed()}
	h.podcasts = pf
	h.radioSrc = radio
	return h, pf
}

func radioFollow(t *testing.T, h *Handler, id string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"id": {id}, "back": {"/podcasts/radio?q=escape"}}
	req := httptest.NewRequest(http.MethodPost, "/podcasts/radio/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)
	return rr
}

func showIDFrom(t *testing.T, rr *httptest.ResponseRecorder) int64 {
	t.Helper()
	var id int64
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("follow = %d %s, want 303", rr.Code, rr.Body.String())
	}
	if _, err := fmt.Sscanf(rr.Header().Get("Location"), "/podcasts/show?id=%d", &id); err != nil {
		t.Fatalf("follow went to %q", rr.Header().Get("Location"))
	}
	return id
}

// Following The Lone Ranger's size of set stores every episode — not the 300
// a feed keeps — first broadcast first, and the show page lists them so.
func TestRadioFollowStoresEverySetEpisodeOldestFirst(t *testing.T) {
	radio := &fakeRadio{sets: map[string]bool{"OTRR_Big_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Big_Singles": radioSet(2221)}}
	h, pf := radioTestHandler(t, radio)
	id := showIDFrom(t, radioFollow(t, h, "OTRR_Big_Singles"))

	var n int
	var source, feedURL, author, link string
	h.db.QueryRow("SELECT COUNT(*) FROM podcast_episodes WHERE podcast_id=?", id).Scan(&n)
	h.db.QueryRow("SELECT source, feed_url, author, link FROM podcasts WHERE id=?", id).Scan(&source, &feedURL, &author, &link)
	if n != 2221 {
		t.Fatalf("%d episodes stored, want all 2221", n)
	}
	if source != "archive" || feedURL != "https://archive.org/details/OTRR_Big_Singles" ||
		author != oldradio.Author || link != "https://archive.org/details/OTRR_Big_Singles" {
		t.Fatalf("show row: source %q feed %q author %q link %q", source, feedURL, author, link)
	}
	eps, err := h.loadEpisodes(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if eps[0].Title != "Episode 1" || eps[1].Title != "Episode 2" || eps[2220].Title != "Episode 2221" {
		t.Fatalf("order: %q, %q … %q", eps[0].Title, eps[1].Title, eps[2220].Title)
	}
	if pf.gotURL != "" {
		t.Fatalf("a follow fetched %q as a feed", pf.gotURL)
	}

	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/podcasts/show?id=%d", id), nil))
	body := rr.Body.String()
	if rr.Code != 200 || strings.Count(body, `class="podcast-episode"`) != 2221 ||
		strings.Index(body, ">Episode 1<") > strings.Index(body, ">Episode 2<") ||
		!strings.Contains(body, "On the Internet Archive") {
		t.Fatalf("show page: %d, %d episodes", rr.Code, strings.Count(body, `class="podcast-episode"`))
	}

	// Following again re-reads it in place.
	if again := showIDFrom(t, radioFollow(t, h, "OTRR_Big_Singles")); again != id {
		t.Fatalf("second follow made show %d, want %d", again, id)
	}
}

// A feed still lists newest first and keeps its newest 300.
func TestRSSShowsKeepTheirCapAndOrder(t *testing.T) {
	h, pf := radioTestHandler(t, &fakeRadio{})
	feed := &podcast.Feed{Title: "Daily"}
	for i := 1; i <= podcastEpisodeCap+10; i++ {
		feed.Episodes = append(feed.Episodes, podcast.Episode{GUID: fmt.Sprint(i), Title: fmt.Sprintf("Day %d", i),
			AudioURL: "https://cdn.example.com/a.mp3", EpisodeNo: podcastEpisodeCap + 11 - i,
			Published: sampleDate(i)})
	}
	pf.feed = feed
	id, err := h.subscribeFeed(context.Background(), "https://example.com/daily.xml")
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := h.loadEpisodes(context.Background(), id)
	if len(eps) != podcastEpisodeCap || eps[0].Title != "Day 1" {
		t.Fatalf("%d episodes, first %q", len(eps), eps[0].Title)
	}
}

// A browser can't point a follow at an item outside the group's sets.
func TestRadioFollowRefusesAnItemOutsideTheFilter(t *testing.T) {
	radio := &fakeRadio{sets: map[string]bool{}, items: map[string]iarchive.Item{"some_item": radioSet(3)}}
	h, _ := radioTestHandler(t, radio)
	if rr := radioFollow(t, h, "some_item"); rr.Code != http.StatusNotFound {
		t.Fatalf("follow of a foreign item = %d, want 404", rr.Code)
	}
	var n int
	h.db.QueryRow("SELECT COUNT(*) FROM podcasts").Scan(&n)
	if n != 0 || len(radio.feedCalls()) != 0 {
		t.Fatalf("%d shows stored, %d sets read", n, len(radio.feedCalls()))
	}
}

// A set of ZIPs says so and stores nothing; the way back is only this page.
func TestRadioFollowOfASetWithNoEpisodes(t *testing.T) {
	radio := &fakeRadio{sets: map[string]bool{"OTRR_Zip_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Zip_Singles": {Files: []iarchive.File{{Name: "a.zip", Source: "original"}}}}}
	h, _ := radioTestHandler(t, radio)
	rr := radioFollow(t, h, "OTRR_Zip_Singles")
	loc := rr.Header().Get("Location")
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/podcasts/radio?q=escape&error=") ||
		!strings.Contains(loc, url.QueryEscape("no episodes")) {
		t.Fatalf("follow = %d to %q", rr.Code, loc)
	}
	var n int
	h.db.QueryRow("SELECT COUNT(*) FROM podcasts").Scan(&n)
	if n != 0 {
		t.Fatalf("%d shows stored", n)
	}
	for in, want := range map[string]string{
		"/podcasts/radio?page=2": "/podcasts/radio?page=2",
		"https://evil.example/":  "/podcasts/radio",
		"/podcasts/radiox":       "/podcasts/radio",
		"//evil.example/":        "/podcasts/radio",
		"/podcasts/radio?\r\nX:": "/podcasts/radio",
	} {
		if got := radioBack(in); got != want {
			t.Errorf("radioBack(%q) = %q, want %q", in, got, want)
		}
	}
}

// Refresh re-reads a radio show from the archive (its feed_url is a web page,
// and fetching it as a feed only ever failed), and a feed from its URL.
func TestRefreshReadsEachShowFromItsSource(t *testing.T) {
	radio := &fakeRadio{sets: map[string]bool{"OTRR_Escape_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Escape_Singles": radioSet(3)}}
	h, pf := radioTestHandler(t, radio)
	radioID := showIDFrom(t, radioFollow(t, h, "OTRR_Escape_Singles"))
	rssID, err := h.subscribeFeed(context.Background(), "https://example.com/feed.xml")
	if err != nil {
		t.Fatal(err)
	}
	pf.gotURL = ""
	radio.items["OTRR_Escape_Singles"] = radioSet(4) // a newly found episode

	refresh := func(id int64) {
		form := url.Values{"id": {fmt.Sprint(id)}}
		req := httptest.NewRequest(http.MethodPost, "/podcasts/refresh", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.Router().ServeHTTP(httptest.NewRecorder(), req)
		h.freeWG.Wait()
	}
	refresh(radioID)
	var lastErr string
	var n int
	h.db.QueryRow("SELECT last_error FROM podcasts WHERE id=?", radioID).Scan(&lastErr)
	h.db.QueryRow("SELECT COUNT(*) FROM podcast_episodes WHERE podcast_id=?", radioID).Scan(&n)
	if lastErr != "" || n != 4 || pf.gotURL != "" {
		t.Fatalf("radio refresh: last_error %q, %d episodes, feed fetched %q", lastErr, n, pf.gotURL)
	}
	if calls := radio.feedCalls(); len(calls) != 2 || calls[1] != "OTRR_Escape_Singles" {
		t.Fatalf("set reads = %v", calls)
	}

	refresh(rssID)
	if pf.gotURL != "https://example.com/feed.xml" || len(radio.feedCalls()) != 2 {
		t.Fatalf("feed refresh fetched %q, set reads %v", pf.gotURL, radio.feedCalls())
	}

	// A show followed before the source column existed is a feed.
	res, err := h.db.Exec("INSERT INTO podcasts (feed_url, title) VALUES ('https://example.com/old.xml', 'Old')")
	if err != nil {
		t.Fatal(err)
	}
	oldID, _ := res.LastInsertId()
	pf.gotURL = ""
	refresh(oldID)
	if pf.gotURL != "https://example.com/old.xml" {
		t.Fatalf("an old show's refresh fetched %q", pf.gotURL)
	}
}

// The player steps through a radio show in broadcast order; a feed's
// episodes are not a queue and step nowhere.
func TestPlayerNeighboursWalkARadioShow(t *testing.T) {
	radio := &fakeRadio{sets: map[string]bool{"OTRR_Escape_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Escape_Singles": radioSet(3)}}
	h, _ := radioTestHandler(t, radio)
	id := showIDFrom(t, radioFollow(t, h, "OTRR_Escape_Singles"))
	eps, _ := h.loadEpisodes(context.Background(), id)
	attrs := regexp.MustCompile(`data-prev-file="(\d+)"\s+data-next-file="(\d+)"`)
	player := func(ep int64) (string, string) {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/podcast/player?file=%d", ep), nil))
		m := attrs.FindStringSubmatch(rr.Body.String())
		if rr.Code != 200 || m == nil {
			t.Fatalf("player %d: %d, no prev/next", ep, rr.Code)
		}
		return m[1], m[2]
	}
	s := func(id int64) string { return fmt.Sprint(id) }
	for i, want := range [][2]string{{"0", s(eps[1].ID)}, {s(eps[0].ID), s(eps[2].ID)}, {s(eps[1].ID), "0"}} {
		if p, n := player(eps[i].ID); p != want[0] || n != want[1] {
			t.Errorf("episode %d: prev %s next %s, want %v", i+1, p, n, want)
		}
	}

	// Numbered, as many feeds' episodes are: still no queue.
	pf := h.podcasts.(*fakeFetcher)
	pf.feed = sampleFeed()
	pf.feed.Episodes[0].EpisodeNo, pf.feed.Episodes[1].EpisodeNo = 1, 2
	rssID, _ := h.subscribeFeed(context.Background(), "https://example.com/feed.xml")
	rss, _ := h.loadEpisodes(context.Background(), rssID)
	if p, n := player(rss[0].ID); p != "0" || n != "0" {
		t.Errorf("a feed episode stepped to %s / %s", p, n)
	}
}

// The page lists the sets the archive returns, marks the ones followed, and
// says so when the archive doesn't answer.
func TestRadioPage(t *testing.T) {
	radio := &fakeRadio{total: 2, shows: []oldradio.Show{
		{ID: "OTRR_Escape_Singles", Title: "Escape", Downloads: 12345},
		{ID: "OTRR_Dragnet_Singles", Title: "Dragnet", Downloads: 99},
	}, sets: map[string]bool{"OTRR_Escape_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Escape_Singles": radioSet(2)}}
	h, _ := radioTestHandler(t, radio)
	id := showIDFrom(t, radioFollow(t, h, "OTRR_Escape_Singles"))

	get := func(path string) string {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != 200 {
			t.Fatalf("GET %s = %d", path, rr.Code)
		}
		return rr.Body.String()
	}
	body := get("/podcasts/radio?q=escape+drag&view=list&sort=title")
	if radio.gotQ != "escape drag" || radio.gotOrder != "titleSorter asc" {
		t.Fatalf("searched %q ordered %q", radio.gotQ, radio.gotOrder)
	}
	if !strings.Contains(body, fmt.Sprintf(`href="/podcasts/show?id=%d"`, id)) || !strings.Contains(body, "12,345") ||
		!strings.Contains(body, `name="id" value="OTRR_Dragnet_Singles"`) || strings.Contains(body, `name="id" value="OTRR_Escape_Singles"`) {
		t.Fatalf("list view:\n%s", body)
	}
	if cards := get("/podcasts/radio?view=cards"); !strings.Contains(cards, `src="https://archive.org/services/img/OTRR_Dragnet_Singles"`) {
		t.Fatal("cards view has no cover")
	}
	// Podcasts is the household's own and never links to it: old-time radio
	// is reached from Free Resources.
	if strings.Contains(get("/podcasts"), `href="/podcasts/radio"`) {
		t.Fatal("Podcasts links to old-time radio")
	}
	// It is an Free Resources collection: a tile on the hub, and the Open
	// Media tab bar on its page with itself active. (The hub test finds
	// free tabs by their /setup route, and this one has none.)
	if !strings.Contains(get("/free"), `<a href="/free/radio" class="card">`) {
		t.Fatal("/free has no Old-time radio tile")
	}
	page := get("/podcasts/radio")
	if !strings.Contains(page, `<a class="subtab active" href="/free/radio" aria-current="page">Old-time radio</a>`) {
		t.Fatal("the page's Free Resources tab bar doesn't mark it")
	}
	// Its own row: Following (the collection's home) and Browse (this page).
	if !strings.Contains(page, `<a class="subtab" href="/free/radio">Following</a>`) ||
		!strings.Contains(page, `<a class="subtab active" href="/podcasts/radio" aria-current="page">Browse</a>`) {
		t.Fatal("the page's Following / Browse row is missing or doesn't mark Browse")
	}

	radio.shows, radio.searchErr = nil, fmt.Errorf("down")
	if !strings.Contains(get("/podcasts/radio"), "The Internet Archive didn&#39;t answer") {
		t.Fatal("a failed search wasn't reported")
	}
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/podcasts/radio/x", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("/podcasts/radio/x = %d", rr.Code)
	}
}

// sampleDate is i days before 2026: Day 1 is the newest.
func sampleDate(i int) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -i)
}
