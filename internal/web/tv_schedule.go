package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"hespera/internal/tmdb"
)

// Air dates: what TMDB says about episodes and seasons not in the library yet.
// Every "has it aired" answer is worked out here, from the cached air_date and
// today's date at render time, never stored: a saved "next episode" would go
// stale the day it airs, and danlap's cached copies were six months old.

type airState int

const (
	airAired       airState = iota // dated before today
	airUpcoming                    // dated today or later
	airUnscheduled                 // no date announced
)

// today is the server's current calendar day at midnight. Handler.clock (nil →
// time.Now) is the one source, so tests pin a date.
func (h *Handler) today() time.Time {
	now := time.Now
	if h.clock != nil {
		now = h.clock
	}
	t := now()
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// parseAirDate reads TMDB's YYYY-MM-DD in today's location.
func parseAirDate(s string, today time.Time) (time.Time, bool) {
	d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), today.Location())
	return d, err == nil
}

// airStateOf is the one classifier. An episode dated today has not aired yet:
// it airs tonight, and reads as such until tomorrow.
func airStateOf(date string, today time.Time) airState {
	d, ok := parseAirDate(date, today)
	if !ok {
		return airUnscheduled
	}
	if d.Before(today) {
		return airAired
	}
	return airUpcoming
}

// daysUntil counts calendar days from today to d (rounded, so a DST change
// in between doesn't shift it).
func daysUntil(d, today time.Time) int {
	return int(math.Round(d.Sub(today).Hours() / 24))
}

// airsWhen says when a date today or later is: "today", "tomorrow", a weekday
// within the week, "Fri, Mar 6" within the year, "Mar 6, 2027" after.
func airsWhen(d, today time.Time) string {
	switch n := daysUntil(d, today); {
	case n <= 0:
		return "today"
	case n == 1:
		return "tomorrow"
	case n < 7:
		return d.Format("Monday")
	case d.Year() == today.Year():
		return d.Format("Mon, Jan 2")
	default:
		return d.Format("Jan 2, 2006")
	}
}

// episodeAirLabel is the badge for an episode not in the library that hasn't
// aired: "Airs Friday", or "Date not announced". Empty for an aired one.
func episodeAirLabel(date string, today time.Time) string {
	switch airStateOf(date, today) {
	case airUpcoming:
		d, _ := parseAirDate(date, today)
		return "Airs " + airsWhen(d, today)
	case airUnscheduled:
		return "Date not announced"
	}
	return ""
}

// airNote is a page's count line: "2 episodes missing from your library · 3
// not aired yet". Empty when both are zero.
func airNote(missing, notAired int, unit string) string {
	plural := func(n int) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", unit)
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case missing > 0 && notAired > 0:
		return fmt.Sprintf("%s missing from your library · %d not aired yet", plural(missing), notAired)
	case missing > 0:
		return plural(missing) + " missing from your library"
	case notAired > 0:
		return plural(notAired) + " not aired yet"
	}
	return ""
}

// loadShowBlob reads a show's cached TMDB details.
func (h *Handler) loadShowBlob(ctx context.Context, seriesID string) (tmdb.TVShow, bool) {
	var show tmdb.TVShow
	var payload string
	if h.db.QueryRowContext(ctx,
		"SELECT payload_json FROM tv_series_metadata_cache WHERE entity_key=? AND lang='en'",
		"show:"+seriesID).Scan(&payload) != nil {
		return show, false
	}
	return show, json.Unmarshal([]byte(payload), &show) == nil
}

// loadSeasonCaches reads every saved season of a show (`show:<id>:season:<n>`,
// not the per-episode keys under it), by season number.
func (h *Handler) loadSeasonCaches(ctx context.Context, seriesID string) map[int]tmdb.TVSeason {
	out := map[int]tmdb.TVSeason{}
	if seriesID == "" || strings.ContainsAny(seriesID, "*?[") {
		return out
	}
	prefix := "show:" + seriesID + ":season:"
	rows, err := h.db.QueryContext(ctx,
		"SELECT entity_key, payload_json FROM tv_series_metadata_cache WHERE lang='en' AND entity_key GLOB ? AND entity_key NOT GLOB ?",
		prefix+"*", prefix+"*:*")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, payload string
		if rows.Scan(&key, &payload) != nil {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(key, prefix))
		if err != nil {
			continue
		}
		var s tmdb.TVSeason
		if json.Unmarshal([]byte(payload), &s) == nil {
			out[n] = s
		}
	}
	return out
}

// numbered returns a season's real episodes (number > 0) in episode order.
func numbered(s tmdb.TVSeason) []tmdb.TVEpisode {
	var eps []tmdb.TVEpisode
	for _, e := range s.Episodes {
		if e.EpisodeNumber > 0 {
			eps = append(eps, e)
		}
	}
	sort.Slice(eps, func(i, j int) bool { return eps[i].EpisodeNumber < eps[j].EpisodeNumber })
	return eps
}

// earliestUpcoming is a season's first episode dated today or later, by date
// then number.
func earliestUpcoming(s tmdb.TVSeason, today time.Time) (tmdb.TVEpisode, bool) {
	var best tmdb.TVEpisode
	found := false
	for _, e := range numbered(s) {
		if airStateOf(e.AirDate, today) != airUpcoming {
			continue
		}
		if !found || e.AirDate < best.AirDate {
			best, found = e, true
		}
	}
	return best, found
}

// decorateSeasonRows sets each season card's air state.
//
// A season with no files: a saved episode list decides — none aired → it is
// coming (dated by its first dated episode, else the season's own date); some
// aired → Missing plus "A of N aired"; all aired → Missing. With no list, the
// season's own date decides.
//
// A season with files: its next unaired episode, if any, as "Next: Ep 9 · Friday".
func decorateSeasonRows(rows []tvSeasonRow, show tmdb.TVShow, caches map[int]tmdb.TVSeason, today time.Time) {
	seasonDate := map[int]string{}
	for _, s := range show.Seasons {
		seasonDate[s.SeasonNumber] = s.AirDate
	}
	for i := range rows {
		r := &rows[i]
		c, hasList := caches[r.SeasonNumber]
		eps := numbered(c)
		if !r.Missing {
			if e, ok := earliestUpcoming(c, today); ok {
				d, _ := parseAirDate(e.AirDate, today)
				r.NextLabel = fmt.Sprintf("Next: Ep %d · %s", e.EpisodeNumber, capitalize(airsWhen(d, today)))
			}
			continue
		}
		if hasList && len(eps) > 0 {
			aired := 0
			for _, e := range eps {
				if airStateOf(e.AirDate, today) == airAired {
					aired++
				}
			}
			switch {
			case aired == 0:
				date := seasonDate[r.SeasonNumber]
				if e, ok := earliestUpcoming(c, today); ok {
					date = e.AirDate
				}
				r.setComing(date, today)
			case aired < len(eps):
				r.AiredOf = fmt.Sprintf("%d of %d aired", aired, len(eps))
			}
			continue
		}
		if airStateOf(seasonDate[r.SeasonNumber], today) != airAired {
			r.setComing(seasonDate[r.SeasonNumber], today)
		}
	}
}

// setComing marks a season not started: "Coming Friday", "Premieres today", or
// "Date not announced".
func (r *tvSeasonRow) setComing(date string, today time.Time) {
	r.Upcoming = true
	d, ok := parseAirDate(date, today)
	switch {
	case !ok || d.Before(today):
		r.Unscheduled = true
		r.AirLabel = "Date not announced"
	case daysUntil(d, today) <= 0:
		r.AirLabel = "Premieres today"
	default:
		r.AirLabel = "Coming " + airsWhen(d, today)
	}
}

// seriesNextLine is the series page's schedule line: the earliest unaired
// episode across the saved seasons ("Next episode: S03E07 “Title”, Thursday"),
// else the earliest season that hasn't started and has a date ("Season 5
// premieres Mar 6, 2027"), else "".
func seriesNextLine(show tmdb.TVShow, caches map[int]tmdb.TVSeason, today time.Time) string {
	var best tmdb.TVEpisode
	bestSeason := 0
	for sn, c := range caches {
		if sn <= 0 {
			continue
		}
		e, ok := earliestUpcoming(c, today)
		if !ok {
			continue
		}
		if bestSeason == 0 || e.AirDate < best.AirDate ||
			(e.AirDate == best.AirDate && (sn < bestSeason || (sn == bestSeason && e.EpisodeNumber < best.EpisodeNumber))) {
			best, bestSeason = e, sn
		}
	}
	if bestSeason > 0 {
		d, _ := parseAirDate(best.AirDate, today)
		line := fmt.Sprintf("Next episode: S%02dE%02d", bestSeason, best.EpisodeNumber)
		if best.Name != "" && best.Name != fmt.Sprintf("Episode %d", best.EpisodeNumber) {
			line += " “" + best.Name + "”"
		}
		return line + ", " + airsWhen(d, today)
	}
	var next *tmdb.TVSeason
	for i := range show.Seasons {
		s := &show.Seasons[i]
		if s.SeasonNumber <= 0 || airStateOf(s.AirDate, today) != airUpcoming {
			continue
		}
		if next == nil || s.AirDate < next.AirDate {
			next = s
		}
	}
	if next == nil {
		return ""
	}
	name := next.Name
	if name == "" {
		name = fmt.Sprintf("Season %d", next.SeasonNumber)
	}
	d, _ := parseAirDate(next.AirDate, today)
	return name + " premieres " + airsWhen(d, today)
}

// nextEpisodeAfter finds the episode right after (season, ep): the season's
// next numbered episode in its saved list, else the next season's first — from
// its saved list, or from the show's season list (episode 1 airs on the season's
// date). False when the current season has no saved list (whether more episodes
// follow is unknown) or nothing follows.
func nextEpisodeAfter(show tmdb.TVShow, caches map[int]tmdb.TVSeason, season, ep int) (sn int, e tmdb.TVEpisode, ok bool) {
	c, hasList := caches[season]
	if !hasList {
		return 0, e, false
	}
	for _, x := range numbered(c) {
		if x.EpisodeNumber > ep {
			return season, x, true
		}
	}
	next := 0
	nextDate := ""
	for _, s := range show.Seasons {
		if s.SeasonNumber > season && (next == 0 || s.SeasonNumber < next) {
			next, nextDate = s.SeasonNumber, s.AirDate
		}
	}
	for n := range caches {
		if n > season && (next == 0 || n < next) {
			next, nextDate = n, ""
		}
	}
	if next == 0 {
		return 0, e, false
	}
	if eps := numbered(caches[next]); len(eps) > 0 {
		return next, eps[0], true
	}
	return next, tmdb.TVEpisode{EpisodeNumber: 1, AirDate: nextDate}, true
}

// lastOwnedEpisode is the highest (season, episode) among a series' matched
// files, specials excluded.
func (h *Handler) lastOwnedEpisode(ctx context.Context, seriesID string) (season, ep int, ok bool) {
	rows, err := h.db.QueryContext(ctx, `
SELECT season_number, episode_numbers_csv FROM tv_series_identities
WHERE series_id = ? AND status = 'matched' AND season_number > 0`, seriesID)
	if err != nil {
		return 0, 0, false
	}
	defer rows.Close()
	for rows.Next() {
		var sn int
		var csv sql.NullString
		if rows.Scan(&sn, &csv) != nil {
			continue
		}
		for _, p := range strings.Split(csv.String, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n <= 0 {
				continue
			}
			if sn > season || (sn == season && n > ep) {
				season, ep, ok = sn, n, true
			}
		}
	}
	return season, ep, ok
}

// Continue Watching for a caught-up show: the episode right after the last one
// owned is shown from caughtUpBefore days before it airs until caughtUpAfter
// days after (then the card goes until the file arrives, when the show is
// continuable again).
const (
	caughtUpBefore = 14
	caughtUpAfter  = 7
)

// caughtUpLabel is a caught-up show's Continue Watching line — "New episode
// Friday", "New episode today", or "New episode out" — or "" outside the window.
func (h *Handler) caughtUpLabel(ctx context.Context, seriesID string, show tmdb.TVShow, today time.Time) string {
	season, ep, ok := h.lastOwnedEpisode(ctx, seriesID)
	if !ok {
		return ""
	}
	_, next, ok := nextEpisodeAfter(show, h.loadSeasonCaches(ctx, seriesID), season, ep)
	if !ok {
		return ""
	}
	d, ok := parseAirDate(next.AirDate, today)
	if !ok {
		return ""
	}
	switch n := daysUntil(d, today); {
	case n >= 0 && n <= caughtUpBefore:
		return "New episode " + airsWhen(d, today)
	case n < 0 && n >= -caughtUpAfter:
		return "New episode out"
	}
	return ""
}

// playerNextAirs is what the player's end card says when there is no next file
// but the episode right after this one hasn't aired ("Fri, Mar 6"); "" otherwise.
func (h *Handler) playerNextAirs(ctx context.Context, seriesID string, season int, epCSV string) string {
	ep := 0
	for _, p := range strings.Split(epCSV, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n > ep {
			ep = n
		}
	}
	if ep <= 0 || season <= 0 {
		return ""
	}
	show, _ := h.loadShowBlob(ctx, seriesID)
	_, next, ok := nextEpisodeAfter(show, h.loadSeasonCaches(ctx, seriesID), season, ep)
	if !ok {
		return ""
	}
	today := h.today()
	if airStateOf(next.AirDate, today) != airUpcoming {
		return ""
	}
	d, _ := parseAirDate(next.AirDate, today)
	return airsWhen(d, today)
}

// Schedule refresh: a still-airing show's cached details are re-read in the
// background when they are older than scheduleMaxAge, at most once per
// scheduleRetry (an attempt marker), so a failing TMDB never starts a job per
// page view.
const (
	scheduleMaxAge = 7 * 24 * time.Hour
	scheduleRetry  = 24 * time.Hour
)

func scheduleMarker(sid int) string { return fmt.Sprintf("show:%d:schedule_checked", sid) }

// stillAiring reports whether a show's status can still bring new episodes.
func stillAiring(status string) bool {
	return status != "Ended" && status != "Canceled"
}

// maybeRefreshSchedule enqueues a tv_schedule_refresh for a stale, still-airing
// TMDB show. Best-effort: no key, a local show, or a fresh copy → nothing.
func (h *Handler) maybeRefreshSchedule(ctx context.Context, seriesID, status string) {
	sid, err := strconv.Atoi(seriesID)
	if err != nil || sid <= 0 || !stillAiring(status) || h.effectiveTMDBKey(ctx) == "" {
		return
	}
	var stale int
	if h.db.QueryRowContext(ctx, `
SELECT (julianday('now') - julianday(s.fetched_at)) * 86400 > ?
   AND COALESCE((SELECT (julianday('now') - julianday(m.fetched_at)) * 86400 > ?
                 FROM tv_series_metadata_cache m WHERE m.entity_key = ? AND m.lang = 'en'), 1)
FROM tv_series_metadata_cache s WHERE s.entity_key = ? AND s.lang = 'en'`,
		scheduleMaxAge.Seconds(), scheduleRetry.Seconds(), scheduleMarker(sid), "show:"+seriesID,
	).Scan(&stale) != nil || stale != 1 {
		return
	}
	if _, err := h.db.ExecContext(ctx, `
INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json, fetched_at)
VALUES (?, 'en', '{}', datetime('now'))
ON CONFLICT(entity_key, lang) DO UPDATE SET fetched_at=excluded.fetched_at, updated_at=datetime('now')`,
		scheduleMarker(sid)); err != nil {
		return
	}
	h.enqueueMetaFetch(ctx, fmt.Sprintf("schedule:%d", sid), "tv_schedule_refresh",
		func(ctx context.Context, m *tmdb.Matcher) error { return m.RefreshSchedule(ctx, sid) })
}
