package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// newLocalShowsHandler is a handler over the real templates (the stub tree
// renders nothing these tests read).
func newLocalShowsHandler(t *testing.T) *Handler {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	return h
}

// unidentifiedFile inserts a TV file the scanner found no episode numbers in.
func unidentifiedFile(t *testing.T, h *Handler, lib int64, path string) int64 {
	t.Helper()
	res, err := h.db.Exec("INSERT INTO tv_series_files (library_id, abs_path, container, mtime_unix) VALUES (?, ?, 'mp4', 1700000000)", lib, path)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := h.db.Exec("INSERT INTO tv_series_identities (file_id) VALUES (?)", id); err != nil {
		t.Fatal(err)
	}
	return id
}

func getBody(t *testing.T, h *Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}

func postKeep(t *testing.T, h *Handler, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/tv/match/keep", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.tvMatchKeep(rec, req)
	return rec
}

// The whole path for a folder of lectures: offered on the review page and in
// the /tv banner, kept with one press, then a show everywhere TV lists shows —
// grid, Recently Added, Continue Watching, home's counts — with its episodes
// named after the files, in order, with Up Next, a poster, and nothing ever
// sent to TMDB or OpenSubtitles.
func TestKeepAFolderAsALocalShow(t *testing.T) {
	h := newLocalShowsHandler(t)
	ctx := context.Background()
	lib := tvLib(t, h)
	if _, err := h.db.Exec("INSERT INTO app_settings (key, value) VALUES ('opensubtitles_api_key', 'k')"); err != nil {
		t.Fatal(err)
	}
	dir := "/tv/My Course"
	l10 := unidentifiedFile(t, h, lib, dir+"/Lecture 10.mp4")
	l2 := unidentifiedFile(t, h, lib, dir+"/Lecture 2.mp4")
	l1 := unidentifiedFile(t, h, lib, dir+"/Lecture 1.mp4")
	// A subfolder is its own folder: keeping My Course must not take it.
	notes := unidentifiedFile(t, h, lib, dir+"/Notes/Recitation 1.mp4")

	if _, body := getBody(t, h, "/tv/match/review"); !strings.Contains(body, "Folders with no episode numbers") ||
		!strings.Contains(body, `name="dir" value="`+dir+`"`) || !strings.Contains(body, "My Course") {
		t.Fatal("the review page doesn't offer the folder")
	}
	if _, body := getBody(t, h, "/tv"); !strings.Contains(body, "2 shows need matching") {
		t.Error("the /tv banner doesn't count the folder")
	}

	rec := postKeep(t, h, url.Values{"library": {strconv.FormatInt(lib, 10)}, "dir": {dir}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tv/series/local-1" {
		t.Fatalf("keep = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, body := getBody(t, h, "/tv/match/review"); strings.Contains(body, `value="`+dir+`"`) || !strings.Contains(body, `value="`+dir+`/Notes"`) {
		t.Error("after the keep, the review page should offer only the subfolder")
	}
	var notesStatus string
	if err := h.db.QueryRow("SELECT status FROM tv_series_identities WHERE file_id=?", notes).Scan(&notesStatus); err != nil || notesStatus != "unmatched" {
		t.Errorf("the subfolder's file was kept with the folder: %q %v", notesStatus, err)
	}

	// The grid.
	if _, body := getBody(t, h, "/tv?grid=1"); !strings.Contains(body, `/tv/series/local-1"`) || !strings.Contains(body, "My Course") {
		t.Error("the TV grid doesn't list the local show by name")
	}
	// Series and season pages.
	if code, body := getBody(t, h, "/tv/series/local-1"); code != 200 || !strings.Contains(body, "My Course") || !strings.Contains(body, "Season 1") {
		t.Errorf("series page = %d", code)
	}
	_, season := getBody(t, h, "/tv/season/?series=local-1&season=1")
	i1, i2, i10 := strings.Index(season, "Lecture 1<"), strings.Index(season, "Lecture 2<"), strings.Index(season, "Lecture 10<")
	if i1 < 0 || i2 < 0 || i10 < 0 || !(i1 < i2 && i2 < i10) {
		t.Errorf("season page episode names/order wrong: %d %d %d", i1, i2, i10)
	}
	if !strings.Contains(season, "My Course") || strings.Contains(season, "Series local-1") {
		t.Error("season page doesn't name the show")
	}
	// Poster: the placeholder, never a 404.
	rec = httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/art/tv/poster/local-1", nil))
	if rec.Code != http.StatusFound || !strings.HasSuffix(rec.Header().Get("Location"), tvPosterPlaceholder) {
		t.Errorf("poster = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Recently Added, and Continue Watching once Lecture 2 is half watched.
	added, err := h.recentTVSeries(ctx, allLibraries, tvRecentlyAddedQuery, 18)
	if err != nil || len(added) != 1 || added[0].SeriesID != "local-1" || added[0].Name != "My Course" {
		t.Errorf("Recently Added = %+v, %v", added, err)
	}
	if _, err := h.db.Exec("INSERT INTO tv_playback_progress (file_id, position_seconds, duration_seconds, completed, updated_at) VALUES (?, 600, 3000, 0, datetime('now'))", l2); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{"Continue Watching": tvContinueWatchingQuery, "Recently Watched": tvRecentlyWatchedQuery} {
		rows, err := h.recentTVSeries(ctx, allLibraries, q, 18)
		if err != nil || len(rows) != 1 || rows[0].SeriesID != "local-1" || rows[0].SeasonNumber != 1 || rows[0].Name != "My Course" {
			t.Errorf("%s = %+v, %v", name, rows, err)
		}
	}
	if s := h.loadHomeStats(ctx, 0); s.Series != 1 || s.Episodes != 3 {
		t.Errorf("home stats = %d series, %d episodes", s.Series, s.Episodes)
	}

	// Up Next walks the lectures in order.
	if prev, next := h.findAdjacentEpisode(ctx, "local-1", 1, "2", l2); prev != l1 || next != l10 {
		t.Errorf("Up Next from Lecture 2 = prev %d next %d, want %d %d", prev, next, l1, l10)
	}
	// The player names the show and the lecture, and offers no subtitle search.
	_, player := getBody(t, h, "/tv/player?file="+strconv.FormatInt(l2, 10))
	if !strings.Contains(player, "My Course") || !strings.Contains(player, "Lecture 2") {
		t.Error("the player doesn't name the show and lecture")
	}
	if strings.Contains(player, `data-os-enabled="1"`) {
		t.Error("the player offers OpenSubtitles for a local show")
	}
	req := httptest.NewRequest(http.MethodGet, "/tv/subtitles/search?file="+strconv.FormatInt(l2, 10), nil)
	if _, _, _, ok := h.tvIdentityForSubtitles(req, l2); ok {
		t.Error("a local show's file has an OpenSubtitles identity")
	}
	// The series-scoped forms accept a local id.
	if !validSeriesID("local-1") || !validSeriesID("1399") || validSeriesID("local-x") || validSeriesID("") {
		t.Error("validSeriesID")
	}
}

// A title group (files that had SxxEyy but aren't on TMDB) keeps its episodes.
func TestKeepATitleGroupAsALocalShow(t *testing.T) {
	h := newLocalShowsHandler(t)
	lib := tvLib(t, h)
	var ids []int64
	for ep := 1; ep <= 2; ep++ {
		id := unidentifiedFile(t, h, lib, "/tv/Web Show/Web Show S01E0"+strconv.Itoa(ep)+".mp4")
		if _, err := h.db.Exec("UPDATE tv_series_identities SET guessed_title='Web Show', season_number=1, episode_numbers_csv=? WHERE file_id=?", strconv.Itoa(ep), id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, body := getBody(t, h, "/tv/match/review"); !strings.Contains(body, `action="/tv/match/keep"`) {
		t.Fatal("the title group has no Keep button")
	}
	req := httptest.NewRequest(http.MethodPost, "/tv/match/keep", strings.NewReader("guessed_title=web+show"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.tvMatchKeep(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"series_id":"local-1"`) {
		t.Fatalf("keep = %d %s", rec.Code, rec.Body.String())
	}
	var eps string
	if err := h.db.QueryRow("SELECT group_concat(episode_numbers_csv) FROM (SELECT episode_numbers_csv FROM tv_series_identities WHERE series_id='local-1' ORDER BY file_id)").Scan(&eps); err != nil || eps != "1,2" {
		t.Errorf("episodes = %q, %v", eps, err)
	}
	// Nothing left: a second press is a 404, not a second show.
	rec = httptest.NewRecorder()
	h.tvMatchKeep(rec, req.Clone(req.Context()))
	if rec.Code != http.StatusNotFound {
		t.Errorf("second keep = %d, want 404", rec.Code)
	}
}
