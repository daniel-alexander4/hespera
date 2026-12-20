package tmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
)

// RefreshSchedule re-reads a still-airing show's details and the episode lists
// whose dates can still change, so the series page's air dates don't freeze at
// match time (they did: danlap's copies were six months old). It fetches the
// show, every season that has no saved episode list (a season announced since
// the match, or one matching never needed), and the two highest-numbered
// seasons (where new episodes and moved dates land). No images: a new season's
// card falls back to the series poster.
//
// A season that fails is logged and the rest still land; the call then returns
// an error so the job reads failed.
func (m *Matcher) RefreshSchedule(ctx context.Context, showID int) error {
	show, err := m.client.FetchTVShow(ctx, showID)
	if err != nil {
		return fmt.Errorf("refresh show %d: %w", showID, err)
	}
	if err := m.putCache(ctx, fmt.Sprintf("show:%d", showID), show); err != nil {
		return fmt.Errorf("save show %d: %w", showID, err)
	}
	seasons := scheduleSeasons(show.Seasons, m.cachedSeasons(ctx, showID))
	failed := 0
	for _, sn := range seasons {
		season, err := m.client.FetchTVSeason(ctx, showID, sn)
		if err != nil {
			slog.Warn("tv schedule refresh: season", "show", showID, "season", sn, "err", err)
			failed++
			continue
		}
		if err := m.putCache(ctx, fmt.Sprintf("show:%d:season:%d", showID, sn), season); err != nil {
			slog.Warn("tv schedule refresh: save season", "show", showID, "season", sn, "err", err)
			failed++
			continue
		}
		m.cacheEpisodes(ctx, showID, sn, season.Episodes)
	}
	slog.Info("tv schedule refreshed", "show", showID, "status", show.Status, "seasons", len(seasons), "failed", failed)
	if failed > 0 {
		return fmt.Errorf("refresh show %d: %d of %d seasons failed", showID, failed, len(seasons))
	}
	return nil
}

// scheduleSeasons picks which seasons a refresh re-reads: every numbered season
// (specials excluded) with no saved episode list, plus the two highest-numbered
// ones. Ascending, no repeats.
func scheduleSeasons(seasons []TVSeason, cached map[int]bool) []int {
	var nums []int
	for _, s := range seasons {
		if s.SeasonNumber > 0 {
			nums = append(nums, s.SeasonNumber)
		}
	}
	sort.Ints(nums)
	pick := map[int]bool{}
	for i, n := range nums {
		if !cached[n] || i >= len(nums)-2 {
			pick[n] = true
		}
	}
	out := make([]int, 0, len(pick))
	for _, n := range nums {
		if pick[n] {
			out = append(out, n)
			delete(pick, n)
		}
	}
	return out
}

// cachedSeasons is the set of a show's seasons that have a saved episode list
// (`show:<id>:season:<n>`; the per-episode keys below it are not seasons).
func (m *Matcher) cachedSeasons(ctx context.Context, showID int) map[int]bool {
	prefix := fmt.Sprintf("show:%d:season:", showID)
	out := map[int]bool{}
	rows, err := m.db.QueryContext(ctx,
		"SELECT entity_key FROM tv_series_metadata_cache WHERE lang='en' AND entity_key GLOB ? AND entity_key NOT GLOB ?",
		prefix+"*", prefix+"*:*")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if rows.Scan(&key) != nil {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(key, prefix)); err == nil {
			out[n] = true
		}
	}
	return out
}

// putCache upserts one metadata blob, stamping fetched_at now.
func (m *Matcher) putCache(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx, `
INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json, fetched_at)
VALUES (?, 'en', ?, datetime('now'))
ON CONFLICT(entity_key, lang) DO UPDATE SET
  payload_json=excluded.payload_json,
  fetched_at=excluded.fetched_at,
  updated_at=datetime('now')
`, key, string(b))
	return err
}
