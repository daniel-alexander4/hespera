package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/tvscan"
)

// fixTMDB is a fake TMDB for Fix match: a search that finds the American and
// the BBC Ghosts (or fails for "boom"), and the BBC show's details.
func fixTMDB(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/search/tv":
			if r.URL.Query().Get("query") == "boom" {
				http.Error(w, "down", 500)
				return
			}
			fmt.Fprint(w, `{"results":[
{"id":126027,"name":"Ghosts","first_air_date":"2021-10-07","overview":"A couple inherit a house.","origin_country":["US"]},
{"id":17174,"name":"Ghosts","first_air_date":"2019-04-15","overview":"Alison and Mike inherit Button House.","origin_country":["GB"]}]}`)
		case "/3/tv/17174":
			fmt.Fprint(w, `{"id":17174,"name":"Ghosts","status":"Ended","seasons":[{"season_number":1}]}`)
		case "/3/tv/17174/season/1":
			fmt.Fprint(w, `{"season_number":1,"episodes":[{"episode_number":1,"air_date":"2019-04-15"},{"episode_number":2,"air_date":"2019-04-22"}]}`)
		case "/3/tv/940":
			fmt.Fprint(w, `{"id":940,"name":"Approved","status":"Ended","seasons":[{"season_number":1}]}`)
		case "/3/tv/940/season/1":
			fmt.Fprint(w, `{"season_number":1,"episodes":[{"episode_number":1,"air_date":"2020-01-01"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Dan, 2026-12-21: plex's Ghosts is the BBC series matched to the American one,
// and nothing on screen could fix it. Fix match moves the show's files, and
// only that show's, onto the series picked, and a rescan keeps it.
func TestTVFixMatch(t *testing.T) {
	h := newPagesHandler(t)
	h.tmdbAPIBase = fixTMDB(t).URL + "/3"
	root := h.cfg.MediaRoot
	lib := insertTVLibrary(t, h, root)
	file := func(name, series, provider string, season, ep int) int64 {
		t.Helper()
		p := touch(t, filepath.Join(root, name))
		res, err := h.db.Exec("INSERT INTO tv_series_files (library_id, abs_path, container) VALUES (?, ?, 'mkv')", lib, p)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, guessed_title, season_number, episode_numbers_csv, match_method)
VALUES (?, 'matched', ?, ?, 'Ghosts', ?, ?, 'auto')`, id, provider, series, season, fmt.Sprint(ep)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := file("Ghosts (2021)/Season 01/Ghosts (2021) - S01E01 - Pilot.mkv", "126027", "tmdb", 1, 1)
	b := file("Ghosts (2021)/Season 01/Ghosts (2021) - S01E02 - Hello!.mkv", "126027", "tmdb", 1, 2)
	other := file("Ghosts (1995)/Ghosts (1995) - S01E01.mkv", "87240", "tmdb", 1, 1)
	file("Ghost stories/one.mkv", "local-1", "local", 1, 1)
	seriesOf := func(id int64) (series, method string) {
		t.Helper()
		if err := h.db.QueryRow("SELECT series_id, match_method FROM tv_series_identities WHERE file_id=?", id).Scan(&series, &method); err != nil {
			t.Fatal(err)
		}
		return
	}

	// The show page offers it; a local show's doesn't.
	if _, body := getPage(t, h, "/tv/series/126027"); !strings.Contains(body, `href="/tv/series/fix?series=126027"`) {
		t.Fatal("the show page has no Fix match")
	}
	if _, body := getPage(t, h, "/tv/series/local-1"); strings.Contains(body, "/tv/series/fix") {
		t.Fatal("a local show offers Fix match")
	}
	for _, bad := range []string{"local-1", "999", "0", ""} {
		if code, _ := getPage(t, h, "/tv/series/fix?series="+bad); code != http.StatusNotFound {
			t.Errorf("fix page for %q = %d, want 404", bad, code)
		}
	}

	// Back from it is the show's page.
	if p := parentOf(t, h, "/tv/series/fix?series=126027"); p != "/tv/series/126027" {
		t.Errorf("Back from Fix match goes to %q", p)
	}
	// No key: a page that says so, no search.
	if code, body := getPage(t, h, "/tv/series/fix?series=126027"); code != 200 || !strings.Contains(body, "needs a TMDB key") {
		t.Fatalf("keyless fix page = %d:\n%s", code, body)
	}
	if _, err := h.db.Exec("INSERT INTO app_settings (key, value) VALUES ('tmdb_api_key', 'k')"); err != nil {
		t.Fatal(err)
	}

	code, body := getPage(t, h, "/tv/series/fix?series=126027")
	if code != 200 {
		t.Fatalf("fix page = %d", code)
	}
	for _, want := range []string{`name="tmdb_id" value="17174"`, "GB", "2019", "Button House", `data-couch-climb`, `href="/tv/series/126027"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fix page lacks %q", want)
		}
	}
	// The current match is marked, and its button can't be pressed.
	cur := body[strings.Index(body, `name="tmdb_id" value="126027"`):]
	if !strings.Contains(cur[:200], "disabled") || !strings.Contains(body, `<span class="badge">current</span>`) {
		t.Error("the current match is not marked")
	}
	if code, body := getPage(t, h, "/tv/series/fix?series=126027&q=boom"); code != 200 || !strings.Contains(body, "reach TMDB right now") {
		t.Fatalf("failed search = %d:\n%s", code, body)
	}

	post := func(form string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/tv/series/fix", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, req)
		return rec
	}
	for _, bad := range []string{"series=126027&tmdb_id=0", "tmdb_id=17174", "series=local-1&tmdb_id=17174", "series=126027&tmdb_id=x"} {
		if rec := post(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", bad, rec.Code)
		}
	}
	if s, _ := seriesOf(a); s != "126027" {
		t.Fatalf("a refused POST moved the show to %s", s)
	}

	// The audio/subtitle choice made while watching the files goes with them;
	// another show's stays.
	for series, lang := range map[string]string{"126027": "jpn", "87240": "fre"} {
		if _, err := h.db.Exec("INSERT INTO tv_series_track_prefs(series_id, audio_lang, audio_ord) VALUES(?, ?, 2)", series, lang); err != nil {
			t.Fatal(err)
		}
	}
	choiceOf := func(series string) string {
		t.Helper()
		var lang string
		_ = h.db.QueryRow("SELECT audio_lang FROM tv_series_track_prefs WHERE series_id=?", series).Scan(&lang)
		return lang
	}

	rec := post("series=126027&tmdb_id=17174")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tv/series/17174" {
		t.Fatalf("POST = %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	if choiceOf("17174") != "jpn" || choiceOf("126027") != "" || choiceOf("87240") != "fre" {
		t.Errorf("choices after Fix match: 17174=%q 126027=%q 87240=%q, want jpn, none, fre",
			choiceOf("17174"), choiceOf("126027"), choiceOf("87240"))
	}
	for _, id := range []int64{a, b} {
		if s, m := seriesOf(id); s != "17174" || m != "manual" {
			t.Errorf("file %d is %s/%s, want 17174/manual", id, s, m)
		}
	}
	if s, _ := seriesOf(other); s != "87240" {
		t.Errorf("another show called Ghosts moved to %s", s)
	}
	// Pressed again: nothing left to move, and it lands on the show it went to.
	if rec := post("series=126027&tmdb_id=17174"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tv/series/17174" {
		t.Fatalf("second POST = %d → %q", rec.Code, rec.Header().Get("Location"))
	}

	// The BBC show's details and its releases rows arrive without the daily sweep.
	waitJobsDrained(t, h)
	if name, ok := h.tmdbMatchedName(context.Background(), "17174"); !ok || name != "Ghosts" {
		t.Errorf("show 17174 = %q, %v", name, ok)
	}
	var n int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM releases WHERE kind='episode' AND owner_id='17174'").Scan(&n)
	if n != 2 {
		t.Errorf("releases rows for the fixed show = %d, want 2", n)
	}

	// A rescan keeps the choice.
	if _, err := tvscan.New(h.cfg, h.db).ScanFile(context.Background(), lib, filepath.Join(root, "Ghosts (2021)/Season 01/Ghosts (2021) - S01E01 - Pilot.mkv")); err != nil {
		t.Logf("scan: %v", err)
	}
	if s, _ := seriesOf(a); s != "17174" {
		t.Errorf("a rescan put the file back on %s", s)
	}
}

// Approve fills the approved show's releases rows at once too, so its status
// pills are right without waiting a day.
func TestTVMatchApproveRebuildsReleases(t *testing.T) {
	h := newPagesHandler(t)
	h.tmdbAPIBase = fixTMDB(t).URL + "/3"
	if _, err := h.db.Exec("INSERT INTO app_settings (key, value) VALUES ('tmdb_api_key', 'k')"); err != nil {
		t.Fatal(err)
	}
	seedTVIdentity(t, h.db, "Approved", "unmatched", h.cfg.MediaRoot)
	req := httptest.NewRequest(http.MethodPost, "/tv/match/approve", strings.NewReader("guessed_title=Approved&tmdb_id=940"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("approve = %d", rec.Code)
	}
	waitJobsDrained(t, h)
	var n int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM releases WHERE kind='episode' AND owner_id='940'").Scan(&n)
	if n != 1 {
		t.Errorf("releases rows for the approved show = %d, want 1", n)
	}
}

// insertTVLibrary adds a TV library of the household's own at root.
func insertTVLibrary(t *testing.T, h *Handler, root string) int64 {
	t.Helper()
	res, err := h.db.Exec("INSERT INTO libraries (name, type, root_path) VALUES ('TV', 'tv', ?)", root)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// Files moved onto a show that already has a choice of its own: that show
// keeps its choice, and the moved files' old show is left with none. Nothing
// to move touches no choice.
func TestMoveShowFilesKeepsTheTargetsChoice(t *testing.T) {
	h, db := newTestHandler(t)
	seedEpisode(t, db, "1", false)
	seedEpisode(t, db, "2", false)
	for series, lang := range map[string]string{"1": "jpn", "2": "eng", "3": "fre"} {
		if _, err := db.Exec("INSERT INTO tv_series_track_prefs(series_id, audio_lang) VALUES(?, ?)", series, lang); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := h.moveShowFiles(context.Background(), "1", "2"); err != nil || n != 1 {
		t.Fatalf("move = %d, %v", n, err)
	}
	if n, err := h.moveShowFiles(context.Background(), "3", "2"); err != nil || n != 0 {
		t.Fatalf("move with no files = %d, %v", n, err)
	}
	rows, _ := db.Query("SELECT series_id || '=' || audio_lang FROM tv_series_track_prefs ORDER BY series_id")
	var got []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		got = append(got, s)
	}
	rows.Close()
	if strings.Join(got, " ") != "2=eng 3=fre" {
		t.Errorf("choices = %v, want [2=eng 3=fre]", got)
	}
}
