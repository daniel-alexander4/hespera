package web

// Tidy names (Dan, 2026-12-21: "fix all of the file/folder names and metadata
// on the files to clean them up without losing any history … do this
// automatically when new media is added"). A matched episode, film or track is
// moved to the name internal/organize gives it, and its row is pointed at the
// new path in the same step, so nothing is rescanned and every play, place,
// match and playlist stays with it. A music title the file name supplied loses
// its leading track number, written into the file's own tags (never over a
// tag the file already has). Every move is logged in organize_moves by batch
// (the job id), so `hescli organize undo <batch>` puts a run back.
//
// Run by hand over a whole library (`hescli organize <id> [--apply]`), or,
// with organize_enabled on, after each scan chain's match over the files added
// since the setting was switched on (organize_since: the highest row id of
// each table at that moment).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"hespera/internal/music"
	"hespera/internal/organize"
	"hespera/internal/scan"
	"hespera/internal/tvscan"
)

const (
	organizeEnabledKey = "organize_enabled"
	organizeSinceKey   = "organize_since"
)

var (
	errOrganizeUnsupported = errors.New("tidy names works on music, TV and movie libraries")
	errOrganizeFree        = errors.New("a Free Resources library keeps the names its files were added with")
)

// Why a file keeps its name.
const (
	skipUnmatched = "not matched"
	skipLocal     = "local show"
	skipExtra     = "extra"
	skipNoDetails = "no details saved yet"
	skipUnknown   = "unknown artist or album"
	skipCollision = "another file wants that name"
	skipExists    = "name already taken"
	skipNumbering = "seasons don't match TMDB's"
	skipEpisode   = "episode not in TMDB's list"
	skipYear      = "year doesn't match TMDB's"
	skipKept      = "kept by request"
)

// yearsDisagree reports that a file's own name gives a year TMDB's title is
// more than a year away from: a match made by title alone (Monty Python's The
// Meaning of Life, 1983, matched to a 2009 film), whose name would be wrong. A
// year either side is a festival date or another country's release. Only a match
// Hespera made is doubted, never one the user picked.
func yearsDisagree(own, tmdb int, picked bool) bool {
	return !picked && own > 0 && tmdb > 0 && (own-tmdb > 1 || tmdb-own > 1)
}

// organizeTables are the tables a library type's files live in.
var organizeTables = map[string]string{"music": "music_tracks", "tv": "tv_series_files", "movies": "movie_files"}

// videoTables have seek-bar sprites keyed by path.
var videoTables = map[string]bool{"tv_series_files": true, "movie_files": true}

type orgItem struct {
	RowID     int64  `json:"id"`
	From      string `json:"from"`
	To        string `json:"to,omitempty"`
	Skip      string `json:"skip,omitempty"`
	FillTitle string `json:"fill_title,omitempty"`
	FillTrack int    `json:"fill_track,omitempty"`
	album     int64
	mtime     int64
	size      int64
}

// moves reports whether the item changes name.
func (it orgItem) moves() bool { return it.Skip == "" && it.To != "" && it.To != it.From }

type orgPlan struct {
	LibraryID int64          `json:"library_id"`
	Root      string         `json:"root"`
	Type      string         `json:"type"`
	Items     []orgItem      `json:"items"`
	Moves     int            `json:"moves"`
	Tidy      int            `json:"tidy"`
	Fills     int            `json:"fills"`
	Skipped   map[string]int `json:"skipped"`
	table     string
	kept      []orgItem // music rows below the baseline: they stay, and keep their folders
}

type orgResult struct {
	Moved, Failed, Filled, FillFailed, Sidecars, Sprites, Followed, LeftBehind int
}

func (h *Handler) effectiveOrganizeEnabled(ctx context.Context) bool {
	return h.appSetting(ctx, organizeEnabledKey) == "1"
}

// organizeBaseline records, when the setting is switched on, the highest row
// id of each table: the automatic run only ever touches rows above it, so
// switching it on never renames the files already there.
func (h *Handler) organizeBaseline(ctx context.Context) error {
	since := map[string]int64{}
	for _, t := range organizeTables {
		var n sql.NullInt64
		if err := h.db.QueryRowContext(ctx, "SELECT MAX(id) FROM "+t).Scan(&n); err != nil {
			return err
		}
		since[t] = n.Int64
	}
	b, _ := json.Marshal(since)
	_, err := h.db.ExecContext(ctx,
		"INSERT INTO app_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		organizeSinceKey, string(b))
	return err
}

// organizeSince is the baseline, or ok=false when there is none (the setting
// was never switched on here).
func (h *Handler) organizeSince(ctx context.Context) (map[string]int64, bool) {
	var since map[string]int64
	if json.Unmarshal([]byte(h.appSetting(ctx, organizeSinceKey)), &since) != nil {
		return nil, false
	}
	return since, true
}

// planOrganize works out every file's tidy name. onlyNew limits it to the
// rows added since the baseline (the automatic run).
func (h *Handler) planOrganize(ctx context.Context, libID int64, onlyNew bool) (*orgPlan, error) {
	p := &orgPlan{LibraryID: libID, Skipped: map[string]int{}}
	var coll string
	if err := h.db.QueryRowContext(ctx, "SELECT type, root_path, collection FROM libraries WHERE id=?", libID).
		Scan(&p.Type, &p.Root, &coll); err != nil {
		return nil, err
	}
	p.table = organizeTables[p.Type]
	if p.table == "" {
		return nil, errOrganizeUnsupported
	}
	if coll != "" {
		return nil, errOrganizeFree
	}
	var minID int64
	if onlyNew {
		since, ok := h.organizeSince(ctx)
		if !ok {
			return p, nil
		}
		minID = since[p.table]
	}
	var err error
	switch p.Type {
	case "tv":
		err = h.planTV(ctx, p, minID)
	case "movies":
		err = h.planMovies(ctx, p, minID)
	case "music":
		err = h.planMusic(ctx, p, minID)
	}
	if err != nil {
		return nil, err
	}
	checkTargets(p)
	p.tally()
	return p, nil
}

// tally counts the plan's moves, tidy files, fills and skips.
func (p *orgPlan) tally() {
	p.Moves, p.Tidy, p.Fills, p.Skipped = 0, 0, 0, map[string]int{}
	for _, it := range p.Items {
		switch {
		case it.Skip != "":
			p.Skipped[it.Skip]++
		case it.moves():
			p.Moves++
		default:
			p.Tidy++
		}
		if it.Skip == "" && it.FillTitle != "" {
			p.Fills++
		}
	}
}

// keepNames leaves the files listed alone: no move, no tag fill. (Plex,
// for one, files the history of an item it has not matched under that
// item, which it replaces when the file's name changes.)
func (p *orgPlan) keepNames(keep map[string]bool) {
	if len(keep) == 0 {
		return
	}
	for i := range p.Items {
		if it := &p.Items[i]; it.Skip == "" && keep[it.From] && (it.moves() || it.FillTitle != "") {
			it.Skip = skipKept
		}
	}
	p.tally()
}

// keepSet reads the request's keep values: the paths of files to leave
// alone (a path that names no file in the library matches nothing).
func keepSet(r *http.Request) map[string]bool {
	keep := map[string]bool{}
	for _, k := range r.Form["keep"] {
		keep[filepath.Clean(strings.TrimSpace(k))] = true
	}
	return keep
}

func (h *Handler) planTV(ctx context.Context, p *orgPlan, minID int64) error {
	rows, err := h.db.QueryContext(ctx, `
SELECT f.id, f.abs_path, f.mtime_unix, f.file_size_bytes, f.is_extra,
       COALESCE(i.status,''), COALESCE(i.provider,''), COALESCE(i.series_id,''),
       COALESCE(i.season_number,-1), COALESCE(i.episode_numbers_csv,''), COALESCE(i.match_method,'')
FROM tv_series_files f LEFT JOIN tv_series_identities i ON i.file_id = f.id
WHERE f.library_id = ? ORDER BY f.id`, p.LibraryID)
	if err != nil {
		return err
	}
	type tvRow struct {
		it                       orgItem
		extra                    bool
		status, provider, series string
		season                   int
		csv, method              string
	}
	var list []tvRow
	for rows.Next() {
		var r tvRow
		if err := rows.Scan(&r.it.RowID, &r.it.From, &r.it.mtime, &r.it.size, &r.extra,
			&r.status, &r.provider, &r.series, &r.season, &r.csv, &r.method); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type show struct {
		name     string
		year     int
		listed   map[int]bool           // TMDB's seasons; empty when the details list none
		episodes map[int]map[int]string // a saved season's episodes and their titles
		renumber bool                   // a file sits in a season TMDB doesn't list
	}
	shows := map[string]*show{}
	matched := func(r tvRow) bool {
		return !r.extra && r.provider == "tmdb" && r.status == "matched" && r.season >= 0 && r.csv != ""
	}
	for _, r := range list {
		if !matched(r) || shows[r.series] != nil {
			continue
		}
		blob, _ := h.loadShowBlob(ctx, r.series)
		s := &show{name: blob.Name, listed: map[int]bool{}, episodes: map[int]map[int]string{}}
		if len(blob.FirstAirDate) >= 4 {
			s.year, _ = strconv.Atoi(blob.FirstAirDate[:4])
		}
		for _, season := range blob.Seasons {
			s.listed[season.SeasonNumber] = true
		}
		for n, season := range h.loadSeasonCaches(ctx, r.series) {
			titles := map[int]string{}
			for _, e := range season.Episodes {
				titles[e.EpisodeNumber] = e.Name
			}
			s.episodes[n] = titles
		}
		shows[r.series] = s
	}
	// A show whose files use seasons TMDB doesn't list is numbered another
	// way (the BBC's series 1-16 matched to the Channel 4 entry's 1-9): a
	// name built from TMDB would be wrong for every file of it, so none of
	// it moves. Specials are often numbered loosely and count only against
	// their own file.
	for _, r := range list {
		if s := shows[r.series]; matched(r) && r.season > 0 && len(s.listed) > 0 && !s.listed[r.season] {
			s.renumber = true
		}
	}
	for _, r := range list {
		if r.it.RowID <= minID {
			continue
		}
		it := r.it
		eps := parseEpisodeCSV(r.csv)
		s := shows[r.series]
		switch {
		case r.extra:
			it.Skip = skipExtra
		case r.provider == "local":
			it.Skip = skipLocal
		case !matched(r) || len(eps) == 0:
			it.Skip = skipUnmatched
		case s.name == "":
			it.Skip = skipNoDetails
		case s.renumber:
			it.Skip = skipNumbering
		case yearsDisagree(showFolderYear(it.From), s.year, r.method == "manual"):
			it.Skip = skipYear
		case len(s.listed) > 0 && !s.listed[r.season]:
			it.Skip = skipEpisode
		default:
			// An episode a saved season doesn't list is one TMDB numbers
			// differently; with no saved season there is nothing to check.
			if titles, ok := s.episodes[r.season]; ok {
				for _, e := range eps {
					if _, listed := titles[e]; !listed {
						it.Skip = skipEpisode
					}
				}
			}
			if it.Skip == "" {
				rel := organize.TV(s.name, s.year, r.season, eps, s.episodes[r.season][eps[0]], filepath.Ext(it.From))
				it.To = filepath.Join(p.Root, filepath.FromSlash(rel))
			}
		}
		p.Items = append(p.Items, it)
	}
	return nil
}

// showFolderYear is the year in the name of the show's folder, 0 when it has none.
func showFolderYear(path string) int {
	if id := tvscan.IdentifyFile(path); id != nil {
		return id.Year
	}
	return 0
}

func parseEpisodeCSV(csv string) []int {
	var out []int
	for _, s := range strings.Split(csv, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n >= 0 {
			out = append(out, n)
		}
	}
	return out
}

func (h *Handler) planMovies(ctx context.Context, p *orgPlan, minID int64) error {
	rows, err := h.db.QueryContext(ctx, `
SELECT id, abs_path, mtime_unix, file_size_bytes, is_extra, tmdb_id, match_status, year, match_source
FROM movie_files WHERE library_id = ? ORDER BY id`, p.LibraryID)
	if err != nil {
		return err
	}
	type movieRow struct {
		it     orgItem
		extra  bool
		tmdbID int
		status string
		year   int
		source string
	}
	var list []movieRow
	var ids []int
	for rows.Next() {
		var r movieRow
		if err := rows.Scan(&r.it.RowID, &r.it.From, &r.it.mtime, &r.it.size, &r.extra, &r.tmdbID, &r.status, &r.year, &r.source); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
		if r.status == "matched" && r.tmdbID > 0 {
			ids = append(ids, r.tmdbID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// films[dir] = the films filed at or below dir, so a folder holding more
	// than one (a folder of the user's own, "Monty Python") is kept and a
	// folder holding one film is that film's own.
	films := map[string]map[string]bool{}
	for _, r := range list {
		if r.extra {
			continue
		}
		key := fmt.Sprintf("row%d", r.it.RowID)
		if r.status == "matched" && r.tmdbID > 0 {
			key = strconv.Itoa(r.tmdbID)
		}
		for d := filepath.Dir(r.it.From); underDir(d, p.Root) && d != p.Root; d = filepath.Dir(d) {
			if films[d] == nil {
				films[d] = map[string]bool{}
			}
			films[d][key] = true
		}
	}
	meta := h.loadMovieMetaSummaries(ctx, ids)
	for _, r := range list {
		if r.it.RowID <= minID {
			continue
		}
		it := r.it
		year, _ := strconv.Atoi(meta[r.tmdbID].year)
		switch {
		case r.extra:
			it.Skip = skipExtra
		case r.status != "matched" || r.tmdbID <= 0:
			it.Skip = skipUnmatched
		case meta[r.tmdbID].title == "":
			it.Skip = skipNoDetails
		case yearsDisagree(r.year, year, r.source == "manual" || r.source == "catalog"):
			it.Skip = skipYear
		default:
			base := filepath.Dir(it.From)
			for base != p.Root && underDir(base, p.Root) && len(films[base]) <= 1 {
				base = filepath.Dir(base)
			}
			it.To = filepath.Join(base, filepath.FromSlash(organize.Movie(meta[r.tmdbID].title, year, filepath.Ext(it.From))))
		}
		p.Items = append(p.Items, it)
	}
	return nil
}

func (h *Handler) planMusic(ctx context.Context, p *orgPlan, minID int64) error {
	rows, err := h.db.QueryContext(ctx, `
SELECT t.id, t.abs_path, t.title, t.track_no, t.disc_no, t.album_id,
       a.title, a.year, a.is_compilation, COALESCE(ar.name, ''),
       (SELECT MAX(x.disc_no) FROM music_tracks x WHERE x.album_id = t.album_id),
       (SELECT COUNT(*) FROM music_tracks x WHERE x.album_id = t.album_id)
FROM music_tracks t
JOIN music_albums a ON a.id = t.album_id
LEFT JOIN music_artists ar ON ar.id = a.album_artist_id
WHERE t.library_id = ? ORDER BY t.id`, p.LibraryID)
	if err != nil {
		return err
	}
	type musicRow struct {
		it                orgItem
		title             string
		track, disc, year int
		album, artist     string
		comp              bool
		maxDisc, count    int
	}
	var list []musicRow
	for rows.Next() {
		var r musicRow
		if err := rows.Scan(&r.it.RowID, &r.it.From, &r.title, &r.track, &r.disc, &r.it.album,
			&r.album, &r.year, &r.comp, &r.artist, &r.maxDisc, &r.count); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range list {
		it := r.it
		artist := r.artist
		if r.comp {
			artist = "Various Artists"
		}
		if it.RowID <= minID {
			p.kept = append(p.kept, it)
			continue
		}
		if artist == "" || artist == "Unknown Artist" || r.album == "" || r.album == "Unknown Album" {
			it.Skip = skipUnknown
		} else {
			title, track := r.title, r.track
			stem := strings.TrimSuffix(filepath.Base(it.From), filepath.Ext(it.From))
			if title == stem {
				if tagTitle, err := music.TitleTag(it.From); err == nil && tagTitle == "" {
					if rest, n, ok := organize.StripTrackNumber(title, r.count); ok {
						it.FillTitle, title = rest, rest
						if track <= 0 {
							it.FillTrack, track = n, n
						}
					}
				}
			}
			rel := organize.Music(artist, r.album, r.year, r.disc, r.maxDisc > 1, track, title, filepath.Ext(it.From))
			it.To = filepath.Join(p.Root, filepath.FromSlash(rel))
		}
		p.Items = append(p.Items, it)
	}
	return nil
}

// checkTargets turns a clash into a skip: a name two files want (the first
// keeps it), a name already on disk, and for music a folder that holds, or
// will hold, another album's tracks — a folder per album, or the scanner's
// co-location rule would merge two albums that share a title.
func checkTargets(p *orgPlan) {
	if p.Type == "music" {
		owners := map[string]map[int64]bool{}
		own := func(dir string, album int64) {
			if owners[dir] == nil {
				owners[dir] = map[int64]bool{}
			}
			owners[dir][album] = true
		}
		byAlbum := map[int64][]int{}
		for _, it := range p.kept {
			own(filepath.Dir(it.From), it.album)
		}
		for i, it := range p.Items {
			if it.moves() {
				byAlbum[it.album] = append(byAlbum[it.album], i)
			} else {
				own(filepath.Dir(it.From), it.album)
			}
		}
		albums := make([]int64, 0, len(byAlbum))
		for a := range byAlbum {
			albums = append(albums, a)
		}
		sort.Slice(albums, func(i, j int) bool { return albums[i] < albums[j] })
		for _, a := range albums {
			clash := false
			for _, i := range byAlbum[a] {
				for other := range owners[filepath.Dir(p.Items[i].To)] {
					if other != a {
						clash = true
					}
				}
			}
			for _, i := range byAlbum[a] {
				if clash {
					p.Items[i].Skip = skipCollision
				} else {
					own(filepath.Dir(p.Items[i].To), a)
				}
			}
		}
	}
	claimed := map[string]bool{}
	for i := range p.Items {
		it := &p.Items[i]
		if !it.moves() {
			continue
		}
		if claimed[it.To] {
			it.Skip = skipCollision
			continue
		}
		if _, err := os.Lstat(it.To); err == nil {
			it.Skip = skipExists
			continue
		}
		claimed[it.To] = true
	}
}

// moveNoClobber moves a file or folder to a name that must be free: a file
// is linked (which fails on a taken name) and the old name removed; a folder,
// or a filesystem without links, is renamed after checking the name is free.
func moveNoClobber(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o775); err != nil {
		return err
	}
	if err := os.Link(from, to); err == nil {
		if rerr := os.Remove(from); rerr != nil {
			_ = os.Remove(to)
			return rerr
		}
		return nil
	} else if errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fs.ErrExist
	}
	return os.Rename(from, to)
}

func (h *Handler) recordMove(ctx context.Context, x interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, batch, libID int64, tbl string, rowID int64, from, to string) error {
	_, err := x.ExecContext(ctx,
		"INSERT INTO organize_moves (batch, library_id, tbl, row_id, old_path, new_path) VALUES (?, ?, ?, ?, ?, ?)",
		batch, libID, tbl, rowID, from, to)
	return err
}

// moveRow moves a file and points its row at the new name in one step; if
// the row can't be updated the file goes back. A batch of 0 records nothing
// (an undo).
func (h *Handler) moveRow(ctx context.Context, table string, rowID int64, from, to string, batch, libID int64) error {
	if err := moveNoClobber(from, to); err != nil {
		return err
	}
	err := func() error {
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, "UPDATE "+table+" SET abs_path=? WHERE id=? AND abs_path=?", to, rowID, from)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("%s row %d is no longer at %s", table, rowID, from)
		}
		if batch > 0 {
			if err := h.recordMove(ctx, tx, batch, libID, table, rowID, from, to); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		if back := moveNoClobber(to, from); back != nil {
			slog.Error("organize: row not updated and the file couldn't be put back", "from", from, "to", to, "err", err, "move_back", back)
		} else {
			slog.Warn("organize: move undone, row not updated", "path", from, "err", err)
		}
		return err
	}
	return nil
}

// moveSidecars moves the files named after a video ("Film.en.srt",
// "Film.edl") to the video's new name.
func (h *Handler) moveSidecars(ctx context.Context, from, to string, batch, libID int64) int {
	stem := strings.TrimSuffix(filepath.Base(from), filepath.Ext(from)) + "."
	newStem := strings.TrimSuffix(filepath.Base(to), filepath.Ext(to)) + "."
	entries, err := os.ReadDir(filepath.Dir(from))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, stem) || !sidecarExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		src := filepath.Join(filepath.Dir(from), name)
		dst := filepath.Join(filepath.Dir(to), newStem+name[len(stem):])
		if err := moveNoClobber(src, dst); err != nil {
			slog.Warn("organize: sidecar not moved", "path", src, "err", err)
			continue
		}
		_ = h.recordMove(ctx, h.db, batch, libID, "sidecar", 0, src, dst)
		n++
	}
	return n
}

// runOrganize performs a plan. batch is the job id.
func (h *Handler) runOrganize(ctx context.Context, p *orgPlan, batch int64) orgResult {
	var res orgResult
	var todo []orgItem
	for _, it := range p.Items {
		if it.moves() || (it.Skip == "" && it.FillTitle != "") {
			todo = append(todo, it)
		}
	}
	_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_total=? WHERE id=?", len(todo), batch)
	var scanner *scan.Scanner
	var moved [][2]string
	for i, it := range todo {
		_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=? WHERE id=?", i+1, batch)
		if ctx.Err() != nil {
			break
		}
		if it.FillTitle != "" {
			if scanner == nil {
				scanner = scan.New(h.cfg, h.db)
			}
			err := music.WriteTrackTags(it.From, music.TagWriteFields{Title: it.FillTitle, TrackNo: it.FillTrack})
			if err == nil {
				err = scanner.ScanFiles(ctx, p.LibraryID, []string{it.From})
			}
			if err != nil {
				res.FillFailed++
				slog.Warn("organize: tags not filled", "path", it.From, "err", err)
			} else {
				res.Filled++
			}
		}
		if !it.moves() {
			continue
		}
		if err := h.moveRow(ctx, p.table, it.RowID, it.From, it.To, batch, p.LibraryID); err != nil {
			res.Failed++
			slog.Warn("organize: move failed", "path", it.From, "to", it.To, "err", err)
			continue
		}
		res.Moved++
		moved = append(moved, [2]string{it.From, it.To})
		if videoTables[p.table] {
			res.Sidecars += h.moveSidecars(ctx, it.From, it.To, batch, p.LibraryID)
			res.Sprites += h.moveTrickplay([]movedVideo{{path: it.From, mtime: it.mtime, size: it.size}}, []string{it.From}, it.To)
		}
	}
	h.followLeftovers(ctx, p, moved, batch, &res)
	return res
}

// orgRow is a media row found under a library's root.
type orgRow struct {
	table       string
	id          int64
	extra       bool
	mtime, size int64
}

// followLeftovers moves what a folder held besides its media — cover art,
// .nfo files, an Extras folder — to the folder its media now sit in at the
// same depth, when all of its media went there and none stayed. Then folders
// left empty go.
func (h *Handler) followLeftovers(ctx context.Context, p *orgPlan, moved [][2]string, batch int64, res *orgResult) {
	if len(moved) == 0 {
		return
	}
	rowAt := map[string]orgRow{}
	stayed := map[string]bool{} // folders holding a media row that is not an extra
	for _, t := range freePathTables {
		extraCol := "0"
		if t == "tv_series_files" || t == "movie_files" {
			extraCol = "is_extra"
		}
		where, args := underClause("abs_path", []string{p.Root})
		rows, err := h.db.QueryContext(ctx, "SELECT id, abs_path, "+extraCol+", mtime_unix, file_size_bytes FROM "+t+" WHERE "+where, args...)
		if err != nil {
			slog.Warn("organize: leftovers not moved", "err", err)
			return
		}
		for rows.Next() {
			var r orgRow
			var path string
			if rows.Scan(&r.id, &path, &r.extra, &r.mtime, &r.size) != nil {
				continue
			}
			r.table = t
			rowAt[path] = r
			if !r.extra {
				for d := filepath.Dir(path); d != p.Root && underDir(d, p.Root); d = filepath.Dir(d) {
					stayed[d] = true
				}
			}
		}
		rows.Close()
	}
	var roots []string
	if rows, err := h.db.QueryContext(ctx, "SELECT root_path FROM libraries"); err == nil {
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				roots = append(roots, r)
			}
		}
		rows.Close()
	}
	holdsRoot := func(dir string) bool {
		for _, r := range roots {
			if underDir(r, dir) {
				return true
			}
		}
		return false
	}
	// A folder maps to the folder at the same depth below the root in its
	// media's new paths (doctor who/s3 → Doctor Who (2005)/Season 03, its
	// parent → Doctor Who (2005)); media that disagree, or a new path too
	// shallow to have that folder, leave it unmapped.
	dest := map[string]string{}
	unmapped := map[string]bool{}
	sep := string(filepath.Separator)
	for _, m := range moved {
		relFrom, err1 := filepath.Rel(p.Root, filepath.Dir(m[0]))
		relTo, err2 := filepath.Rel(p.Root, filepath.Dir(m[1]))
		if err1 != nil || err2 != nil || relFrom == "." {
			continue
		}
		from, to := strings.Split(relFrom, sep), strings.Split(relTo, sep)
		if relTo == "." {
			to = nil
		}
		for d := 1; d <= len(from); d++ {
			s := filepath.Join(p.Root, filepath.Join(from[:d]...))
			if d > len(to) {
				unmapped[s] = true
				continue
			}
			t := filepath.Join(p.Root, filepath.Join(to[:d]...))
			if cur, ok := dest[s]; ok && cur != t {
				unmapped[s] = true
			}
			dest[s] = t
		}
	}
	dirs := make([]string, 0, len(dest))
	for d := range dest {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], string(filepath.Separator)) > strings.Count(dirs[j], string(filepath.Separator))
	})
	for _, s := range dirs {
		d := dest[s]
		if unmapped[s] || d == s || underDir(d, s) || stayed[s] {
			continue
		}
		entries, err := os.ReadDir(s)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			src, dst := filepath.Join(s, e.Name()), filepath.Join(d, e.Name())
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
			if e.IsDir() {
				if _, mapped := dest[src]; mapped || holdsRoot(src) {
					continue
				}
				vids := h.videosUnder(ctx, []string{src})
				if err := moveNoClobber(src, dst); err != nil {
					continue
				}
				if _, err := h.repointPrefix(ctx, []string{src}, dst); err != nil {
					_ = moveNoClobber(dst, src)
					slog.Warn("organize: folder put back, rows not updated", "path", src, "err", err)
					continue
				}
				_ = h.recordMove(ctx, h.db, batch, p.LibraryID, "dir", 0, src, dst)
				res.Sprites += h.moveTrickplay(vids, []string{src}, dst)
				res.Followed++
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			if r, ok := rowAt[src]; ok {
				if err := h.moveRow(ctx, r.table, r.id, src, dst, batch, p.LibraryID); err != nil {
					continue
				}
				if videoTables[r.table] {
					res.Sprites += h.moveTrickplay([]movedVideo{{path: src, mtime: r.mtime, size: r.size}}, []string{src}, dst)
				}
			} else {
				if err := moveNoClobber(src, dst); err != nil {
					continue
				}
				_ = h.recordMove(ctx, h.db, batch, p.LibraryID, "file", 0, src, dst)
			}
			res.Followed++
		}
	}
	for _, s := range dirs {
		_ = os.Remove(s) // only when empty
	}
	for _, s := range dirs {
		entries, err := os.ReadDir(s)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if _, isRow := rowAt[filepath.Join(s, e.Name())]; e.Type().IsRegular() && !isRow && !strings.HasPrefix(e.Name(), ".") {
				res.LeftBehind++
			}
		}
	}
}

func underDir(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// organizeLibrary plans and performs a run as job batch, logging the totals.
func (h *Handler) organizeLibrary(ctx context.Context, libID, batch int64, onlyNew bool, keep map[string]bool) error {
	p, err := h.planOrganize(ctx, libID, onlyNew)
	if err != nil {
		return err
	}
	p.keepNames(keep)
	if p.Moves == 0 && p.Fills == 0 {
		slog.Debug("organize: nothing to do", "library", libID, "only_new", onlyNew)
		return nil
	}
	res := h.runOrganize(ctx, p, batch)
	slog.Info("organize: done", "library", libID, "batch", batch, "only_new", onlyNew,
		"moved", res.Moved, "failed", res.Failed, "already_tidy", p.Tidy, "skipped", p.Skipped,
		"tags_filled", res.Filled, "tags_failed", res.FillFailed, "sidecars", res.Sidecars,
		"sprites", res.Sprites, "followed", res.Followed, "left_behind", res.LeftBehind)
	if res.Failed > 0 {
		return fmt.Errorf("%d of %d files couldn't be moved", res.Failed, p.Moves)
	}
	return ctx.Err()
}

// enqueueOrganizeNew chains the automatic run after a scan's match.
func (h *Handler) enqueueOrganizeNew(ctx context.Context, libID int64) {
	if !h.effectiveOrganizeEnabled(ctx) {
		return
	}
	_, _ = h.jobs.EnqueueUnique("organize_new", libID, "system", func(ctx context.Context, jID, libID int64) error {
		if !h.effectiveOrganizeEnabled(ctx) {
			return nil
		}
		return h.organizeLibrary(ctx, libID, jID, true, nil)
	})
}

// undoOrganize puts a batch back, newest move first.
func (h *Handler) undoOrganize(ctx context.Context, batch int64) (restored, failed int, err error) {
	rows, err := h.db.QueryContext(ctx,
		"SELECT id, library_id, tbl, row_id, old_path, new_path FROM organize_moves WHERE batch=? ORDER BY id DESC", batch)
	if err != nil {
		return 0, 0, err
	}
	type mv struct {
		id, lib    int64
		tbl        string
		row        int64
		oldP, newP string
	}
	var list []mv
	for rows.Next() {
		var m mv
		if rows.Scan(&m.id, &m.lib, &m.tbl, &m.row, &m.oldP, &m.newP) == nil {
			list = append(list, m)
		}
	}
	rows.Close()
	emptied := map[string]int64{}
	for _, m := range list {
		var err error
		switch {
		case organizeTableNames[m.tbl]:
			err = h.moveRow(ctx, m.tbl, m.row, m.newP, m.oldP, 0, m.lib)
			if err == nil && videoTables[m.tbl] {
				var mt, sz int64
				_ = h.db.QueryRowContext(ctx, "SELECT mtime_unix, file_size_bytes FROM "+m.tbl+" WHERE id=?", m.row).Scan(&mt, &sz)
				h.moveTrickplay([]movedVideo{{path: m.newP, mtime: mt, size: sz}}, []string{m.newP}, m.oldP)
			}
		case m.tbl == "dir":
			vids := h.videosUnder(ctx, []string{m.newP})
			if err = moveNoClobber(m.newP, m.oldP); err == nil {
				if _, err = h.repointPrefix(ctx, []string{m.newP}, m.oldP); err == nil {
					h.moveTrickplay(vids, []string{m.newP}, m.oldP)
				}
			}
		default:
			err = moveNoClobber(m.newP, m.oldP)
		}
		if err != nil {
			failed++
			slog.Warn("organize: undo failed", "path", m.newP, "err", err)
			continue
		}
		restored++
		_, _ = h.db.ExecContext(ctx, "DELETE FROM organize_moves WHERE id=?", m.id)
		emptied[filepath.Dir(m.newP)] = m.lib
	}
	// Folders the run made and the undo emptied go, up to the library root.
	for d, lib := range emptied {
		var root string
		if h.db.QueryRowContext(ctx, "SELECT root_path FROM libraries WHERE id=?", lib).Scan(&root) != nil {
			continue
		}
		for ; underDir(d, root) && d != root; d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	slog.Info("organize: undone", "batch", batch, "restored", restored, "failed", failed)
	return restored, failed, nil
}

var organizeTableNames = map[string]bool{"music_tracks": true, "tv_series_files": true, "movie_files": true, "photos": true, "books": true, "audiobooks": true}

// --- management endpoints (hescli organize) ---

// mgmtOrganize: GET = the dry run's plan; POST (id, apply=1) = the run, as a
// job whose id is the batch.
func (h *Handler) mgmtOrganize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		jsonError(w, "bad request", http.StatusBadRequest)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, "invalid id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		p, err := h.planOrganize(ctx, id, false)
		if err != nil {
			organizeErr(w, err)
			return
		}
		p.keepNames(keepSet(r))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": p})
	case http.MethodPost:
		if _, err := h.planOrganize(ctx, id, false); err != nil {
			organizeErr(w, err)
			return
		}
		keep := keepSet(r)
		jobID, err := h.jobs.Enqueue("organize", id, "user", func(ctx context.Context, jID, libID int64) error {
			return h.organizeLibrary(ctx, libID, jID, false, keep)
		})
		if err != nil {
			jsonErr(w, 500, "internal server error", "enqueue failed", "handler", "mgmtOrganize", "err", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": jobID,
			"message": fmt.Sprintf("tidying names as job %d (undo: hescli organize undo %d)", jobID, jobID)})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func organizeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		jsonError(w, "library not found", http.StatusNotFound)
	case errors.Is(err, errOrganizeUnsupported), errors.Is(err, errOrganizeFree):
		jsonError(w, err.Error(), http.StatusBadRequest)
	default:
		jsonErr(w, 500, "internal server error", "organize plan failed", "err", err)
	}
}

// mgmtOrganizeUndo: POST batch → a job putting the batch back.
func (h *Handler) mgmtOrganizeUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		jsonError(w, "bad request", http.StatusBadRequest)
		return
	}
	batch, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("batch")), 10, 64)
	if err != nil || batch <= 0 {
		jsonError(w, "invalid batch", http.StatusBadRequest)
		return
	}
	var libID int64
	if err := h.db.QueryRowContext(r.Context(), "SELECT library_id FROM organize_moves WHERE batch=? LIMIT 1", batch).Scan(&libID); err != nil {
		jsonError(w, "no moves recorded for that batch", http.StatusNotFound)
		return
	}
	jobID, err := h.jobs.Enqueue("organize_undo", libID, "user", func(ctx context.Context, jID, _ int64) error {
		_, failed, err := h.undoOrganize(ctx, batch)
		if err == nil && failed > 0 {
			err = fmt.Errorf("%d moves couldn't be put back", failed)
		}
		return err
	})
	if err != nil {
		jsonErr(w, 500, "internal server error", "enqueue failed", "handler", "mgmtOrganizeUndo", "err", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job_id": jobID,
		"message": fmt.Sprintf("putting batch %d back as job %d", batch, jobID)})
}
