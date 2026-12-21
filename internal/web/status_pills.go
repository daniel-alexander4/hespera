package web

import (
	"context"
	"strings"
	"time"

	"hespera/internal/tmdb"
)

// Status pills (v0.84.0, Dan's design): a season, an episode or a show carries
// at most two one-word pills — one saying where it is in its airing, one saying
// whether you have it — and nothing at all when there is nothing to act on. The
// counts and dates go on the line under the card, never into a pill, so every
// pill is one short word that reads from across the room.
//
//	time:  New (last episode aired within releaseWindowTV and something is
//	       missing) · Airing (started, more to come) · Upcoming (not started,
//	       dated) · TBA (not started, no date)
//	have:  Missing (none of what aired) · Partial (some of it)
//	show:  Returning · Ended · Canceled · Upcoming (TMDB's status), then
//	       New · Missing · Complete (whether you have every aired episode)
type pill struct {
	Kind  string // CSS modifier: status-pill--<Kind>
	Label string
}

var (
	pillNew       = pill{"new", "New"}
	pillAiring    = pill{"airing", "Airing"}
	pillUpcoming  = pill{"upcoming", "Upcoming"}
	pillTBA       = pill{"tba", "TBA"}
	pillMissing   = pill{"missing", "Missing"}
	pillPartial   = pill{"partial", "Partial"}
	pillComplete  = pill{"complete", "Complete"}
	pillReturning = pill{"returning", "Returning"}
	pillEnded     = pill{"ended", "Ended"}
	pillCanceled  = pill{"canceled", "Canceled"}
)

// pills keeps the non-empty ones, time pill first.
func pills(ps ...pill) []pill {
	var out []pill
	for _, p := range ps {
		if p.Label != "" {
			out = append(out, p)
		}
	}
	return out
}

// showStatusPill is TMDB's status as one word; "" for a local show or a status
// TMDB hasn't given.
func showStatusPill(status string) pill {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "returning series":
		return pillReturning
	case "ended":
		return pillEnded
	case "canceled", "cancelled":
		return pillCanceled
	case "in production", "planned", "pilot":
		return pillUpcoming
	}
	return pill{}
}

// recentlyAired: the date is yesterday or up to releaseWindowTV days before —
// the Recently released row's window, so a "New" pill and a card in that row
// always agree.
func recentlyAired(date string, today time.Time) bool {
	d, ok := parseAirDate(date, today)
	if !ok {
		return false
	}
	n := -daysUntil(d, today)
	return n >= 1 && n <= releaseWindowTV
}

// seasonFact is what the show-level pill needs to know about one season, from
// either source: the saved season lists (the show page, factsFromCaches) or the
// releases table counted in SQL (the TV grid, seriesCardPills). Both feed the
// one rule, showHavePill.
type seasonFact struct {
	number     int
	date       string // the season's own air date, from the show's season list
	listed     bool   // its episodes are known
	anyOwned   bool   // a file of this season is here
	aired      int    // listed episodes that have aired
	missingNew int    // ...of them not here, aired within releaseWindowTV
	missingOld int    // ...of them not here, aired before that
}

// showHavePill is the show's second pill: New when an episode you don't have
// aired within releaseWindowTV, else Missing when any aired episode (or a whole
// aired season with no list and nothing here) isn't here, else Complete when
// every aired season's episodes are known and all here; "" when it can't be
// told (a season with files but no list).
func showHavePill(facts []seasonFact, today time.Time) pill {
	missingNew, missingOld, known, anyAired := false, false, true, false
	for _, s := range facts {
		if s.number <= 0 {
			continue
		}
		if !s.listed {
			if s.anyOwned {
				known = false // some of it is here, how much can't be told
				continue
			}
			if airStateOf(s.date, today) != airAired {
				continue
			}
			anyAired = true
			if recentlyAired(s.date, today) {
				missingNew = true
			} else {
				missingOld = true
			}
			continue
		}
		if s.aired > 0 {
			anyAired = true
		}
		missingNew = missingNew || s.missingNew > 0
		missingOld = missingOld || s.missingOld > 0
	}
	switch {
	case missingNew:
		return pillNew
	case missingOld:
		return pillMissing
	case known && anyAired:
		return pillComplete
	}
	return pill{}
}

// factsFromCaches builds the show page's facts from the saved season lists.
func factsFromCaches(show tmdb.TVShow, caches map[int]tmdb.TVSeason, owned map[int]map[int]bool, today time.Time) []seasonFact {
	var out []seasonFact
	for _, s := range show.Seasons {
		f := seasonFact{number: s.SeasonNumber, date: s.AirDate, anyOwned: len(owned[s.SeasonNumber]) > 0}
		if eps := numbered(caches[s.SeasonNumber]); len(eps) > 0 {
			f.listed = true
			for _, e := range eps {
				if airStateOf(e.AirDate, today) != airAired {
					continue
				}
				f.aired++
				switch {
				case owned[s.SeasonNumber][e.EpisodeNumber]:
				case recentlyAired(e.AirDate, today):
					f.missingNew++
				default:
					f.missingOld++
				}
			}
		}
		out = append(out, f)
	}
	return out
}

// seriesCardPills gives each TMDB show on a grid page its two pills: the
// status and season dates from the show's saved copy, and per season the
// releases table's aired episodes counted against the files here — in SQL, so
// a page costs a row per season rather than per episode (counting in Go read
// every episode row: 4.3 ms for danlap's 9 shows). A show the sweep hasn't
// reached has no releases rows; its seasons then read as unlisted, which says
// Missing only for an aired season with nothing here and otherwise nothing.
func (h *Handler) seriesCardPills(ctx context.Context, rows []tvSeriesRow) {
	var ids []string
	idx := map[string]int{}
	for i, r := range rows {
		if r.SeriesID == "" || strings.HasPrefix(r.SeriesID, "local-") {
			continue
		}
		idx[r.SeriesID] = i
		ids = append(ids, r.SeriesID)
	}
	if len(ids) == 0 {
		return
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	keys := make([]any, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		keys[i] = "show:" + id
		args[i] = id
	}

	status := map[string]string{}
	facts := map[string]map[int]*seasonFact{}
	for id, e := range h.loadShowFacts(ctx, ids) {
		status[id] = e.status
		facts[id] = map[int]*seasonFact{}
		for sn, date := range e.seasons {
			facts[id][sn] = &seasonFact{number: sn, date: date}
		}
	}

	today := h.today()
	todayS := today.Format("2006-01-02")
	windowS := today.AddDate(0, 0, -releaseWindowTV).Format("2006-01-02")
	type count struct{ all, recent int }
	aired := map[string]map[int]count{}
	if q, err := h.db.QueryContext(ctx, `
SELECT owner_id, season_number, COUNT(*), SUM(release_date >= ?) FROM releases
WHERE kind = 'episode' AND owner_id IN (`+ph+`) AND release_date < ?
GROUP BY owner_id, season_number`, append(append([]any{windowS}, args...), todayS)...); err == nil {
		for q.Next() {
			var id string
			var sn int
			var c count
			if q.Scan(&id, &sn, &c.all, &c.recent) == nil {
				if aired[id] == nil {
					aired[id] = map[int]count{}
				}
				aired[id][sn] = c
			}
		}
		q.Close()
	}
	// Of those, the ones a matched file covers: own is every (show, season,
	// episode) a file covers — the SQL twin of ownedEpisodeSets' parse of
	// episode_numbers_csv ("3" or "3,4") — each looked up in releases by its
	// key (CROSS JOIN keeps that order; +release_date keeps the planner off
	// the date index).
	have := map[string]map[int]count{}
	if q, err := h.db.QueryContext(ctx, `
WITH own AS (
  SELECT DISTINCT i.series_id AS sid, i.season_number AS sn, CAST(j.value AS INTEGER) AS en
  FROM tv_series_identities i,
       json_each(CASE WHEN json_valid('[' || i.episode_numbers_csv || ']')
                      THEN '[' || i.episode_numbers_csv || ']' ELSE '[]' END) j
  WHERE i.status = 'matched' AND i.season_number > 0 AND i.series_id IN (`+ph+`)
)
SELECT o.sid, o.sn, COUNT(*), SUM(r.release_date >= ?)
FROM own o CROSS JOIN releases r
  ON r.kind = 'episode' AND r.owner_id = o.sid AND r.item_id = 0
 AND r.season_number = o.sn AND r.episode_number = o.en
WHERE +r.release_date < ?
GROUP BY o.sid, o.sn`, append(append([]any{}, args...), windowS, todayS)...); err == nil {
		for q.Next() {
			var id string
			var sn int
			var c count
			if q.Scan(&id, &sn, &c.all, &c.recent) == nil {
				if have[id] == nil {
					have[id] = map[int]count{}
				}
				have[id][sn] = c
			}
		}
		q.Close()
	}
	// A season is listed when the releases table holds any of its episodes,
	// aired or not.
	if q, err := h.db.QueryContext(ctx, `
SELECT DISTINCT owner_id, season_number FROM releases
WHERE kind = 'episode' AND owner_id IN (`+ph+`)`, args...); err == nil {
		for q.Next() {
			var id string
			var sn int
			if q.Scan(&id, &sn) != nil {
				continue
			}
			if f := facts[id][sn]; f != nil {
				a, o := aired[id][sn], have[id][sn]
				f.listed = true
				f.aired = a.all
				f.missingNew = a.recent - o.recent
				f.missingOld = (a.all - a.recent) - (o.all - o.recent)
			}
		}
		q.Close()
	}
	if q, err := h.db.QueryContext(ctx, `
SELECT DISTINCT series_id, season_number FROM tv_series_identities
WHERE status = 'matched' AND season_number > 0 AND series_id IN (`+ph+`)`, args...); err == nil {
		for q.Next() {
			var id string
			var sn int
			if q.Scan(&id, &sn) != nil {
				continue
			}
			if f := facts[id][sn]; f != nil {
				f.anyOwned = true
			}
		}
		q.Close()
	}
	for _, id := range ids {
		var fs []seasonFact
		for _, f := range facts[id] {
			fs = append(fs, *f)
		}
		rows[idx[id]].Pills = pills(showStatusPill(status[id]), showHavePill(fs, today))
		rows[idx[id]].PillInfo = pillInfoURL(id, 0)
	}
}

// showFactsEntry is the part of a show's saved TMDB copy the grid's pills read.
type showFactsEntry struct {
	fetched string
	status  string
	seasons map[int]string // season number → its air date
}

// loadShowFacts reads each show's status and season dates. Parsing a saved
// copy costs most of a grid page (1.7 ms for danlap's 9 shows — one long-running
// show's copy is 14 KB), so a parse is kept until the copy's fetched_at changes;
// only the fetched_at column is read per view.
func (h *Handler) loadShowFacts(ctx context.Context, ids []string) map[string]showFactsEntry {
	out := make(map[string]showFactsEntry, len(ids))
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	keys := make([]any, len(ids))
	for i, id := range ids {
		keys[i] = "show:" + id
	}
	fetched := map[string]string{}
	if q, err := h.db.QueryContext(ctx, `
SELECT substr(entity_key, 6), fetched_at FROM tv_series_metadata_cache
WHERE lang = 'en' AND entity_key IN (`+ph+`)`, keys...); err == nil {
		for q.Next() {
			var id, at string
			if q.Scan(&id, &at) == nil {
				fetched[id] = at
			}
		}
		q.Close()
	}
	var stale []any
	h.showFactsMu.Lock()
	for id, at := range fetched {
		if e, ok := h.showFacts[id]; ok && e.fetched == at {
			out[id] = e
		} else {
			stale = append(stale, "show:"+id)
		}
	}
	h.showFactsMu.Unlock()
	if len(stale) == 0 {
		return out
	}
	fresh := map[string]showFactsEntry{}
	ph = strings.TrimSuffix(strings.Repeat("?,", len(stale)), ",")
	if q, err := h.db.QueryContext(ctx, `
SELECT substr(c.entity_key, 6), c.fetched_at, COALESCE(json_extract(c.payload_json, '$.status'), ''),
       COALESCE(json_extract(s.value, '$.season_number'), -1), COALESCE(json_extract(s.value, '$.air_date'), '')
FROM tv_series_metadata_cache c LEFT JOIN json_each(c.payload_json, '$.seasons') s
WHERE c.lang = 'en' AND c.entity_key IN (`+ph+`)`, stale...); err == nil {
		for q.Next() {
			var id, at, st, date string
			var sn int
			if q.Scan(&id, &at, &st, &sn, &date) != nil {
				continue
			}
			e, ok := fresh[id]
			if !ok {
				e = showFactsEntry{fetched: at, status: st, seasons: map[int]string{}}
			}
			if sn >= 0 {
				e.seasons[sn] = date
			}
			fresh[id] = e
		}
		q.Close()
	}
	h.showFactsMu.Lock()
	if h.showFacts == nil {
		h.showFacts = map[string]showFactsEntry{}
	}
	for id, e := range fresh {
		h.showFacts[id] = e
		out[id] = e
	}
	h.showFactsMu.Unlock()
	return out
}
