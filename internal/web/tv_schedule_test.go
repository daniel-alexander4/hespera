package web

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/tmdb"
)

// The fixed today is Wednesday 2026-12-16 (testToday).

func TestAirStateAndLabels(t *testing.T) {
	cases := []struct {
		date  string
		state airState
		label string
	}{
		{"2026-12-15", airAired, ""},
		{"2026-12-16", airUpcoming, "Airs today"},
		{"2026-12-17", airUpcoming, "Airs tomorrow"},
		{"2026-12-18", airUpcoming, "Airs Friday"},
		{"2026-12-22", airUpcoming, "Airs Tuesday"},
		{"2026-12-23", airUpcoming, "Airs Wed, Dec 23"},
		{"2027-03-06", airUpcoming, "Airs Mar 6, 2027"},
		{"", airUnscheduled, "Date not announced"},
		{"soon", airUnscheduled, "Date not announced"},
	}
	for _, c := range cases {
		if got := airStateOf(c.date, testToday); got != c.state {
			t.Errorf("airStateOf(%q) = %d, want %d", c.date, got, c.state)
		}
		if got := episodeAirLabel(c.date, testToday); got != c.label {
			t.Errorf("episodeAirLabel(%q) = %q, want %q", c.date, got, c.label)
		}
	}
}

func TestEpisodeAirStates(t *testing.T) {
	eps := map[int]tmdb.TVEpisode{
		1: {EpisodeNumber: 1, Name: "Had", AirDate: "2026-11-01"},
		2: {EpisodeNumber: 2, Name: "Gone", AirDate: "2026-12-09", Overview: "aired plot"},
		3: {EpisodeNumber: 3, Name: "Tonight", AirDate: "2026-12-16", Overview: "spoiler"},
		4: {EpisodeNumber: 4, Name: "Later", AirDate: "2027-01-20", Overview: "spoiler"},
		5: {EpisodeNumber: 5, Name: "Someday"},
	}
	rows := map[int]tvEpisodeRow{}
	for _, r := range missingEpisodes(eps, map[int]bool{1: true}, testToday) {
		rows[r.EpisodeNumber] = r
	}
	if r := rows[2]; r.AirLabel != "" || r.Overview != "aired plot" || r.AirDate == "" {
		t.Fatalf("aired episode must stay Missing with its synopsis: %+v", r)
	}
	if r := rows[3]; r.AirLabel != "Airs today" || r.Overview != "" || r.Unscheduled {
		t.Fatalf("an episode airing today is upcoming, synopsis hidden: %+v", r)
	}
	if r := rows[4]; r.AirLabel != "Airs Jan 20, 2027" || r.Overview != "" {
		t.Fatalf("future episode: %+v", r)
	}
	if r := rows[5]; r.AirLabel != "Date not announced" || !r.Unscheduled {
		t.Fatalf("undated episode: %+v", r)
	}
	if _, ok := rows[1]; ok {
		t.Fatal("an owned episode is never listed as missing")
	}
}

func TestAirNote(t *testing.T) {
	cases := []struct {
		m, a, n int
		unit    string
		want    string
	}{
		{2, 0, 3, "episode", "2 episodes missing from your library · 3 not aired yet"},
		{1, 0, 0, "season", "1 season missing from your library"},
		{0, 0, 1, "episode", "1 episode not aired yet"},
		{0, 0, 2, "season", "2 seasons not aired yet"},
		{2, 1, 1, "season", "2 seasons missing from your library · 1 airing now · 1 not aired yet"},
		{0, 1, 2, "season", "1 season airing now · 2 not aired yet"},
		{0, 0, 0, "episode", ""},
	}
	for _, c := range cases {
		if got := airNote(c.m, c.a, c.n, c.unit); got != c.want {
			t.Errorf("airNote(%d,%d,%d) = %q, want %q", c.m, c.a, c.n, got, c.want)
		}
	}
}

func TestSeasonCardAirStates(t *testing.T) {
	show := tmdb.TVShow{Seasons: []tmdb.TVSeason{
		{SeasonNumber: 1, AirDate: "2024-01-01"},
		{SeasonNumber: 2, AirDate: "2026-10-01"},
		{SeasonNumber: 3, AirDate: "2027-03-06"},
		{SeasonNumber: 4},
		{SeasonNumber: 5, AirDate: "2025-01-01"},
		{SeasonNumber: 6, AirDate: "2026-12-16"},
		{SeasonNumber: 7, AirDate: "2024-01-01"},
		{SeasonNumber: 8, AirDate: "2026-11-01"},
		{SeasonNumber: 9, AirDate: "2026-09-30"},
		{SeasonNumber: 10, AirDate: "2025-01-01"},
	}}
	ep := func(n int, d string) tmdb.TVEpisode { return tmdb.TVEpisode{EpisodeNumber: n, AirDate: d} }
	caches := map[int]tmdb.TVSeason{
		1:  {Episodes: []tmdb.TVEpisode{ep(1, "2024-01-01"), ep(2, "2024-01-08"), ep(9, "2026-12-18")}},
		2:  {Episodes: []tmdb.TVEpisode{ep(1, "2026-10-01"), ep(2, "2026-12-01"), ep(3, "2026-12-23")}},
		6:  {Episodes: []tmdb.TVEpisode{ep(1, ""), ep(2, "")}},
		7:  {Episodes: []tmdb.TVEpisode{ep(1, "2024-01-01"), ep(2, "2024-01-08"), ep(3, "2024-01-15")}},
		8:  {Episodes: []tmdb.TVEpisode{ep(1, "2026-11-01"), ep(2, "2026-12-16")}},
		9:  {Episodes: []tmdb.TVEpisode{ep(1, "2026-09-30"), ep(2, "2026-12-09")}},
		10: {Episodes: []tmdb.TVEpisode{ep(1, "2025-01-01")}},
	}
	rows := []tvSeasonRow{
		{SeasonNumber: 1, EpisodeCount: 2},
		{SeasonNumber: 2, Missing: true},
		{SeasonNumber: 3, Missing: true},
		{SeasonNumber: 4, Missing: true},
		{SeasonNumber: 5, Missing: true},
		{SeasonNumber: 6, Missing: true},
		{SeasonNumber: 7, EpisodeCount: 2},
		{SeasonNumber: 8, Missing: true},
		{SeasonNumber: 9, Missing: true},
		{SeasonNumber: 10, Missing: true},
	}
	owned := map[int]map[int]bool{1: {1: true, 2: true}, 7: {1: true, 3: true}}
	decorateSeasonRows(rows, show, caches, owned, testToday)
	if r := rows[0]; r.NextLabel != "Next: Ep 9 · Friday" || r.Upcoming || r.PartialOf != "" {
		t.Fatalf("owned season with an unaired episode: %+v", r)
	}
	if r := rows[1]; r.Upcoming || !r.Airing || r.AirLabel != "Airing now" || r.AiredOf != "2 of 3 out · next Wed, Dec 23" {
		t.Fatalf("started season with no files: %+v", r)
	}
	if r := rows[2]; !r.Upcoming || r.AirLabel != "Premieres Mar 6, 2027" {
		t.Fatalf("season dated later, no list: %+v", r)
	}
	if r := rows[3]; !r.Upcoming || !r.Unscheduled || r.AirLabel != "Date not announced" {
		t.Fatalf("undated season: %+v", r)
	}
	if r := rows[4]; r.Upcoming || r.Airing || r.AiredOf != "" {
		t.Fatalf("aired season with no list stays plain Missing: %+v", r)
	}
	if r := rows[5]; !r.Upcoming || r.AirLabel != "Premieres today" {
		t.Fatalf("season whose episodes are undated but whose own date is today: %+v", r)
	}
	if r := rows[6]; r.PartialOf != "2 of 3 episodes" {
		t.Fatalf("owned season missing an aired episode: %+v", r)
	}
	if r := rows[7]; !r.Airing || r.AiredOf != "1 of 2 out · next one today" {
		t.Fatalf("season whose next episode airs today: %+v", r)
	}
	if r := rows[8]; !r.Missing || r.Airing || r.Upcoming || !r.Recent || r.AiredOf != "2 episodes, latest Dec 9" {
		t.Fatalf("a season that finished a week ago is Missing and New: %+v", r)
	}
	if r := rows[9]; !r.Missing || r.Recent || r.AiredOf != "1 episode" {
		t.Fatalf("an old missing season: count only, not New: %+v", r)
	}
	// The pills: at most one time pill, then at most one have pill.
	want := []string{
		"Airing",         // owned, all aired here, one to come
		"Airing Missing", // started, nothing here
		"Upcoming",       // dated later
		"TBA",            // no date
		"Missing",        // aired, no list
		"Upcoming",       // premieres today
		"Partial",        // owned, an old episode missing
		"Airing Missing", // the next one airs today
		"New Missing",    // finished a week ago
		"Missing",        // finished long ago
	}
	for i, r := range rows {
		if got := pillLabels(r.Pills); got != want[i] {
			t.Errorf("season %d pills %q, want %q", r.SeasonNumber, got, want[i])
		}
	}
	// An owned season that finished within the window with an episode missing
	// is New + Partial; once all of it is here it carries nothing.
	late := []tvSeasonRow{{SeasonNumber: 9, EpisodeCount: 1}}
	decorateSeasonRows(late, show, caches, map[int]map[int]bool{9: {1: true}}, testToday)
	if got := pillLabels(late[0].Pills); got != "New Partial" {
		t.Errorf("recent owned season missing an episode: %q", got)
	}
	full := []tvSeasonRow{{SeasonNumber: 9, EpisodeCount: 2}}
	decorateSeasonRows(full, show, caches, map[int]map[int]bool{9: {1: true, 2: true}}, testToday)
	if got := pillLabels(full[0].Pills); got != "" {
		t.Errorf("a complete finished season carries no pill: %q", got)
	}
}

func pillLabels(ps []pill) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Label)
	}
	return strings.Join(out, " ")
}

// pillMarkup is the exact HTML the status-pills define renders for labels.
// pillMarkup is a pill group with exactly these pills, whatever opens it (a
// card's span with its popup URL, the header's button): the end of the
// opening tag, the pills, then the closing tag.
func pillMarkup(labels ...string) string {
	s := `">`
	for _, l := range labels {
		s += `<span class="status-pill status-pill--` + strings.ToLower(l) + `">` + l + `</span>`
	}
	return s + `</`
}

func TestSeriesNextLine(t *testing.T) {
	show := tmdb.TVShow{Seasons: []tmdb.TVSeason{
		{SeasonNumber: 3, AirDate: "2026-11-01"},
		{SeasonNumber: 5, Name: "Season 5", AirDate: "2027-03-06"},
	}}
	caches := map[int]tmdb.TVSeason{
		3: {Episodes: []tmdb.TVEpisode{
			{EpisodeNumber: 6, AirDate: "2026-12-10"},
			{EpisodeNumber: 8, Name: "Eight", AirDate: "2026-12-24"},
			{EpisodeNumber: 7, Name: "The Turn", AirDate: "2026-12-17"},
		}},
	}
	if got, want := seriesNextLine(show, caches, testToday), "Next episode: S03E07 “The Turn”, tomorrow"; got != want {
		t.Fatalf("next line = %q, want %q", got, want)
	}
	delete(caches, 3)
	if got, want := seriesNextLine(show, caches, testToday), "Season 5 premieres Mar 6, 2027"; got != want {
		t.Fatalf("premiere line = %q, want %q", got, want)
	}
	if got := seriesNextLine(tmdb.TVShow{}, nil, testToday); got != "" {
		t.Fatalf("nothing scheduled → no line, got %q", got)
	}
}

func TestNextEpisodeAfter(t *testing.T) {
	show := tmdb.TVShow{Seasons: []tmdb.TVSeason{{SeasonNumber: 1}, {SeasonNumber: 2, AirDate: "2027-01-05"}}}
	caches := map[int]tmdb.TVSeason{1: {Episodes: []tmdb.TVEpisode{{EpisodeNumber: 1}, {EpisodeNumber: 2, AirDate: "2026-12-20"}}}}
	if sn, e, ok := nextEpisodeAfter(show, caches, 1, 1); !ok || sn != 1 || e.EpisodeNumber != 2 {
		t.Fatalf("within season: %d %+v %v", sn, e, ok)
	}
	if sn, e, ok := nextEpisodeAfter(show, caches, 1, 2); !ok || sn != 2 || e.EpisodeNumber != 1 || e.AirDate != "2027-01-05" {
		t.Fatalf("next season from the show's list: %d %+v %v", sn, e, ok)
	}
	if _, _, ok := nextEpisodeAfter(show, caches, 2, 1); ok {
		t.Fatal("a season with no saved list: unknown, not 'nothing'")
	}
}

// seedCache writes one metadata blob with an explicit fetched_at.
func seedCache(t *testing.T, db *sql.DB, key, payload, fetchedAt string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json, fetched_at) VALUES (?, 'en', ?, ?)
ON CONFLICT(entity_key, lang) DO UPDATE SET payload_json=excluded.payload_json, fetched_at=excluded.fetched_at`, key, payload, fetchedAt); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSeasonCachesScoped(t *testing.T) {
	h, db := newTestHandler(t)
	seedCache(t, db, "show:12:season:1", `{"episodes":[{"episode_number":1}]}`, "2026-01-01")
	seedCache(t, db, "show:12:season:1:episode:1", `{"episode_number":1}`, "2026-01-01")
	seedCache(t, db, "show:123:season:2", `{"episodes":[]}`, "2026-01-01")
	seedCache(t, db, "show:12:schedule_checked", `{}`, "2026-01-01")
	got := h.loadSeasonCaches(context.Background(), "12")
	if len(got) != 1 || len(got[1].Episodes) != 1 {
		t.Fatalf("show 12's seasons only, no episode keys, no show 123: %+v", got)
	}
}

// seedShow makes a matched TMDB series with the given owned (season, episode)
// files and a show blob.
func seedShow(t *testing.T, db *sql.DB, seriesID, blob string, owned ...[2]int) []int64 {
	t.Helper()
	var lib int64
	if db.QueryRow("SELECT id FROM libraries WHERE type='tv' LIMIT 1").Scan(&lib) != nil {
		res, err := db.Exec("INSERT INTO libraries (name, type, root_path) VALUES ('TV', 'tv', '/tv')")
		if err != nil {
			t.Fatal(err)
		}
		lib, _ = res.LastInsertId()
	}
	var ids []int64
	for _, o := range owned {
		res, err := db.Exec("INSERT INTO tv_series_files (library_id, abs_path, container) VALUES (?, ?, 'mkv')",
			lib, fmt.Sprintf("/tv/%s/s%02de%02d.mkv", seriesID, o[0], o[1]))
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := db.Exec(`INSERT INTO tv_series_identities (file_id, provider, series_id, status, guessed_title, season_number, episode_numbers_csv)
VALUES (?, 'tmdb', ?, 'matched', 'Show', ?, ?)`, id, seriesID, o[0], fmt.Sprint(o[1])); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	seedCache(t, db, "show:"+seriesID, blob, daysAgo(1))
	return ids
}

func newScheduleHandler(t *testing.T) *Handler {
	t.Helper()
	h := newLocalShowsHandler(t)
	h.clock = func() time.Time { return testToday.Add(15 * time.Hour) }
	return h
}

func TestSeriesAndSeasonPagesShowAirStates(t *testing.T) {
	h := newScheduleHandler(t)
	seedShow(t, h.db, "900", `{"name":"Airing","status":"Returning Series","seasons":[
		{"season_number":1,"name":"Season 1","air_date":"2025-01-01"},
		{"season_number":2,"name":"Season 2","air_date":"2026-12-01"},
		{"season_number":3,"name":"Season 3","air_date":"2027-03-06"}]}`, [2]int{1, 1})
	seedCache(t, h.db, "show:900:season:2", `{"name":"Season 2","episodes":[
		{"episode_number":1,"name":"One","air_date":"2026-12-01","overview":"ALREADY-SHOWN"},
		{"episode_number":2,"name":"Two","air_date":"2026-12-09"},
		{"episode_number":3,"name":"Three","air_date":"2026-12-18","overview":"SPOILER"},
		{"episode_number":4,"name":"Four"}]}`, "2026-12-15")

	code, body := getBody(t, h, "/tv/series/900")
	if code != 200 {
		t.Fatalf("series page %d", code)
	}
	for _, want := range []string{
		"Next episode: S02E03 “Three”, Friday",
		"1 season airing now · 1 not aired yet",
		"2 of 4 out · next Friday",
		pillMarkup("Returning", "New"), // the header: episode 2 aired a week ago
		pillMarkup("Airing", "Missing"),
		pillMarkup("Upcoming"),
		"Premieres Mar 6, 2027",
		"Air dates from TMDB, checked ",
		"band-album-card-upcoming",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page lacks %q", want)
		}
	}

	code, body = getBody(t, h, "/tv/season/?series=900&season=2")
	if code != 200 {
		t.Fatalf("season page %d", code)
	}
	for _, want := range []string{
		"2 episodes missing from your library · 2 not aired yet",
		"Airs Friday", "Date not announced", "tv-episode-upcoming",
		pillMarkup("New", "Missing"), pillMarkup("Upcoming"), pillMarkup("TBA"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("season page lacks %q", want)
		}
	}
	if strings.Contains(body, "SPOILER") {
		t.Error("an unaired episode's synopsis must not render")
	}
	if !strings.Contains(body, "ALREADY-SHOWN") {
		t.Error("an aired episode's synopsis still renders")
	}

	seedCache(t, h.db, "show:900:season:3", `{"name":"Season 3","air_date":"2027-03-06","episodes":[{"episode_number":1,"air_date":"2027-03-06"}]}`, "2026-12-15")
	_, body = getBody(t, h, "/tv/season/?series=900&season=3")
	if !strings.Contains(body, "This season premieres Mar 6, 2027.") {
		t.Error("a season that hasn't started says when it does")
	}
}

func scheduleJobs(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='tv_schedule_refresh'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestScheduleRefreshGate(t *testing.T) {
	h := newScheduleHandler(t)
	h.cfg = config.Config{DataDir: h.cfg.DataDir, MediaRoot: h.cfg.MediaRoot, TMDBAPIKey: "k"}
	ctx := context.Background()
	// Hold the worker so nothing runs (no live TMDB): the queued rows are the observable.
	release := blockJobs(t, h)
	defer release()

	seedShow(t, h.db, "910", `{"name":"Stale","status":"Returning Series"}`)
	seedCache(t, h.db, "show:910", `{"name":"Stale","status":"Returning Series"}`, "2026-01-01")
	h.maybeRefreshSchedule(ctx, "910", "Returning Series")
	if n := scheduleJobs(t, h.db); n != 1 {
		t.Fatalf("a stale airing show queues one refresh, got %d", n)
	}
	h.metaFetch.Delete("schedule:910") // as if the job ended (failed)
	h.maybeRefreshSchedule(ctx, "910", "Returning Series")
	if n := scheduleJobs(t, h.db); n != 1 {
		t.Fatalf("the attempt marker holds off a retry for a day, got %d jobs", n)
	}

	seedShow(t, h.db, "911", `{"name":"Done","status":"Ended"}`)
	seedCache(t, h.db, "show:911", `{"name":"Done","status":"Ended"}`, daysAgo(10))
	h.maybeRefreshSchedule(ctx, "911", "Ended")
	seedShow(t, h.db, "912", `{"name":"Fresh","status":"Returning Series"}`) // fetched yesterday-ish
	h.maybeRefreshSchedule(ctx, "912", "Returning Series")
	h.maybeRefreshSchedule(ctx, "local-3", "")
	if n := scheduleJobs(t, h.db); n != 1 {
		t.Fatalf("a 10-day-old ended show, a fresh one and a local one never refresh, got %d jobs", n)
	}
	// An ended show is still read again once a month: a revival is a new season.
	seedShow(t, h.db, "913", `{"name":"Revived","status":"Ended"}`)
	seedCache(t, h.db, "show:913", `{"name":"Revived","status":"Ended"}`, daysAgo(40))
	h.maybeRefreshSchedule(ctx, "913", "Ended")
	if n := scheduleJobs(t, h.db); n != 2 {
		t.Fatalf("a 40-day-old ended show refreshes, got %d jobs", n)
	}
}

// daysAgo is a fetched_at n days before the real now (cache ages are measured
// by SQLite's clock, not the handler's pinned one).
func daysAgo(n int) string {
	return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02 15:04:05")
}

// blockJobs occupies the single job worker until release is called, so jobs
// queued meanwhile stay queued (and nothing reaches a network).
func blockJobs(t *testing.T, h *Handler) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	started := make(chan struct{})
	if _, err := h.jobs.Enqueue("test_block", 0, "test", func(ctx context.Context, jobID, libID int64) error {
		close(started)
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	var once bool
	return func() {
		if !once {
			once = true
			close(gate)
		}
	}
}

func TestContinueWatchingAndPlayerSayWhenNextAirs(t *testing.T) {
	h := newScheduleHandler(t)
	show := func(id, ep3Date string) []int64 {
		ids := seedShow(t, h.db, id, `{"name":"Show `+id+`","status":"Returning Series","seasons":[{"season_number":1}]}`, [2]int{1, 1}, [2]int{1, 2})
		seedCache(t, h.db, "show:"+id+":season:1", `{"episodes":[{"episode_number":1,"air_date":"2026-11-01"},{"episode_number":2,"air_date":"2026-11-08"},{"episode_number":3,"air_date":"`+ep3Date+`"}]}`, "2026-12-15")
		for _, f := range ids {
			if _, err := h.db.Exec("INSERT INTO tv_playback_progress (file_id, completed, updated_at) VALUES (?, 1, datetime('now'))", f); err != nil {
				t.Fatal(err)
			}
		}
		return ids
	}
	soon := show("920", "2026-12-18")
	show("921", "2027-06-01")
	out := show("922", "2026-12-12")
	// 923 still has an unwatched episode it owns: one ordinary card, never a
	// second "New episode" one.
	cont := show("923", "2026-12-18")
	if _, err := h.db.Exec("UPDATE tv_playback_progress SET completed=0 WHERE file_id=?", cont[1]); err != nil {
		t.Fatal(err)
	}

	items := h.loadContinueWatching(context.Background(), 12)
	got := map[string]string{}
	cards := map[string]int{}
	for _, it := range items {
		got[it.SeriesID] = it.NextAirs
		cards[it.SeriesID]++
	}
	if cards["923"] != 1 || got["923"] != "" {
		t.Errorf("a continuable show keeps its one Play-next card: %d cards, NextAirs %q", cards["923"], got["923"])
	}
	if got["920"] != "New episode Friday" {
		t.Errorf("caught up, next airs in 2 days: %q", got["920"])
	}
	if _, ok := got["921"]; ok {
		t.Errorf("next episode months away → no card, got %q", got["921"])
	}
	if _, ok := got["922"]; ok {
		t.Errorf("aired 4 days ago: it is Recently released's now, not a Continue Watching card: %q", got["922"])
	}

	_, body := getBody(t, h, "/")
	if !strings.Contains(body, `href="/tv/series/920"`) || !strings.Contains(body, "New episode Friday") {
		t.Error("home card links the show's page and says when")
	}

	_, body = getBody(t, h, fmt.Sprintf("/tv/player?file=%d", soon[1]))
	if !strings.Contains(body, `data-next-file="0"`) || !strings.Contains(body, `data-next-airs="Friday"`) {
		t.Error("last owned episode: no next file, next airs Friday")
	}
	_, body = getBody(t, h, fmt.Sprintf("/tv/player?file=%d", out[1]))
	if !strings.Contains(body, `data-next-airs=""`) {
		t.Error("next episode already aired: the player says nothing")
	}
	_, body = getBody(t, h, fmt.Sprintf("/tv/player?file=%d", soon[0]))
	if !strings.Contains(body, `data-next-airs=""`) {
		t.Error("an episode with a next file carries no air date")
	}
}
