package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"hespera/internal/config"
	"hespera/internal/tmdb"
)

// testToday (2026-12-16) is a Wednesday; the handler's clock is pinned to it.

func releaseRows(t *testing.T, db *sql.DB, kind, owner string) []string {
	t.Helper()
	rows, err := db.Query("SELECT season_number, episode_number, item_id, release_date FROM releases WHERE kind=? AND owner_id=? ORDER BY 1,2,3", kind, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s, e, i int
		var d string
		if err := rows.Scan(&s, &e, &i, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d/%d/%d@%s", s, e, i, d))
	}
	return out
}

func TestRebuildReleases(t *testing.T) {
	h := newScheduleHandler(t)
	ctx := context.Background()
	seedCache(t, h.db, "show:950:season:1", `{"episodes":[
		{"episode_number":1,"air_date":"2026-12-01"},
		{"episode_number":2,"air_date":"2026-12-08"},
		{"episode_number":3}]}`, daysAgo(1))
	seedCache(t, h.db, "show:950:season:0", `{"episodes":[{"episode_number":1,"air_date":"2026-12-02"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(ctx, "950"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(releaseRows(t, h.db, "episode", "950"), " "); got != "1/1/0@2026-12-01 1/2/0@2026-12-08" {
		t.Fatalf("dated, numbered episodes only (no undated, no specials): %s", got)
	}
	// TMDB moves episode 2 and drops episode 1: the rebuild replaces, never adds.
	seedCache(t, h.db, "show:950:season:1", `{"episodes":[{"episode_number":2,"air_date":"2026-12-09"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(ctx, "950"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(releaseRows(t, h.db, "episode", "950"), " "); got != "1/2/0@2026-12-09" {
		t.Fatalf("a moved date leaves one row: %s", got)
	}
}

// seedLibrary makes a library of type with the given Free Resources collection key
// ("" = the user's own).
func seedLibrary(t *testing.T, db *sql.DB, name, typ, collection string) int64 {
	t.Helper()
	res, err := db.Exec("INSERT INTO libraries (name, type, root_path, collection) VALUES (?, ?, ?, ?)", name, typ, "/"+name, collection)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func seedFilm(t *testing.T, db *sql.DB, lib int64, tmdbID int) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, ?, 'matched')",
		lib, fmt.Sprintf("/m/%d-%d.mkv", lib, tmdbID), tmdbID); err != nil {
		t.Fatal(err)
	}
}

func seedMovieCache(t *testing.T, db *sql.DB, key, payload, fetchedAt string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO movie_metadata_cache (entity_key, payload_json, fetched_at) VALUES (?, ?, ?)
ON CONFLICT(entity_key) DO UPDATE SET payload_json=excluded.payload_json, fetched_at=excluded.fetched_at`, key, payload, fetchedAt); err != nil {
		t.Fatal(err)
	}
}

func TestRecentlyReleasedTV(t *testing.T) {
	h := newScheduleHandler(t)
	ctx := context.Background()
	season := func(id string, n int, eps string) {
		seedCache(t, h.db, fmt.Sprintf("show:%s:season:%d", id, n), `{"episodes":[`+eps+`]}`, daysAgo(1))
	}
	// 930: owns E1; E2 6 days ago and E3 yesterday are new; E4 airs today, E5 is 31 days old.
	seedShow(t, h.db, "930", `{"name":"Weekly","poster_path":"/p.jpg"}`, [2]int{1, 1})
	season("930", 1, `{"episode_number":1,"air_date":"2026-12-01"},{"episode_number":2,"air_date":"2026-12-10"},
		{"episode_number":3,"air_date":"2026-12-15"},{"episode_number":4,"air_date":"2026-12-16"},{"episode_number":5,"air_date":"2026-11-15"}`)
	// 931: a new season started Saturday.
	seedShow(t, h.db, "931", `{"name":"Returning"}`, [2]int{1, 1})
	season("931", 1, `{"episode_number":1,"air_date":"2025-01-01"}`)
	season("931", 2, `{"episode_number":1,"air_date":"2026-12-12"},{"episode_number":2,"air_date":"2026-12-19"}`)
	// 932: one new episode, the day before yesterday.
	seedShow(t, h.db, "932", `{"name":"Single"}`, [2]int{2, 4})
	season("932", 2, `{"episode_number":5,"air_date":"2026-12-14"}`)
	// 934: a two-episode file covers both new episodes.
	ids := seedShow(t, h.db, "934", `{"name":"Double"}`, [2]int{1, 1})
	if _, err := h.db.Exec("UPDATE tv_series_identities SET episode_numbers_csv='1,2' WHERE file_id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	season("934", 1, `{"episode_number":1,"air_date":"2026-12-09"},{"episode_number":2,"air_date":"2026-12-09"}`)
	// 935: only in an Free Resources library — never followed.
	free := seedLibrary(t, h.db, "Archive", "tv", "prelinger")
	res, err := h.db.Exec("INSERT INTO tv_series_files (library_id, abs_path, container) VALUES (?, '/a/x.mkv', 'mkv')", free)
	if err != nil {
		t.Fatal(err)
	}
	fid, _ := res.LastInsertId()
	if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, provider, series_id, status, season_number, episode_numbers_csv) VALUES (?, 'tmdb', '935', 'matched', 1, '1')`, fid); err != nil {
		t.Fatal(err)
	}
	season("935", 1, `{"episode_number":2,"air_date":"2026-12-10"}`)
	// 936: rows left behind by a show no longer in the library.
	season("936", 1, `{"episode_number":2,"air_date":"2026-12-10"}`)

	for _, id := range []string{"930", "931", "932", "934", "935", "936"} {
		if err := h.rebuildShowReleases(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]releaseItem{}
	var order []string
	for _, it := range h.loadRecentlyReleased(ctx, 12) {
		got[it.Title] = it
		order = append(order, it.Title)
	}
	if len(got) != 3 {
		t.Fatalf("Weekly, Returning and Single only: %v", order)
	}
	if strings.Join(order, ",") != "Weekly,Single,Returning" {
		t.Errorf("newest first: %v", order)
	}
	if it := got["Weekly"]; it.Label != "2 new episodes, latest yesterday" || it.Href != "/tv/season/?series=930&season=1" || it.PosterURL != "/art/tv/poster/930" {
		t.Errorf("Weekly: %+v", it)
	}
	if it := got["Returning"]; it.Label != "Season 2 premiered Saturday" || it.Href != "/tv/season/?series=931&season=2" || it.PosterURL != "" {
		t.Errorf("Returning: %+v", it)
	}
	if it := got["Single"]; it.Label != "S02E05 aired Monday" {
		t.Errorf("Single: %+v", it)
	}

	// The episode lands in the library: it drops off at once.
	seedShow(t, h.db, "932", `{"name":"Single"}`, [2]int{2, 5})
	for _, it := range h.loadRecentlyReleased(ctx, 12) {
		if it.Title == "Single" {
			t.Errorf("an owned episode is not listed: %+v", it)
		}
	}
}

func TestRecentlyReleasedFilmsAndHome(t *testing.T) {
	h := newScheduleHandler(t)
	ctx := context.Background()
	own := seedLibrary(t, h.db, "Movies", "movies", "")
	classic := seedLibrary(t, h.db, "Classic", "movies", "classic")
	seedFilm(t, h.db, own, 100)
	seedFilm(t, h.db, own, 102)
	seedFilm(t, h.db, classic, 200)
	seedMovieCache(t, h.db, "movie:100", `{"id":100,"belongs_to_collection":{"id":5,"name":"Test Collection"}}`, daysAgo(1))
	seedMovieCache(t, h.db, "collection:5", `[
		{"id":100,"title":"First","release_date":"2020-01-01"},
		{"id":101,"title":"Second","release_date":"2026-11-01","poster_path":"/second.jpg"},
		{"id":102,"title":"Owned","release_date":"2026-12-10"},
		{"id":103,"title":"Old","release_date":"2025-01-01"},
		{"id":104,"title":"Coming","release_date":"2027-01-01"}]`, daysAgo(1))
	seedMovieCache(t, h.db, "movie:200", `{"id":200,"belongs_to_collection":{"id":6,"name":"Free Collection"}}`, daysAgo(1))
	seedMovieCache(t, h.db, "collection:6", `[{"id":201,"title":"Free Sequel","release_date":"2026-12-01"}]`, daysAgo(1))
	for _, id := range []string{"100", "102", "200"} {
		if err := h.rebuildFilmReleases(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	items := h.loadRecentlyReleased(ctx, 12)
	if len(items) != 1 {
		t.Fatalf("only Second: %+v", items)
	}
	it := items[0]
	if it.Title != "Second" || it.Label != "Released Nov 1" || it.Sub != "New in Test Collection" ||
		it.Href != "/movie/100" || it.PosterURL != tmdbPosterBase+"/second.jpg" || !it.Hotlink {
		t.Fatalf("Second: %+v", it)
	}

	// A TV card too, then the home page renders both under Continue Watching.
	seedShow(t, h.db, "930", `{"name":"Weekly"}`, [2]int{1, 1})
	seedCache(t, h.db, "show:930:season:1", `{"episodes":[{"episode_number":2,"air_date":"2026-12-15"}]}`, daysAgo(1))
	if err := h.rebuildShowReleases(ctx, "930"); err != nil {
		t.Fatal(err)
	}
	code, body := getBody(t, h, "/")
	if code != 200 {
		t.Fatalf("home %d", code)
	}
	for _, want := range []string{
		"Recently Released", `href="/movie/100"`, `src="https://image.tmdb.org/t/p/w342/second.jpg"`,
		`referrerpolicy="no-referrer"`, "New in Test Collection", "S01E02 aired yesterday",
		`href="/tv/season/?series=930&amp;season=1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	if i, j := strings.Index(body, "Recently Released"), strings.Index(body, "S01E02 aired yesterday"); i < 0 || j < i {
		t.Error("the TV card sits in the Recently Released row")
	}
}

func TestHomeHidesAnEmptyRecentlyReleased(t *testing.T) {
	h := newScheduleHandler(t)
	_, body := getBody(t, h, "/")
	if strings.Contains(body, "Recently Released") {
		t.Error("no releases → no heading")
	}
}

func jobsOfType(t *testing.T, db *sql.DB, typ string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", typ).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReleaseSweepGate(t *testing.T) {
	ctx := context.Background()
	keyless := newScheduleHandler(t)
	keyless.maybeSweepReleases(ctx)
	if n := jobsOfType(t, keyless.db, "release_sweep"); n != 0 {
		t.Fatalf("no TMDB key → no sweep, got %d", n)
	}
	if _, ok := keyless.cacheAge(ctx, "tv_series_metadata_cache", releaseSweepMarker); ok {
		t.Fatal("no TMDB key → no marker either")
	}

	h := newScheduleHandler(t)
	h.cfg = config.Config{DataDir: h.cfg.DataDir, MediaRoot: h.cfg.MediaRoot, TMDBAPIKey: "k"}
	// Held until Shutdown cancels it, so the queued sweep never runs (no live TMDB).
	blockJobs(t, h)

	if code, _ := getBody(t, h, "/"); code != 200 {
		t.Fatal("home")
	}
	if n := jobsOfType(t, h.db, "release_sweep"); n != 1 {
		t.Fatalf("the first home view starts one sweep, got %d", n)
	}
	h.metaFetch.Delete("releases:sweep") // as if it had finished
	getBody(t, h, "/")
	h.maybeSweepReleases(ctx)
	if n := jobsOfType(t, h.db, "release_sweep"); n != 1 {
		t.Fatalf("within a day no second sweep, got %d", n)
	}
	seedCache(t, h.db, releaseSweepMarker, `{}`, daysAgo(2))
	h.maybeSweepReleases(ctx)
	if n := jobsOfType(t, h.db, "release_sweep"); n != 2 {
		t.Fatalf("a day later the next view sweeps again, got %d", n)
	}
}

// fakeTMDB answers the four calls the sweep makes and records each path.
type fakeTMDB struct {
	mu    sync.Mutex
	paths []string
}

func (f *fakeTMDB) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.paths...)
	sort.Strings(out)
	f.paths = nil
	return out
}

func newFakeTMDB(t *testing.T) (*fakeTMDB, *httptest.Server) {
	f := &fakeTMDB{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/3/tv/940":
			fmt.Fprint(w, `{"id":940,"name":"Swept","status":"Returning Series","seasons":[{"season_number":1}]}`)
		case "/3/tv/940/season/1":
			fmt.Fprint(w, `{"season_number":1,"episodes":[{"episode_number":1,"air_date":"2026-12-01"},{"episode_number":2,"air_date":"2026-12-14"}]}`)
		case "/3/movie/150":
			fmt.Fprint(w, `{"id":150,"title":"Base","belongs_to_collection":{"id":7,"name":"Seven"}}`)
		case "/3/collection/7":
			fmt.Fprint(w, `{"id":7,"name":"Seven","parts":[{"id":150,"title":"Base"},{"id":151,"title":"Next","release_date":"2026-12-01"}]}`)
		case "/3/collection/8":
			fmt.Fprint(w, `{"id":8,"name":"Eight","parts":[{"id":160,"title":"Mine"},{"id":161,"title":"Later","release_date":"2026-11-20"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestReleaseSweep(t *testing.T) {
	h := newScheduleHandler(t)
	ctx := context.Background()
	fake, srv := newFakeTMDB(t)
	m := tmdb.NewMatcher(h.db, "k", h.cfg.DataDir).WithAPIBase(srv.URL + "/3")

	// 940: owned, never fetched. 941: owned, Ended, read 10 days ago (fresh for
	// an ended show). 942: ended and read 40 days ago, so it is read again.
	seedShow(t, h.db, "940", `{}`, [2]int{1, 1})
	if _, err := h.db.Exec("DELETE FROM tv_series_metadata_cache WHERE entity_key='show:940'"); err != nil {
		t.Fatal(err)
	}
	seedShow(t, h.db, "941", `{"name":"Done","status":"Ended"}`, [2]int{1, 1})
	seedCache(t, h.db, "show:941", `{"name":"Done","status":"Ended"}`, daysAgo(10))
	seedShow(t, h.db, "942", `{"name":"Old","status":"Ended"}`, [2]int{1, 1})
	seedCache(t, h.db, "show:942", `{"name":"Old","status":"Ended"}`, daysAgo(40))
	// Films: 150 never had its collection read; 160's collection:8 is 20 days
	// old; 170 is standalone and was read yesterday.
	own := seedLibrary(t, h.db, "Movies", "movies", "")
	for _, id := range []int{150, 160, 170} {
		seedFilm(t, h.db, own, id)
	}
	seedMovieCache(t, h.db, "movie:160", `{"id":160,"belongs_to_collection":{"id":8,"name":"Eight"}}`, daysAgo(20))
	seedMovieCache(t, h.db, "movie:160:collection", `{}`, daysAgo(20))
	seedMovieCache(t, h.db, "collection:8", `[]`, daysAgo(20))
	seedMovieCache(t, h.db, "movie:170", `{"id":170}`, daysAgo(1))
	seedMovieCache(t, h.db, "movie:170:collection", `{}`, daysAgo(1))
	// Rows of a show no longer owned.
	if err := h.replaceReleases(ctx, "episode", "999", []releaseRow{{season: 1, episode: 1, date: "2026-12-01"}}); err != nil {
		t.Fatal(err)
	}

	err := h.runReleaseSweep(ctx, m)
	// 942 has no season in the fake: its refresh fails, the rest goes on.
	if err == nil || !strings.Contains(err.Error(), "1 of 6 items failed") {
		t.Fatalf("one failure, counted: %v", err)
	}
	want := "/3/collection/7 /3/collection/8 /3/movie/150 /3/tv/940 /3/tv/940/season/1 /3/tv/942"
	if got := strings.Join(fake.seen(), " "); got != want {
		t.Fatalf("requests:\n got %s\nwant %s", got, want)
	}
	if got := strings.Join(releaseRows(t, h.db, "episode", "940"), " "); got != "1/1/0@2026-12-01 1/2/0@2026-12-14" {
		t.Errorf("940's rows: %s", got)
	}
	if got := strings.Join(releaseRows(t, h.db, "movie", "150"), " "); got != "0/0/151@2026-12-01" {
		t.Errorf("150's collection rows: %s", got)
	}
	if got := strings.Join(releaseRows(t, h.db, "movie", "160"), " "); got != "0/0/161@2026-11-20" {
		t.Errorf("160's refreshed collection rows: %s", got)
	}
	if got := releaseRows(t, h.db, "episode", "999"); len(got) != 0 {
		t.Errorf("an unowned show's rows are pruned: %v", got)
	}

	// The next run finds everything fresh but the failing show: one request.
	_ = h.runReleaseSweep(ctx, m)
	if got := strings.Join(fake.seen(), " "); got != "/3/tv/942" {
		t.Fatalf("second run asks only for what is still stale: %s", got)
	}
}

func TestScheduleRefreshRebuildsReleases(t *testing.T) {
	h := newScheduleHandler(t)
	_, srv := newFakeTMDB(t)
	m := tmdb.NewMatcher(h.db, "k", h.cfg.DataDir).WithAPIBase(srv.URL + "/3")
	if err := h.refreshShowSchedule(context.Background(), m, 940); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(releaseRows(t, h.db, "episode", "940"), " "); got != "1/1/0@2026-12-01 1/2/0@2026-12-14" {
		t.Fatalf("the series page's refresh job fills the show's rows: %s", got)
	}
}

func TestSeriesWholeAndPartial(t *testing.T) {
	h := newScheduleHandler(t)
	eps := `{"episodes":[{"episode_number":1,"air_date":"2020-01-01"},{"episode_number":2,"air_date":"2020-01-08"}]}`
	seasons := `"seasons":[{"season_number":0},{"season_number":1},{"season_number":2}]`
	// 960: ended, every aired episode here (specials don't count).
	seedShow(t, h.db, "960", `{"name":"Whole","status":"Ended",`+seasons+`}`, [2]int{1, 1}, [2]int{1, 2}, [2]int{2, 1}, [2]int{2, 2})
	// 961: the same, but season 2's list was never saved.
	seedShow(t, h.db, "961", `{"name":"Unknown","status":"Ended",`+seasons+`}`, [2]int{1, 1}, [2]int{1, 2}, [2]int{2, 1}, [2]int{2, 2})
	// 962: canceled, season 2 episode 2 missing.
	seedShow(t, h.db, "962", `{"name":"Gap","status":"Canceled",`+seasons+`}`, [2]int{1, 1}, [2]int{1, 2}, [2]int{2, 1})
	// 963: still airing, all here.
	seedShow(t, h.db, "963", `{"name":"Airing","status":"Returning Series",`+seasons+`}`, [2]int{1, 1}, [2]int{1, 2}, [2]int{2, 1}, [2]int{2, 2})
	for _, id := range []string{"960", "961", "962", "963"} {
		seedCache(t, h.db, "show:"+id+":season:1", eps, daysAgo(1))
		if id != "961" {
			seedCache(t, h.db, "show:"+id+":season:2", eps, daysAgo(1))
		}
	}
	header := map[string]string{
		"960": pillMarkup("Ended", "Complete"),     // the whole series
		"961": pillMarkup("Ended"),                 // season 2 unknown: can't tell
		"962": pillMarkup("Canceled", "Missing"),   // a gap, nothing more coming
		"963": pillMarkup("Returning", "Complete"), // caught up
	}
	for id, want := range header {
		_, body := getBody(t, h, "/tv/series/"+id)
		if !strings.Contains(body, `<h1>`) || !strings.Contains(body, want) {
			t.Errorf("%s: header lacks %s", id, want)
		}
		if strings.Contains(body, "Returning Series") {
			t.Errorf("%s: TMDB's raw status text still shows", id)
		}
	}
	_, body := getBody(t, h, "/tv/series/962")
	if !strings.Contains(body, "1 of 2 episodes") || !strings.Contains(body, pillMarkup("Partial")) {
		t.Error("a season missing an aired episode says how many it has, with a Partial pill")
	}
	if strings.Contains(body, "Air dates from TMDB") {
		t.Error("nothing unaired → no freshness line")
	}
}

func TestSeasonPageWithoutList(t *testing.T) {
	h := newScheduleHandler(t)
	seedShow(t, h.db, "964", `{"name":"Later","status":"Returning Series","seasons":[
		{"season_number":1},{"season_number":2,"air_date":"2027-02-01"},{"season_number":3},{"season_number":4,"air_date":"2025-05-01"}]}`, [2]int{1, 1})
	cases := map[int]string{
		2: "This season premieres Feb 1, 2027.",
		3: "This season&#39;s premiere date hasn&#39;t been announced.",
	}
	for n, want := range cases {
		_, body := getBody(t, h, fmt.Sprintf("/tv/season/?series=964&season=%d", n))
		if !strings.Contains(body, want) {
			t.Errorf("season %d lacks %q", n, want)
		}
	}
	for _, n := range []int{4, 5} {
		_, body := getBody(t, h, fmt.Sprintf("/tv/season/?series=964&season=%d", n))
		if strings.Contains(body, "This season") {
			t.Errorf("season %d (aired, or not listed) says nothing about a premiere", n)
		}
	}
}
