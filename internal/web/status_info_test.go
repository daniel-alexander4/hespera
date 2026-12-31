package web

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// Clicking a pill opens its popup: every pill group names the popup's URL,
// and GET /tv/status says what the pills mean and the facts behind them.
func TestPillPopup(t *testing.T) {
	h := newScheduleHandler(t)
	s := func(n int, d string) string {
		return `{"season_number":` + string(rune('0'+n)) + `,"air_date":"` + d + `"}`
	}
	// Season 1 aired, episode 2 isn't here. Season 2 finished Dec 9 (New,
	// Missing). Season 3 premieres later.
	seedShow(t, h.db, "980", `{"name":"Gap Show","status":"Canceled","seasons":[`+
		s(1, "2020-01-01")+`,`+s(2, "2026-12-01")+`,`+s(3, "2027-03-06")+`,`+s(4, "2021-01-01")+`]}`,
		[2]int{1, 1}, [2]int{1, 3}, [2]int{4, 1})
	// Season 4 is all here: nothing to act on, so the show's popup leaves it out.
	seedCache(t, h.db, "show:980:season:4", `{"episodes":[{"episode_number":1,"air_date":"2021-01-01"}]}`, daysAgo(1))
	seedCache(t, h.db, "show:980:season:1", `{"episodes":[{"episode_number":1,"air_date":"2020-01-01"},{"episode_number":2,"air_date":"2020-01-08"},{"episode_number":3,"air_date":"2020-01-15"}]}`, daysAgo(1))
	seedCache(t, h.db, "show:980:season:2", `{"episodes":[{"episode_number":1,"air_date":"2026-12-01"},{"episode_number":2,"air_date":"2026-12-09"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(t.Context(), "980"); err != nil {
		t.Fatal(err)
	}

	// Where the popups are named.
	_, page := getBody(t, h, "/tv/series/980")
	if !strings.Contains(page, `<button type="button" class="status-pills status-pills-button" data-pill-info="/tv/status?series=980"`) {
		t.Errorf("the show header's pills are not a button opening the show's popup")
	}
	if !strings.Contains(page, `data-pill-info="/tv/status?series=980&amp;season=2"`) {
		t.Errorf("season 2's card names no popup")
	}
	if _, season := getBody(t, h, "/tv/season/?series=980&season=1"); !strings.Contains(season, `data-pill-info="/tv/status?series=980&amp;season=1"`) {
		t.Errorf("the season page's episode rows name no popup")
	}
	if _, grid := getBody(t, h, "/tv?grid=1"); !strings.Contains(grid, `data-pill-info="/tv/status?series=980"`) {
		t.Errorf("the grid card names no popup")
	}

	// The show's popup.
	_, show := getBody(t, h, "/tv/status?series=980")
	for _, want := range []string{
		"Gap Show",
		"TMDB says the show was canceled.",
		"Episodes that aired in the last 30 days aren&#39;t here.",
		"You have 3 of the 6 episodes that have aired.",
		`<a href="/tv/season/?series=980&amp;season=2">Season 2</a>`,
		"It finished in the last 30 days, and some of it isn&#39;t here.",
		"Premieres",
		"Air dates from TMDB, checked",
	} {
		if !strings.Contains(show, want) {
			t.Errorf("show popup lacks %q:\n%s", want, show)
		}
	}
	if strings.Contains(show, `season=4">`) {
		t.Errorf("season 4 has nothing to act on and is listed")
	}
	if !strings.Contains(show, `season=1">Season 1</a>`) {
		t.Errorf("season 1 (Partial) isn't listed — it needs something")
	}

	// A season's popup names what isn't here.
	_, one := getBody(t, h, "/tv/status?series=980&season=1")
	for _, want := range []string{"Gap Show — Season 1", "Partial", "You have 2 of the 3 episodes that have aired.", "Not here: E02."} {
		if !strings.Contains(one, want) {
			t.Errorf("season popup lacks %q:\n%s", want, one)
		}
	}

	// Refused: no such show, a bad id, a season TMDB doesn't list, not a GET.
	for _, u := range []string{"/tv/status?series=999", "/tv/status?series=x%27", "/tv/status?series=980&season=9"} {
		if code, _ := getBody(t, h, u); code != 404 {
			t.Errorf("%s: %d, want 404", u, code)
		}
	}
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest("POST", "/tv/status?series=980", nil))
	if rec.Code != 405 {
		t.Errorf("POST: %d", rec.Code)
	}
}

// A show missing many seasons names the newest maxSeasons and counts the rest.
func TestPillPopupCapsSeasons(t *testing.T) {
	h := newScheduleHandler(t)
	var seasons []string
	for n := 1; n <= maxSeasons+2; n++ {
		seasons = append(seasons, `{"season_number":`+strconv.Itoa(n)+`,"air_date":"20`+strconv.Itoa(10+n)+`-01-01"}`)
	}
	seedShow(t, h.db, "981", `{"name":"Long Show","status":"Ended","seasons":[`+strings.Join(seasons, ",")+`]}`)
	_, body := getBody(t, h, "/tv/status?series=981")
	if strings.Contains(body, `season=2">`) || !strings.Contains(body, `season=3">`) || !strings.Contains(body, `season=8">`) {
		t.Errorf("want seasons 3–8 named:\n%s", body)
	}
	if !strings.Contains(body, "2 earlier seasons need something too.") {
		t.Errorf("the earlier seasons aren't counted:\n%s", body)
	}
	if !strings.Contains(body, "For a season: None of the episodes") {
		t.Errorf("season Missing isn't explained apart from the show's:\n%s", body)
	}
}

// A Recently Released film's New pill opens a popup too: what New means for a
// film, when it came out, and why it is on the page.
func TestFilmPillPopup(t *testing.T) {
	h := newScheduleHandler(t)
	lib := seedLibrary(t, h.db, "Films", "movies", "")
	seedFilm(t, h.db, lib, 150)
	if _, err := h.db.Exec(`INSERT INTO releases (kind, owner_id, item_id, title, release_date, group_name)
VALUES ('movie', '150', 151, 'Part Two', '2026-12-01', 'The Part Collection'), ('episode', '9', 152, 'An episode', '2026-12-01', '')`); err != nil {
		t.Fatal(err)
	}
	if _, home := getBody(t, h, "/"); !strings.Contains(home, `data-pill-info="/movie/status?id=151"`) {
		t.Fatal("the film card's New pill names no popup")
	}
	code, body := getBody(t, h, "/movie/status?id=151")
	if code != 200 {
		t.Fatalf("popup = %d", code)
	}
	w := words(body)
	for _, want := range []string{"Part Two", "It came out in the last 180 days and isn't in your library.", "Released Dec 1.", "You have another film from The Part Collection."} {
		if !strings.Contains(w, want) {
			t.Errorf("popup lacks %q:\n%s", want, w)
		}
	}
	if strings.Contains(body, "<html") {
		t.Error("the popup is a whole page")
	}
	for _, q := range []string{"152", "999", "x", ""} {
		if code, _ := getBody(t, h, "/movie/status?id="+q); code != 404 {
			t.Errorf("id=%q = %d, want 404", q, code)
		}
	}
}
