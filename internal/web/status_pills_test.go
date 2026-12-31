package web

import (
	"context"
	"strings"
	"testing"

	"hespera/internal/tmdb"
)

func TestShowStatusPill(t *testing.T) {
	for status, want := range map[string]string{
		"Returning Series": "Returning",
		"Ended":            "Ended",
		"Canceled":         "Canceled",
		"Cancelled":        "Canceled",
		"In Production":    "Upcoming",
		"Planned":          "Upcoming",
		"Pilot":            "Upcoming",
		"":                 "",
		"Something new":    "",
	} {
		if got := showStatusPill(status).Label; got != want {
			t.Errorf("%q → %q, want %q", status, got, want)
		}
	}
}

func TestShowHavePill(t *testing.T) {
	ep := func(n int, d string) tmdb.TVEpisode { return tmdb.TVEpisode{EpisodeNumber: n, AirDate: d} }
	show := tmdb.TVShow{Seasons: []tmdb.TVSeason{
		{SeasonNumber: 0}, {SeasonNumber: 1, AirDate: "2020-01-01"}, {SeasonNumber: 2, AirDate: "2026-12-01"},
		{SeasonNumber: 3, AirDate: "2025-01-01"}, {SeasonNumber: 4, AirDate: "2027-03-01"}, {SeasonNumber: 5},
	}}
	lists := map[int]tmdb.TVSeason{
		0: {Episodes: []tmdb.TVEpisode{ep(1, "2020-01-01")}},
		1: {Episodes: []tmdb.TVEpisode{ep(1, "2020-01-01"), ep(2, "2020-01-08")}},
		2: {Episodes: []tmdb.TVEpisode{ep(1, "2026-12-01"), ep(2, "2026-12-09"), ep(3, "2026-12-30")}},
	}
	only := func(ns ...int) tmdb.TVShow {
		out := tmdb.TVShow{}
		for _, n := range ns {
			out.Seasons = append(out.Seasons, show.Seasons[n])
		}
		return out
	}
	all := map[int]map[int]bool{1: {1: true, 2: true}, 2: {1: true, 2: true}}
	cases := []struct {
		name  string
		show  tmdb.TVShow
		owned map[int]map[int]bool
		want  string
	}{
		{"everything aired is here (specials and later seasons don't count)", only(0, 1, 2, 4), all, "Complete"},
		{"an old episode missing", only(1, 2), map[int]map[int]bool{1: {1: true}, 2: {1: true, 2: true}}, "Missing"},
		{"a recent episode missing wins over an old one", only(1, 2), map[int]map[int]bool{1: {1: true}, 2: {1: true}}, "New"},
		{"an aired season with no list and nothing here", only(1, 3), all, "Missing"},
		{"an unlisted season partly here can't be told", only(1, 3), map[int]map[int]bool{1: {1: true, 2: true}, 3: {1: true}}, ""},
		{"an unlisted, undated season partly here can't be told", only(1, 5), map[int]map[int]bool{1: {1: true, 2: true}, 5: {1: true}}, ""},
		{"nothing has aired", only(4), nil, ""},
		{"an episode airing later doesn't count", only(2), map[int]map[int]bool{2: {1: true, 2: true}}, "Complete"},
	}
	for _, c := range cases {
		if got := showHavePill(factsFromCaches(c.show, lists, c.owned, testToday), testToday).Label; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The TV grid's cards carry the show's two pills, read from the saved status
// and the releases table.
func TestTVGridPills(t *testing.T) {
	h := newScheduleHandler(t)
	ctx := context.Background()
	s := func(n int, d string) string {
		return `{"season_number":` + string(rune('0'+n)) + `,"air_date":"` + d + `"}`
	}
	eps := `{"episodes":[{"episode_number":1,"air_date":"2020-01-01"},{"episode_number":2,"air_date":"2020-01-08"}]}`
	// 970 Ended, all here. 971 Canceled, an episode missing. 972 Returning, a
	// new episode out. 973 Returning, never swept (no releases rows) though all
	// of season 1 is here: it can't be told.
	seedShow(t, h.db, "970", `{"name":"A Whole","status":"Ended","seasons":[`+s(1, "2020-01-01")+`]}`, [2]int{1, 1}, [2]int{1, 2})
	seedShow(t, h.db, "971", `{"name":"B Gap","status":"Canceled","seasons":[`+s(1, "2020-01-01")+`]}`, [2]int{1, 1})
	seedShow(t, h.db, "972", `{"name":"C New","status":"Returning Series","seasons":[`+s(1, "2020-01-01")+`,`+s(2, "2026-12-09")+`]}`, [2]int{1, 1}, [2]int{1, 2})
	seedShow(t, h.db, "973", `{"name":"D Unswept","status":"Returning Series","seasons":[`+s(1, "2020-01-01")+`]}`, [2]int{1, 1})
	for _, id := range []string{"970", "971", "972"} {
		seedCache(t, h.db, "show:"+id+":season:1", eps, daysAgo(1))
	}
	seedCache(t, h.db, "show:972:season:2", `{"episodes":[{"episode_number":1,"air_date":"2026-12-09"}]}`, daysAgo(1))
	for _, id := range []string{"970", "971", "972"} {
		if err := h.rebuildShowReleases(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	_, body := getBody(t, h, "/tv?grid=1")
	want := map[string]string{
		"970": pillMarkup("Ended", "Complete"),
		"971": pillMarkup("Canceled", "Missing"),
		"972": pillMarkup("Returning", "New"),
		"973": pillMarkup("Returning"),
	}
	cards := strings.Split(body, `href="/tv/series/`)
	if len(cards) != 5 {
		t.Fatalf("want 4 cards, got %d:\n%s", len(cards)-1, body)
	}
	for _, c := range cards[1:] {
		id := c[:3]
		end := strings.Index(c, "</a>")
		card := c[:end]
		if !strings.Contains(card, want[id]) {
			t.Errorf("card %s lacks %s:\n%s", id, want[id], card)
		}
		if strings.Count(card, `class="status-pill `) > 2 {
			t.Errorf("card %s carries more than two pills", id)
		}
	}
	// The show's own page says the same as its card: the grid counts in SQL
	// from the releases table, the page in Go from the saved lists.
	for id, w := range want {
		if _, page := getBody(t, h, "/tv/series/"+id); !strings.Contains(page, w) {
			t.Errorf("show page %s disagrees with its card (%s)", id, w)
		}
	}
	// A multi-episode file covers both its episodes on the card too.
	seedShow(t, h.db, "974", `{"name":"E Double","status":"Ended","seasons":[`+s(1, "2020-01-01")+`]}`)
	if _, err := h.db.Exec(`INSERT INTO tv_series_files (library_id, abs_path, container) SELECT id, '/tv/974/e1e2.mkv', 'mkv' FROM libraries LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, provider, series_id, status, guessed_title, season_number, episode_numbers_csv)
SELECT id, 'tmdb', '974', 'matched', 'Show', 1, '1,2' FROM tv_series_files WHERE abs_path='/tv/974/e1e2.mkv'`); err != nil {
		t.Fatal(err)
	}
	seedCache(t, h.db, "show:974:season:1", eps, daysAgo(1))
	if err := h.rebuildShowReleases(ctx, "974"); err != nil {
		t.Fatal(err)
	}
	if _, body := getBody(t, h, "/tv?grid=1"); !strings.Contains(body, pillMarkup("Ended", "Complete")) ||
		strings.Count(body, pillMarkup("Ended", "Complete")) != 2 {
		t.Errorf("a two-episode file leaves the card Complete:\n%s", body)
	}
	// A recent episode that is here doesn't make the show New.
	seedShow(t, h.db, "975", `{"name":"F Kept up","status":"Returning Series","seasons":[`+s(1, "2026-12-09")+`]}`, [2]int{1, 1})
	seedCache(t, h.db, "show:975:season:1", `{"episodes":[{"episode_number":1,"air_date":"2026-12-09"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(ctx, "975"); err != nil {
		t.Fatal(err)
	}
	if _, body := getBody(t, h, "/tv?grid=1"); !strings.Contains(body, pillMarkup("Returning", "Complete")) {
		t.Errorf("a show whose new episode is here is Complete, not New:\n%s", body)
	}
	// A new copy of a show (TMDB read again) is parsed again; the same copy
	// is not.
	seedCache(t, h.db, "show:971", `{"name":"B Gap","status":"Returning Series","seasons":[`+s(1, "2020-01-01")+`]}`, daysAgo(2))
	if _, body := getBody(t, h, "/tv?grid=1"); !strings.Contains(body, pillMarkup("Returning", "Missing")) {
		t.Errorf("a re-read show keeps its old status:\n%s", body)
	}
	if _, err := h.db.Exec(`UPDATE tv_series_metadata_cache SET payload_json = replace(payload_json, 'Returning Series', 'Ended') WHERE entity_key='show:971'`); err != nil {
		t.Fatal(err)
	}
	if _, body := getBody(t, h, "/tv?grid=1"); !strings.Contains(body, pillMarkup("Returning", "Missing")) {
		t.Errorf("the same copy (same fetched_at) is parsed again rather than kept")
	}
	// The full page renders the same grid.
	if _, page := getBody(t, h, "/tv"); !strings.Contains(page, pillMarkup("Returning", "Missing")) {
		t.Error("the TV home's grid lacks the pills")
	}
}

// The Recently Added cards (the TV Recent tab, home) say what the show's card
// on the grid says; the Continue Watching ones, which lead to a season, carry
// no show pill.
func TestRecentlyAddedShowPills(t *testing.T) {
	h := newScheduleHandler(t)
	seedShow(t, h.db, "970", `{"name":"A Whole","status":"Ended","seasons":[{"season_number":1,"air_date":"2020-01-01"}]}`, [2]int{1, 1}, [2]int{1, 2})
	seedCache(t, h.db, "show:970:season:1", `{"episodes":[{"episode_number":1,"air_date":"2020-01-01"},{"episode_number":2,"air_date":"2020-01-08"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(context.Background(), "970"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO tv_playback_progress (file_id, position_seconds, duration_seconds, completed)
SELECT MIN(file_id), 60, 1000, 0 FROM tv_series_identities WHERE series_id='970'`); err != nil {
		t.Fatal(err)
	}
	want := pillMarkup("Ended", "Complete")
	for _, c := range []struct{ path, added string }{
		{"/tv", "Recently Added</h3>"}, {"/", "Recently Added Shows</h3>"},
	} {
		_, body := getBody(t, h, c.path)
		watching := strings.Index(body, "Continue Watching</h3>")
		added := strings.Index(body, c.added)
		if watching < 0 || added < watching {
			t.Fatalf("%s: rows at %d and %d", c.path, watching, added)
		}
		if strings.Contains(body[watching:added], "status-pill") {
			t.Errorf("%s: a Continue Watching card carries the show's pills", c.path)
		}
		row := body[added:]
		row = row[:strings.Index(row, "</a>")]
		if !strings.Contains(row, want) || !strings.Contains(row, `data-pill-info="/tv/status?series=970"`) {
			t.Errorf("%s: the Recently Added card lacks %s or its popup:\n%s", c.path, want, row)
		}
	}
	// Not looked up for them either.
	rows, err := h.recentTVSeries(context.Background(), ownLibraries, tvContinueWatchingQuery, 5)
	if err != nil || len(rows) != 1 || rows[0].Pills != nil {
		t.Errorf("Continue Watching rows = %+v, %v; want one without pills", rows, err)
	}
}
