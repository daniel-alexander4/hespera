package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"hespera/internal/tmdb"
)

// Recently released: home's row of what came out lately for what the user
// owns, but isn't in the library. TV is an episode of an owned TMDB show that
// aired in the last releaseWindowTV days; films are a film in an owned film's
// TMDB collection released in the last releaseWindowMovies days and owned
// nowhere. Only the user's own libraries count as owning the show or film the
// row follows (Free Resources never feeds it).
//
// The dates come from the TMDB caches, copied into the releases table so home
// reads one indexed range instead of parsing every season blob (41.8 ms on a
// household's 323 seasons). Whether the user has an item is checked when the
// row is read, so a finished download drops off at once. The table is kept
// fresh by release_sweep, which a home view starts at most once per
// releaseSweepEvery.

const (
	releaseWindowTV     = 30  // days
	releaseWindowMovies = 180 // days
	releaseSweepEvery   = 24 * time.Hour
	collectionMaxAge    = 14 * 24 * time.Hour
	releaseSweepMarker  = "releases:swept"
)

// Owned TMDB shows and matched films in the user's own libraries.
const (
	ownedShowsQuery = `
SELECT DISTINCT i.series_id FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
WHERE i.status = 'matched' AND i.provider = 'tmdb' AND i.series_id != ''/*libscope*/`
	ownedFilmsQuery = `
SELECT DISTINCT CAST(f.tmdb_id AS TEXT) FROM movie_files f
WHERE f.match_status = 'matched' AND f.tmdb_id > 0/*libscope*/`

	// The same two tests for one releases row r, as correlated EXISTS: home
	// checks only the rows in its date window (a handful) through the series_id
	// index, where IN (ownedShowsQuery) read every file row on each view —
	// 12 ms of a 22 ms row on a household's 3,946 episodes.
	ownsShowOfRow = `EXISTS (SELECT 1 FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
WHERE i.series_id = r.owner_id AND i.status = 'matched' AND i.provider = 'tmdb'/*libscope*/)`
	ownsFilmOfRow = `EXISTS (SELECT 1 FROM movie_files f
WHERE f.tmdb_id = CAST(r.owner_id AS INTEGER) AND f.match_status = 'matched'/*libscope*/)`
)

type releaseRow struct {
	itemID          int
	season, episode int
	title, date     string
	poster, group   string
}

// replaceReleases swaps one owner's rows for rows, in one transaction, so a date
// TMDB moved never leaves the old row behind.
func (h *Handler) replaceReleases(ctx context.Context, kind, owner string, rows []releaseRow) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM releases WHERE kind = ? AND owner_id = ?", kind, owner); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `
INSERT OR REPLACE INTO releases (kind, owner_id, item_id, season_number, episode_number, title, release_date, poster_path, group_name)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			kind, owner, r.itemID, r.season, r.episode, r.title, r.date, r.poster, r.group); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// rebuildShowReleases copies every dated, numbered episode of a show's saved
// seasons into the releases table, with the show's name (group_name) and
// poster path, so home reads no show blob.
func (h *Handler) rebuildShowReleases(ctx context.Context, seriesID string) error {
	show, _ := h.loadShowBlob(ctx, seriesID)
	var rows []releaseRow
	for sn, season := range h.loadSeasonCaches(ctx, seriesID) {
		if sn <= 0 {
			continue
		}
		for _, e := range numbered(season) {
			if e.AirDate == "" {
				continue
			}
			rows = append(rows, releaseRow{season: sn, episode: e.EpisodeNumber, title: e.Name, date: e.AirDate,
				group: show.Name, poster: show.PosterPath})
		}
	}
	return h.replaceReleases(ctx, "episode", seriesID, rows)
}

// filmCollection is the collection an owned film's saved details name, if any.
func (h *Handler) filmCollection(ctx context.Context, filmID string) (*tmdb.CollectionRef, bool) {
	var blob string
	if h.db.QueryRowContext(ctx,
		"SELECT payload_json FROM movie_metadata_cache WHERE entity_key = ?", "movie:"+filmID).Scan(&blob) != nil {
		return nil, false
	}
	var m tmdb.Movie
	if json.Unmarshal([]byte(blob), &m) != nil {
		return nil, false
	}
	return m.BelongsToCollection, m.BelongsToCollection != nil
}

// rebuildFilmReleases copies the dated films of an owned film's collection
// (itself excluded) into the releases table; a standalone film gets none.
func (h *Handler) rebuildFilmReleases(ctx context.Context, filmID string) error {
	var rows []releaseRow
	if col, ok := h.filmCollection(ctx, filmID); ok {
		var blob string
		var parts []tmdb.RelatedTitle
		if h.db.QueryRowContext(ctx, "SELECT payload_json FROM movie_metadata_cache WHERE entity_key = ?",
			fmt.Sprintf("collection:%d", col.ID)).Scan(&blob) == nil {
			_ = json.Unmarshal([]byte(blob), &parts)
		}
		self, _ := strconv.Atoi(filmID)
		for _, p := range parts {
			if p.ID == self || p.ID <= 0 || p.ReleaseDate == "" {
				continue
			}
			rows = append(rows, releaseRow{itemID: p.ID, title: p.DisplayTitle(), date: p.ReleaseDate,
				poster: p.PosterPath, group: col.Name})
		}
	}
	return h.replaceReleases(ctx, "movie", filmID, rows)
}

// ownedIDs runs one of the owned-* queries over the user's own libraries.
func (h *Handler) ownedIDs(ctx context.Context, query string) ([]string, error) {
	q, args := ownLibraries.scoped(query)
	rows, err := h.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// cacheAge is how long ago a cache row was written; ok=false when it is absent.
func (h *Handler) cacheAge(ctx context.Context, table, key string) (time.Duration, bool) {
	var secs float64
	if h.db.QueryRowContext(ctx,
		"SELECT (julianday('now') - julianday(fetched_at)) * 86400 FROM "+table+" WHERE entity_key = ?", key,
	).Scan(&secs) != nil {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}

// runReleaseSweep is the release_sweep job: bring each owned show's and film's
// TMDB copy up to date where it is old, rebuild its rows, and drop the rows of
// whatever is no longer owned. One item failing is logged and the rest go on;
// the job fails at the end with the count.
func (h *Handler) runReleaseSweep(ctx context.Context, m *tmdb.Matcher) error {
	shows, err := h.ownedIDs(ctx, ownedShowsQuery)
	if err != nil {
		return err
	}
	films, err := h.ownedIDs(ctx, ownedFilmsQuery)
	if err != nil {
		return err
	}
	failed, refreshed, collections := 0, 0, 0
	fail := func(kind, id string, err error) {
		failed++
		slog.Warn("release sweep", "kind", kind, "id", id, "err", err)
	}
	for _, id := range shows {
		if err := ctx.Err(); err != nil {
			return err
		}
		sid, err := strconv.Atoi(id)
		if err != nil || sid <= 0 {
			continue
		}
		show, _ := h.loadShowBlob(ctx, id)
		if age, ok := h.cacheAge(ctx, "tv_series_metadata_cache", "show:"+id); !ok || age > scheduleMaxAge(show.Status) {
			refreshed++
			if err := h.refreshShowSchedule(ctx, m, sid); err != nil {
				fail("show", id, err)
			}
		} else if err := h.rebuildShowReleases(ctx, id); err != nil {
			fail("show", id, err)
		}
	}
	for _, id := range films {
		if err := ctx.Err(); err != nil {
			return err
		}
		fid, err := strconv.Atoi(id)
		if err != nil || fid <= 0 {
			continue
		}
		if !h.movieCollectionFetched(ctx, fid) {
			collections++
			if err := m.FetchMovieCollection(ctx, fid); err != nil {
				fail("film", id, err)
			}
		} else if col, ok := h.filmCollection(ctx, id); ok {
			if age, ok := h.cacheAge(ctx, "movie_metadata_cache", fmt.Sprintf("collection:%d", col.ID)); !ok || age > collectionMaxAge {
				collections++
				if err := m.RefreshCollection(ctx, col.ID); err != nil {
					fail("collection", strconv.Itoa(col.ID), err)
				}
			}
		}
		if err := h.rebuildFilmReleases(ctx, id); err != nil {
			fail("film", id, err)
		}
	}
	for kind, query := range map[string]string{"episode": ownedShowsQuery, "movie": ownedFilmsQuery} {
		q, args := ownLibraries.scoped(query)
		if _, err := h.db.ExecContext(ctx,
			"DELETE FROM releases WHERE kind = ? AND owner_id NOT IN ("+q+")", append([]any{kind}, args...)...); err != nil {
			fail(kind, "prune", err)
		}
	}
	var n int
	_ = h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM releases").Scan(&n)
	slog.Info("release sweep done", "shows", len(shows), "refreshed", refreshed,
		"films", len(films), "collections", collections, "rows", n, "failed", failed)
	if failed > 0 {
		return fmt.Errorf("release sweep: %d of %d items failed", failed, len(shows)+len(films))
	}
	return nil
}

// maybeSweepReleases starts release_sweep from a home view when the last one
// began more than releaseSweepEvery ago (or never). The marker is written first,
// so a failing TMDB costs one job a day, not one per view.
func (h *Handler) maybeSweepReleases(ctx context.Context) {
	if h.effectiveTMDBKey(ctx) == "" {
		return
	}
	if age, ok := h.cacheAge(ctx, "tv_series_metadata_cache", releaseSweepMarker); ok && age < releaseSweepEvery {
		return
	}
	if _, err := h.db.ExecContext(ctx, `
INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json, fetched_at)
VALUES (?, 'en', '{}', datetime('now'))
ON CONFLICT(entity_key, lang) DO UPDATE SET fetched_at=excluded.fetched_at, updated_at=datetime('now')`,
		releaseSweepMarker); err != nil {
		return
	}
	h.enqueueMetaFetch(ctx, "releases:sweep", "release_sweep", h.runReleaseSweep)
}

// releaseItem is one card in the Recently released row.
type releaseItem struct {
	Kind      string // "tv" | "movie"
	Title     string
	Label     string // "S04E03 aired yesterday", "Released Dec 1"
	Sub       string // films: "New in The Matrix Collection"
	Href      string
	SeriesID  string // shows: the show and the season Href opens
	Season    int
	PosterURL string
	Hotlink   bool // a TMDB poster for a film not in the library
	Pills     []pill
	PillInfo  string // the pill's popup (status_info.go): a show's season, or the film
	date      string
}

// releasedWhen names a past day: "yesterday", "Friday" within the week, else
// "Dec 12" (with the year when it isn't this one).
func releasedWhen(d, today time.Time) string {
	switch n := -daysUntil(d, today); {
	case n == 1:
		return "yesterday"
	case n > 1 && n < 7:
		return d.Weekday().String()
	case d.Year() == today.Year():
		return d.Format("Jan 2")
	}
	return d.Format("Jan 2, 2006")
}

// loadRecentlyReleased builds the row, newest first, at most limit cards.
func (h *Handler) loadRecentlyReleased(ctx context.Context, limit int) []releaseItem {
	today := h.today()
	yesterday := today.AddDate(0, 0, -1).Format("2006-01-02")
	items := h.recentEpisodes(ctx, today.AddDate(0, 0, -releaseWindowTV).Format("2006-01-02"), yesterday, today)
	items = append(items, h.recentFilms(ctx, today.AddDate(0, 0, -releaseWindowMovies).Format("2006-01-02"), yesterday, today)...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].date > items[j].date })
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

func (h *Handler) recentEpisodes(ctx context.Context, from, to string, today time.Time) []releaseItem {
	q, args := ownLibraries.scoped(`
SELECT r.owner_id, r.season_number, r.episode_number, r.release_date, r.group_name, r.poster_path FROM releases r
WHERE r.kind = 'episode' AND r.release_date BETWEEN ? AND ?
  AND ` + ownsShowOfRow + `
ORDER BY r.release_date DESC, r.season_number DESC, r.episode_number DESC
LIMIT 500`)
	rows, err := h.db.QueryContext(ctx, q, append([]any{from, to}, args...)...)
	if err != nil {
		slog.Warn("home: load recently released tv failed", "err", err)
		return nil
	}
	type ep struct {
		season, episode int
		date            string
	}
	var order []string
	byShow := map[string][]ep{}
	names, posters := map[string]string{}, map[string]string{}
	for rows.Next() {
		var id, name, poster string
		var e ep
		if rows.Scan(&id, &e.season, &e.episode, &e.date, &name, &poster) != nil {
			continue
		}
		if _, seen := byShow[id]; !seen {
			order = append(order, id)
			names[id], posters[id] = name, poster
		}
		byShow[id] = append(byShow[id], e)
	}
	rows.Close()
	owned := h.ownedEpisodeSets(ctx, order)
	var out []releaseItem
	for _, id := range order {
		var eps []ep // newest first
		for _, e := range byShow[id] {
			if !owned[id][e.season][e.episode] {
				eps = append(eps, e)
			}
		}
		if len(eps) == 0 {
			continue
		}
		latest := eps[0]
		d, _ := parseAirDate(latest.date, today)
		when := releasedWhen(d, today)
		oldest := eps[len(eps)-1]
		var label string
		switch {
		case len(eps) == 1 && latest.episode == 1:
			label = fmt.Sprintf("Season %d premiered %s", latest.season, when)
		case len(eps) == 1:
			label = fmt.Sprintf("S%02dE%02d aired %s", latest.season, latest.episode, when)
		case oldest.episode == 1 && oldest.season == latest.season:
			label = fmt.Sprintf("Season %d · %d new episodes", latest.season, len(eps))
		default:
			label = fmt.Sprintf("%d new episodes, latest %s", len(eps), when)
		}
		name := names[id]
		if name == "" {
			name = "TMDB " + id
		}
		it := releaseItem{Kind: "tv", Title: name, Label: label, date: latest.date,
			Href:     fmt.Sprintf("/tv/season/?series=%s&season=%d", id, latest.season),
			SeriesID: id, Season: latest.season,
			Pills: pills(pillNew), PillInfo: pillInfoURL(id, latest.season)}
		if posters[id] != "" {
			it.PosterURL = "/art/tv/poster/" + id
		}
		out = append(out, it)
	}
	return out
}

func (h *Handler) recentFilms(ctx context.Context, from, to string, today time.Time) []releaseItem {
	q, args := ownLibraries.scoped(`
SELECT r.owner_id, r.item_id, r.title, r.release_date, r.poster_path, r.group_name FROM releases r
WHERE r.kind = 'movie' AND r.release_date BETWEEN ? AND ?
  AND ` + ownsFilmOfRow + `
  AND NOT EXISTS (SELECT 1 FROM movie_files m WHERE m.match_status = 'matched' AND m.tmdb_id = r.item_id)
ORDER BY r.release_date DESC, r.item_id
LIMIT 100`)
	rows, err := h.db.QueryContext(ctx, q, append([]any{from, to}, args...)...)
	if err != nil {
		slog.Warn("home: load recently released films failed", "err", err)
		return nil
	}
	defer rows.Close()
	seen := map[int]bool{}
	var out []releaseItem
	for rows.Next() {
		var owner, title, date, poster, group string
		var item int
		if rows.Scan(&owner, &item, &title, &date, &poster, &group) != nil || seen[item] {
			continue
		}
		seen[item] = true
		d, _ := parseAirDate(date, today)
		it := releaseItem{Kind: "movie", Title: title, Label: "Released " + releasedWhen(d, today),
			Href: "/movie/" + owner, date: date, Pills: pills(pillNew), PillInfo: filmPillInfoURL(item)}
		if group != "" {
			it.Sub = "New in " + group
		}
		if strings.HasPrefix(poster, "/") {
			it.PosterURL, it.Hotlink = tmdbPosterBase+poster, true
		}
		out = append(out, it)
	}
	return out
}
