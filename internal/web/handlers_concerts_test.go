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

	"hespera/internal/concerts"
	"hespera/internal/iarchive"
	"hespera/internal/podcast"
)

// fakeConcerts stands in for archive.org. Lookup accepts only the ids in
// items; Feed builds the show through the real concerts.BuildFeed.
type fakeConcerts struct {
	mu        sync.Mutex
	shows     []concerts.Show
	total     int
	searchErr error
	items     map[string]iarchive.Item
	gotQ      string
	gotOrder  string
	feeds     []string
}

func (f *fakeConcerts) Search(_ context.Context, q, order string, n, page int) ([]concerts.Show, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotQ, f.gotOrder = q, order
	return f.shows, f.total, f.searchErr
}

func (f *fakeConcerts) Lookup(_ context.Context, id string) (concerts.Show, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.items[id]; !ok {
		return concerts.Show{}, false, nil
	}
	return concerts.Show{ID: id, Title: "Concert " + id}, true, nil
}

func (f *fakeConcerts) Feed(_ context.Context, id string) (*podcast.Feed, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.feeds = append(f.feeds, id)
	return concerts.BuildFeed(id, f.items[id])
}

// concertItem is a recording of n tracks listed in reverse: the Shorten
// originals and the archive's VBR MP3 of each, track-numbered 1..n.
func concertItem(n int) iarchive.Item {
	it := iarchive.Item{Title: "The Band Live at The Hall on 1977-05-08", Creator: "The Band", Date: "1977-05-08",
		Description: "<p>Set 1: …</p>"}
	for i := n; i >= 1; i-- {
		base := fmt.Sprintf("tb77-05-08d1t%03d", i)
		it.Files = append(it.Files,
			iarchive.File{Name: base + ".shn", Format: "Shorten", Source: "original", Track: fmt.Sprint(i)},
			iarchive.File{Name: base + ".mp3", Format: "VBR MP3", Source: "derivative", Original: base + ".shn",
				Title: fmt.Sprintf("Song %d", i), Track: fmt.Sprint(i), Length: "05:00", Size: 1000})
	}
	return it
}

func concertsTestHandler(t *testing.T, c *fakeConcerts, radio *fakeRadio) (*Handler, *fakeFetcher) {
	t.Helper()
	h, pf := radioTestHandler(t, radio)
	h.concertSrc = c
	return h, pf
}

func concertFollow(t *testing.T, h *Handler, id string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"id": {id}, "back": {"/podcasts/concerts?q=band"}}
	req := httptest.NewRequest(http.MethodPost, "/podcasts/concerts/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, req)
	return rr
}

func concertGet(t *testing.T, h *Handler, path string) string {
	t.Helper()
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	if rr.Code != 200 {
		t.Fatalf("GET %s = %d", path, rr.Code)
	}
	return rr.Body.String()
}

// Following a concert stores it as a show of its own source with the band as
// its author and every track — more than the 300 a feed keeps — in set order, every one dated the night it was
// played; the show page lists them so, and the player steps through them.
func TestConcertFollowStoresTheSetInOrder(t *testing.T) {
	c := &fakeConcerts{items: map[string]iarchive.Item{"tb1977-05-08": concertItem(320)}}
	h, _ := concertsTestHandler(t, c, &fakeRadio{})
	id := showIDFrom(t, concertFollow(t, h, "tb1977-05-08"))

	var source, author, link string
	h.db.QueryRow("SELECT source, author, link FROM podcasts WHERE id=?", id).Scan(&source, &author, &link)
	if source != podcastSourceConcert || author != "The Band" || link != "https://archive.org/details/tb1977-05-08" {
		t.Fatalf("show source %q author %q link %q", source, author, link)
	}
	eps, err := h.loadEpisodes(context.Background(), id)
	if err != nil || len(eps) != 320 {
		t.Fatalf("%d episodes, %v", len(eps), err)
	}
	for i, e := range eps {
		if e.Title != fmt.Sprintf("Song %d", i+1) {
			t.Fatalf("episode %d is %q: not set order", i+1, e.Title)
		}
	}
	var published string
	h.db.QueryRow("SELECT published_at FROM podcast_episodes WHERE podcast_id=? LIMIT 1", id).Scan(&published)
	if !strings.HasPrefix(published, "1977-05-08") {
		t.Fatalf("published_at = %q, want the night of the show", published)
	}

	attrs := regexp.MustCompile(`data-prev-file="(\d+)"\s+data-next-file="(\d+)"`)
	m := attrs.FindStringSubmatch(concertGet(t, h, fmt.Sprintf("/podcast/player?file=%d", eps[1].ID)))
	if m == nil || m[1] != fmt.Sprint(eps[0].ID) || m[2] != fmt.Sprint(eps[2].ID) {
		t.Fatalf("player neighbours = %v, want %d / %d", m, eps[0].ID, eps[2].ID)
	}

	// Following it again re-reads it in place.
	if again := showIDFrom(t, concertFollow(t, h, "tb1977-05-08")); again != id {
		t.Fatalf("second follow made show %d, want %d", again, id)
	}
}

// Only the Live Music Archive's recordings can be followed.
func TestConcertFollowRefusesAnItemOutsideTheArchive(t *testing.T) {
	c := &fakeConcerts{items: map[string]iarchive.Item{}}
	h, _ := concertsTestHandler(t, c, &fakeRadio{})
	if rr := concertFollow(t, h, "some_item"); rr.Code != http.StatusNotFound {
		t.Fatalf("follow = %d, want 404", rr.Code)
	}
	var n int
	h.db.QueryRow("SELECT COUNT(*) FROM podcasts").Scan(&n)
	if n != 0 || len(c.feeds) != 0 {
		t.Fatalf("%d shows stored, %d items read", n, len(c.feeds))
	}
}

// A recording with nothing playable goes back to the page with the reason.
func TestConcertFollowWithNoTracks(t *testing.T) {
	c := &fakeConcerts{items: map[string]iarchive.Item{"flac_only": {Title: "x", Files: []iarchive.File{{Name: "a.flac", Format: "Flac", Source: "original"}}}}}
	h, _ := concertsTestHandler(t, c, &fakeRadio{})
	rr := concertFollow(t, h, "flac_only")
	if loc := rr.Header().Get("Location"); rr.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/podcasts/concerts?q=band&error=") ||
		!strings.Contains(loc, url.QueryEscape("no tracks Hespera can play")) {
		t.Fatalf("follow = %d to %q", rr.Code, loc)
	}
}

// A concert is listed on its Free Resources page only: never on Podcasts, never
// on old-time radio's page, and a radio show never on the concerts page.
func TestConcertsListOnlyOnTheirOwnPage(t *testing.T) {
	c := &fakeConcerts{items: map[string]iarchive.Item{"tb1977-05-08": concertItem(2)}}
	radio := &fakeRadio{sets: map[string]bool{"OTRR_Escape_Singles": true},
		items: map[string]iarchive.Item{"OTRR_Escape_Singles": radioSet(2)}}
	h, _ := concertsTestHandler(t, c, radio)
	showIDFrom(t, concertFollow(t, h, "tb1977-05-08"))
	showIDFrom(t, radioFollow(t, h, "OTRR_Escape_Singles"))
	if _, err := h.subscribeFeed(context.Background(), "https://example.com/feed.xml"); err != nil {
		t.Fatal(err)
	}
	concertTitle := "The Band Live at The Hall on 1977-05-08"
	pods := concertGet(t, h, "/podcasts")
	if strings.Contains(pods, concertTitle) || strings.Contains(pods, "Escape") {
		t.Fatal("Podcasts lists a concert or a radio show")
	}
	page := concertGet(t, h, "/free/concerts")
	if !strings.Contains(page, concertTitle) || strings.Contains(page, "Escape") {
		t.Fatal("the concerts page doesn't list the concert, or lists a radio show")
	}
	if strings.Contains(concertGet(t, h, "/free/radio"), concertTitle) {
		t.Fatal("old-time radio's page lists a concert")
	}
}

// Refresh re-reads a concert from the archive through its own client.
func TestRefreshReadsAConcertFromTheArchive(t *testing.T) {
	c := &fakeConcerts{items: map[string]iarchive.Item{"tb1977-05-08": concertItem(2)}}
	radio := &fakeRadio{}
	h, pf := concertsTestHandler(t, c, radio)
	id := showIDFrom(t, concertFollow(t, h, "tb1977-05-08"))
	pf.gotURL = ""
	c.items["tb1977-05-08"] = concertItem(3)
	form := url.Values{"id": {fmt.Sprint(id)}}
	req := httptest.NewRequest(http.MethodPost, "/podcasts/refresh", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Router().ServeHTTP(httptest.NewRecorder(), req)
	h.freeWG.Wait()
	var lastErr string
	var n int
	h.db.QueryRow("SELECT last_error FROM podcasts WHERE id=?", id).Scan(&lastErr)
	h.db.QueryRow("SELECT COUNT(*) FROM podcast_episodes WHERE podcast_id=?", id).Scan(&n)
	if lastErr != "" || n != 3 || pf.gotURL != "" || len(radio.feedCalls()) != 0 {
		t.Fatalf("refresh: last_error %q, %d tracks, feed fetched %q, radio reads %v", lastErr, n, pf.gotURL, radio.feedCalls())
	}
}

// The page lists what the archive returns, marks what is followed, sits in
// Free Resources, and says so when the archive doesn't answer.
func TestConcertsPage(t *testing.T) {
	c := &fakeConcerts{total: 2, shows: []concerts.Show{
		{ID: "tb1977-05-08", Title: "The Band Live at The Hall on 1977-05-08", Band: "The Band", Year: "1977", Downloads: 12345},
		{ID: "ob1999-01-01", Title: "Other Band Live", Band: "Other Band", Year: "1999", Downloads: 99},
	}, items: map[string]iarchive.Item{"tb1977-05-08": concertItem(2)}}
	h, _ := concertsTestHandler(t, c, &fakeRadio{})
	id := showIDFrom(t, concertFollow(t, h, "tb1977-05-08"))

	body := concertGet(t, h, "/podcasts/concerts?q=band+1977&view=list&sort=creator")
	if c.gotQ != "band 1977" || c.gotOrder != "creatorSorter asc" {
		t.Fatalf("searched %q ordered %q", c.gotQ, c.gotOrder)
	}
	if !strings.Contains(body, fmt.Sprintf(`href="/podcasts/show?id=%d"`, id)) || !strings.Contains(body, "12,345") ||
		!strings.Contains(body, "<td>Other Band</td>") ||
		!strings.Contains(body, `name="id" value="ob1999-01-01"`) || strings.Contains(body, `name="id" value="tb1977-05-08"`) {
		t.Fatalf("list view:\n%s", body)
	}
	if cards := concertGet(t, h, "/podcasts/concerts?view=cards"); !strings.Contains(cards, `src="https://archive.org/services/img/ob1999-01-01"`) {
		t.Fatal("cards view has no cover")
	}
	if !strings.Contains(concertGet(t, h, "/free"), `<a href="/free/concerts" class="card">`) {
		t.Fatal("/free has no Concerts tile")
	}
	page := concertGet(t, h, "/podcasts/concerts")
	if !strings.Contains(page, `<a class="subtab active" href="/free/concerts" aria-current="page">Concerts</a>`) {
		t.Fatal("the page's Free Resources tab bar doesn't mark it")
	}
	if !strings.Contains(page, `<a class="subtab" href="/free/concerts">Following</a>`) ||
		!strings.Contains(page, `<a class="subtab active" href="/podcasts/concerts" aria-current="page">Browse</a>`) {
		t.Fatal("the page's Following / Browse row is missing or doesn't mark Browse")
	}
	home := concertGet(t, h, "/free/concerts")
	if !strings.Contains(home, `<a class="subtab active" href="/free/concerts" aria-current="page">Following</a>`) {
		t.Fatal("the concerts home doesn't mark Following")
	}

	c.shows, c.searchErr = nil, fmt.Errorf("down")
	if !strings.Contains(concertGet(t, h, "/podcasts/concerts"), "The Internet Archive didn&#39;t answer") {
		t.Fatal("a failed search isn't reported")
	}
}

func TestConcertsBack(t *testing.T) {
	for in, want := range map[string]string{
		"/podcasts/concerts?page=2": "/podcasts/concerts?page=2",
		"https://evil.example/":     "/podcasts/concerts",
		"/podcasts/concertsx":       "/podcasts/concerts",
		"//evil.example/":           "/podcasts/concerts",
		"/podcasts/concerts?\r\nX:": "/podcasts/concerts",
	} {
		if got := concertsBack(in); got != want {
			t.Errorf("concertsBack(%q) = %q, want %q", in, got, want)
		}
	}
}
