package tvscan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hespera/internal/bookscan"
)

// A local show is TV that TMDB doesn't know: a lecture series, a home-made
// documentary, a run of archive films. Its files carry ordinary matched
// identities — status 'matched', so every episode, season, resume and Up Next
// query already admits them — with provider 'local' and a text series id
// "local-<n>". The text id is deliberate: anything that treats a series id as a
// TMDB number (strconv.Atoi, an id > 0 guard) fails closed on it, so no local
// id can ever be sent to TMDB or OpenSubtitles by a caller that forgot to ask.
const (
	LocalProvider     = "local"
	LocalSeriesPrefix = "local-"

	// methodLocalOrder marks an episode number KeepLocal assigned from the file
	// order, as opposed to one parsed from the file name; only these are
	// renumbered when a later keep adds files to the show.
	methodLocalOrder = "local_order"
	methodLocal      = "local"
)

// IsLocalSeries reports whether a series id names a local show.
func IsLocalSeries(id string) bool {
	n, ok := strings.CutPrefix(id, LocalSeriesPrefix)
	if !ok || n == "" {
		return false
	}
	v, err := strconv.Atoi(n)
	return err == nil && v > 0 && strconv.Itoa(v) == n
}

// ErrNothingToKeep is returned when none of the given files is an unmatched
// episode file (all matched, skipped, extras or gone).
var ErrNothingToKeep = errors.New("no unmatched files to keep")

// keepMu serialises KeepLocal: the next free id is read and then written, and
// two concurrent keeps must never be handed the same one.
var keepMu sync.Mutex

// KeepLocal makes the given unmatched files one local show called name, or adds
// them to the local show already called that, and returns its series id.
//
// A file keeps a season and episode parsed from its name. One without (no
// SxxEyy, or a date-named daily) goes in its parsed season, else season 1, and
// is numbered after that season's parsed episodes in natural file-name order
// ("Lecture 2" before "Lecture 10"). Only unmatched, non-extra files are taken,
// so a keep can never overwrite a TMDB match or a skip.
func KeepLocal(ctx context.Context, db *sql.DB, name string, fileIDs []int64) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("a local show needs a name")
	}
	keepMu.Lock()
	defer keepMu.Unlock()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	type cand struct {
		id     int64
		season int
		epCSV  string
	}
	var cands []cand
	for _, id := range fileIDs {
		var c cand
		err := tx.QueryRowContext(ctx, `
SELECT i.file_id, i.season_number, i.episode_numbers_csv
FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
WHERE i.file_id = ? AND i.status = 'unmatched' AND f.is_extra = 0`, id).Scan(&c.id, &c.season, &c.epCSV)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return "", ErrNothingToKeep
	}

	var seriesID string
	err = tx.QueryRowContext(ctx, `
SELECT series_id FROM tv_series_identities
WHERE provider = ? AND status = 'matched' AND lower(guessed_title) = lower(?)
LIMIT 1`, LocalProvider, name).Scan(&seriesID)
	if errors.Is(err, sql.ErrNoRows) {
		var next int64
		if err := tx.QueryRowContext(ctx, `
SELECT COALESCE(MAX(CAST(substr(series_id, ?) AS INTEGER)), 0) + 1
FROM tv_series_identities WHERE provider = ?`, len(LocalSeriesPrefix)+1, LocalProvider).Scan(&next); err != nil {
			return "", err
		}
		seriesID = LocalSeriesPrefix + strconv.FormatInt(next, 10)
		// A new id starts with no art. An id is reused once its last show is
		// gone (undone or pruned), and that show's poster row would otherwise
		// dress this one; the orphaned file is the thumbs sweep's.
		if _, err := tx.ExecContext(ctx, `DELETE FROM tv_series_art WHERE tmdb_series_id = ?`, seriesID); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, c := range cands {
		season, epCSV, method := c.season, c.epCSV, methodLocal
		if season < 0 || epCSV == "" {
			if season < 0 {
				season = 1
			}
			epCSV, method = "", methodLocalOrder
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE tv_series_identities SET
  status = 'matched', provider = ?, series_id = ?, guessed_title = ?,
  season_number = ?, episode_numbers_csv = ?,
  match_confidence = 1.0, match_method = ?, matched_at = ?
WHERE file_id = ? AND status = 'unmatched'`,
			LocalProvider, seriesID, name, season, epCSV, method, now, c.id); err != nil {
			return "", fmt.Errorf("keep file %d: %w", c.id, err)
		}
	}

	if err := renumberLocalOrder(ctx, tx, seriesID); err != nil {
		return "", err
	}
	return seriesID, tx.Commit()
}

// renumberLocalOrder numbers a local show's order-assigned episodes, season by
// season, after the highest episode number parsed from a file name, in natural
// file-name order. Progress is keyed by file, so renumbering never moves a
// resume point or a ✓.
func renumberLocalOrder(ctx context.Context, tx *sql.Tx, seriesID string) error {
	rows, err := tx.QueryContext(ctx, `
SELECT i.file_id, f.abs_path, i.season_number, i.episode_numbers_csv, i.match_method
FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
WHERE i.series_id = ? AND i.status = 'matched'`, seriesID)
	if err != nil {
		return err
	}
	type row struct {
		id   int64
		base string
	}
	parsedMax := map[int]int{}
	ordered := map[int][]row{}
	for rows.Next() {
		var r row
		var p, csv, method string
		var season int
		if err := rows.Scan(&r.id, &p, &season, &csv, &method); err != nil {
			rows.Close()
			return err
		}
		if method == methodLocalOrder {
			r.base = filepath.Base(p)
			ordered[season] = append(ordered[season], r)
			continue
		}
		for _, s := range strings.Split(csv, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > parsedMax[season] {
				parsedMax[season] = n
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for season, rs := range ordered {
		sort.SliceStable(rs, func(i, j int) bool {
			if rs[i].base != rs[j].base {
				return bookscan.NaturalLess(rs[i].base, rs[j].base)
			}
			return rs[i].id < rs[j].id
		})
		for k, r := range rs {
			if _, err := tx.ExecContext(ctx,
				"UPDATE tv_series_identities SET episode_numbers_csv = ? WHERE file_id = ?",
				strconv.Itoa(parsedMax[season]+k+1), r.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// LocalEpisodeTitle is a local episode's display name: its file name without
// the extension, with underscores read as spaces and a trailing bracketed
// tag with no space in it dropped — the archive id Free shows puts on a
// Prelinger film ("1946 - Doctor in Industry [Doctorin1946]"), or a release
// tag ("[1080p]").
func LocalEpisodeTitle(absPath string) string {
	base := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
	if m := trailingTag.FindStringIndex(base); m != nil && m[0] > 0 {
		base = base[:m[0]]
	}
	return strings.TrimSpace(strings.ReplaceAll(base, "_", " "))
}

// trailingTag is a " [tag]" ending a file name, the tag holding no space.
var trailingTag = regexp.MustCompile(`\s+\[[^\]\s]+\]$`)
