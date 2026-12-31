package scan

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"hespera/internal/config"
	"hespera/internal/fsutil"
	"hespera/internal/libroots"
	"hespera/internal/music"
	"hespera/internal/pathguard"
	"hespera/internal/video"
)

type Scanner struct {
	Cfg config.Config
	DB  *sql.DB
	// ShouldYield, when set, is polled by the long loudness sweep: returning
	// true makes it stop early (jobs.ErrYielded) so a waiting interactive job
	// runs, then the sweep is re-enqueued to finish. nil = never yield.
	ShouldYield func() bool
}

func New(cfg config.Config, db *sql.DB) *Scanner {
	return &Scanner{Cfg: cfg, DB: db}
}

func (s *Scanner) ScanMusic(ctx context.Context, jobID, libraryID int64) error {
	var root string
	if err := s.DB.QueryRowContext(ctx,
		"SELECT root_path FROM libraries WHERE id=? AND type='music'",
		libraryID,
	).Scan(&root); err != nil {
		return fmt.Errorf("library %d not found or not music: %w", libraryID, err)
	}

	// Rows store symlink-resolved paths, so walk and prune by the resolved root.
	cleanRoot, _, err := pathguard.ResolveLibraryRoot(s.Cfg.MediaRoot, root)
	if err != nil {
		return err
	}

	thumbDir := filepath.Join(s.Cfg.DataDir, "thumbs", "music")
	if err := os.MkdirAll(thumbDir, 0o755); err != nil {
		return err
	}

	// Enumerate audio files in a single walk, then process them. One traversal
	// gives an accurate progress total without a second walk, and the
	// enumeration itself honors cancellation.
	var audioPaths []string
	var skipped []string // unreadable dirs: their rows are unknown, never pruned
	nested := libroots.Nested(ctx, s.DB, libraryID, cleanRoot)
	if err := filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if walkErr != nil {
			return pathguard.WalkErrSkip(cleanRoot, p, d, walkErr, &skipped)
		}
		if d.IsDir() {
			// A dot-folder (.Trash, .stfolder, a download in progress) is
			// never walked, like every other library's.
			if p != cleanRoot && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			if libroots.Skip(nested, p, d) {
				return fs.SkipDir
			}
			return nil
		}
		if !music.IsAudioExt(filepath.Ext(p)) {
			return nil
		}
		// Dotfiles: AppleDouble ._x.mp3 and a crash-orphaned integrity-repair
		// temp (.hespera-repair-<name>, which keeps the media extension).
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		audioPaths = append(audioPaths, p)
		return nil
	}); err != nil {
		return err
	}

	totalFiles := len(audioPaths)
	if totalFiles > 0 {
		_, _ = s.DB.ExecContext(ctx, "UPDATE scan_jobs SET progress_total=? WHERE id=?", totalFiles, jobID)
	}

	processed := 0
	scanErrors := 0
	// Files with no artist or album tag are filed by their folders and by what
	// the library already holds there, so they wait until the rest are in: the
	// result must not depend on walk order.
	untagged := []string{}
	run := &fileRun{skipUnchanged: true, untagged: &untagged}
	for _, p := range audioPaths {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if err := s.scanFile(ctx, libraryID, p, thumbDir, run); err != nil {
			scanErrors++
			slog.Warn("scan file error", "path", p, "err", err)
			// Continue scanning -- one file's error should not abort the library scan.
		}

		processed++
		if processed%50 == 0 || processed == totalFiles {
			_, _ = s.DB.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=? WHERE id=?", processed, jobID)
		}
	}

	run.untagged = nil
	for _, p := range untagged {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.scanFile(ctx, libraryID, p, thumbDir, run); err != nil {
			scanErrors++
			slog.Warn("scan file error", "path", p, "err", err)
		}
	}
	if len(untagged) > 0 {
		slog.Info("scan: files without artist or album tags filed by folder", "library_id", libraryID, "files", len(untagged))
	}

	// Final progress update.
	_, _ = s.DB.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=? WHERE id=?", processed, jobID)

	if scanErrors > 0 {
		slog.Warn("scan completed with errors", "library_id", libraryID, "files_scanned", processed, "errors", scanErrors)
	}

	// Prune safety: a walk that found nothing while the library has rows is far
	// more likely an unmounted/empty mount point than a deliberately emptied
	// library — pruning would delete every row (and the playback/match state
	// only rows carry). Skip the destructive tail; a rescan once the root has
	// content prunes normally, and deleting the library reaps everything.
	if processed == 0 {
		var rows int
		_ = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM music_tracks WHERE library_id=?", libraryID).Scan(&rows)
		if rows > 0 {
			slog.Warn("scan: no files found but library has rows — root looks unmounted; skipping prune",
				"library_id", libraryID, "rows", rows)
			return nil
		}
	}

	// Post-scan: detect compilations and merge variants (order-independent).
	if err := s.rejoinCompilations(ctx, run.left); err != nil {
		return err
	}
	if err := s.finalizeCompilations(ctx, libraryID); err != nil {
		return err
	}

	if err := s.relinkMovedTracks(ctx, libraryID, cleanRoot, skipped...); err != nil {
		return err
	}
	if err := s.pruneMissingTracks(ctx, libraryID, cleanRoot, skipped...); err != nil {
		return err
	}
	return s.cleanupEmptyAlbums(ctx, libraryID)
}

// ScanFile processes a single audio file: reads tags, resolves artist/album, upserts track, extracts art.
// Always the full read — the targeted-rescan callers (the album Rescan button,
// the tag editor via ScanFiles) exist precisely to re-process files whose bytes
// haven't changed (re-extract art, apply just-written tags), so they must never
// take the unchanged fast-path the library walk uses.
func (s *Scanner) ScanFile(ctx context.Context, libraryID int64, absPath string, thumbDir string) error {
	return s.scanFile(ctx, libraryID, absPath, thumbDir, &fileRun{})
}

// scanFile is ScanFile as part of a run.
func (s *Scanner) scanFile(ctx context.Context, libraryID int64, absPath string, thumbDir string, run *fileRun) error {
	mediaRoot := filepath.Clean(s.Cfg.MediaRoot)
	resolvedPath, err := pathguard.ResolveExistingUnderRoot(mediaRoot, absPath)
	if err != nil {
		slog.Warn("scan guard", "path", absPath, "err", err)
		return nil
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		slog.Warn("scan stat", "path", resolvedPath, "err", err)
		return nil
	}
	fileSize := info.Size()
	mtimeUnix := info.ModTime().UTC().Unix()

	// Unchanged-file fast path (library walks only): a known row with the same
	// size+mtime needs no work at all — everything a music row carries derives
	// from the file's tags, which haven't changed. This skips the expensive
	// per-file cost (open + parse tags incl. embedded-art frames, plus a write
	// transaction) that made a no-op rescan crawl through every file. The
	// video scanners' equivalent skips the probe; unlike TV there is no cheap
	// filename-derived identity to refresh, so a tag-NORMALIZATION improvement
	// doesn't reconverge on unchanged files — the album Rescan button / tag
	// editor (full-read ScanFile) are the targeted escape hatches.
	if run.skipUnchanged {
		var existingSize, existingMtime int64
		if qErr := s.DB.QueryRowContext(ctx,
			"SELECT file_size_bytes, mtime_unix FROM music_tracks WHERE library_id=? AND abs_path=?",
			libraryID, resolvedPath,
		).Scan(&existingSize, &existingMtime); qErr == nil && existingSize == fileSize && existingMtime == mtimeUnix {
			return nil
		}
	}

	meta, err := music.ReadTrackMeta(resolvedPath)
	if err != nil {
		fallback, ferr := recoverTrackMeta(ctx, resolvedPath)
		if ferr != nil {
			slog.Warn("scan read meta", "path", resolvedPath, "err", err, "fallback_err", ferr)
			return nil
		}
		slog.Warn("scan read meta recovered via ffprobe", "path", resolvedPath, "err", err)
		meta = fallback
	}
	if FiledByPath(meta) {
		if run.untagged != nil {
			*run.untagged = append(*run.untagged, absPath)
			return nil
		}
		if err := s.fillFromPath(ctx, libraryID, resolvedPath, &meta); err != nil {
			return fmt.Errorf("file by folder: %w", err)
		}
	}

	checksumSHA, err := s.resolveTrackChecksum(ctx, libraryID, resolvedPath, fileSize, mtimeUnix)
	if err != nil {
		slog.Warn("scan checksum", "path", resolvedPath, "err", err)
		return nil
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	artistID, err := ensureArtist(ctx, tx, libraryID, meta.Artist)
	if err != nil {
		_ = tx.Rollback()
		return err
	}

	// Use only tag-embedded compilation signals during per-file scan.
	// Heuristic detection (artist diversity) runs in post-scan finalizeCompilations.
	isCompilation := meta.IsCompilation || strings.EqualFold(strings.TrimSpace(meta.AlbumArtist), "Various Artists")
	if meta.ExplicitNotCompilation {
		isCompilation = false
	}

	albumArtistName := strings.TrimSpace(meta.AlbumArtist)
	if albumArtistName == "" {
		albumArtistName = meta.Artist
	}
	if isCompilation && (albumArtistName == "" || strings.EqualFold(albumArtistName, meta.Artist)) {
		albumArtistName = "Various Artists"
	}

	albumArtistID, albumID, err := ensureAlbum(ctx, tx, libraryID, albumArtistName, meta.Album, meta.Year, isCompilation)
	if err != nil {
		_ = tx.Rollback()
		return err
	}

	// Where the track was: off a compilation, it may belong back there.
	var was departure
	var wasComp bool
	if err := tx.QueryRowContext(ctx, `
SELECT t.id, t.album_id, al.is_compilation FROM music_tracks t JOIN music_albums al ON al.id = t.album_id
WHERE t.library_id=? AND t.abs_path=?`, libraryID, resolvedPath).Scan(&was.track, &was.from, &wasComp); err != nil && err != sql.ErrNoRows {
		_ = tx.Rollback()
		return err
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO music_tracks (library_id, artist_id, album_id, title, track_no, disc_no, abs_path, mime_type, file_size_bytes, mtime_unix, checksum_sha256)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(library_id, abs_path) DO UPDATE SET
  artist_id=excluded.artist_id,
  album_id=excluded.album_id,
  title=excluded.title,
  track_no=excluded.track_no,
  disc_no=excluded.disc_no,
  mime_type=excluded.mime_type,
  file_size_bytes=excluded.file_size_bytes,
  mtime_unix=excluded.mtime_unix,
  checksum_sha256=excluded.checksum_sha256,
  -- a changed file (new size or mtime) invalidates its integrity status and
  -- loudness so the chained integrity_check / music_loudness jobs re-examine it.
  integrity_status=CASE WHEN file_size_bytes<>excluded.file_size_bytes OR mtime_unix<>excluded.mtime_unix THEN '' ELSE integrity_status END,
  loudness_lufs=CASE WHEN file_size_bytes<>excluded.file_size_bytes OR mtime_unix<>excluded.mtime_unix THEN 0 ELSE loudness_lufs END,
  loudness_tp=CASE WHEN file_size_bytes<>excluded.file_size_bytes OR mtime_unix<>excluded.mtime_unix THEN 0 ELSE loudness_tp END
`, libraryID, artistID, albumID, meta.Title, meta.Track, meta.Disc, resolvedPath, meta.MIMEType, fileSize, mtimeUnix, checksumSHA)
	if err != nil {
		_ = tx.Rollback()
		return err
	}

	if meta.HasArt {
		var existing string
		if err := tx.QueryRowContext(ctx,
			"SELECT art_path FROM music_albums WHERE id=?", albumID,
		).Scan(&existing); err == nil {
			if strings.TrimSpace(existing) == "" {
				if err := saveEmbeddedArt(ctx, tx, thumbDir, libraryID, albumArtistID, albumID, meta); err != nil {
					slog.Warn("save art", "err", err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if wasComp && was.from != albumID && !meta.ExplicitNotCompilation {
		run.left = append(run.left, was)
	}
	return nil
}

// ScanFiles rescans specific files and cleans up empty albums/artists.
// Synchronous, not a background job.
func (s *Scanner) ScanFiles(ctx context.Context, libraryID int64, absPaths []string) error {
	return s.scanFiles(ctx, libraryID, absPaths, true)
}

// ScanRetagged is ScanFiles for files whose album tags a person has just set: a
// track given an album artist of its own is not put back on its compilation.
func (s *Scanner) ScanRetagged(ctx context.Context, libraryID int64, absPaths []string) error {
	return s.scanFiles(ctx, libraryID, absPaths, false)
}

func (s *Scanner) scanFiles(ctx context.Context, libraryID int64, absPaths []string, rejoin bool) error {
	thumbDir := filepath.Join(s.Cfg.DataDir, "thumbs", "music")
	if err := os.MkdirAll(thumbDir, 0o755); err != nil {
		return err
	}
	run := &fileRun{}
	for _, p := range absPaths {
		if err := s.scanFile(ctx, libraryID, p, thumbDir, run); err != nil {
			return err
		}
	}
	if rejoin {
		if err := s.rejoinCompilations(ctx, run.left); err != nil {
			return err
		}
	}
	if err := s.finalizeCompilations(ctx, libraryID); err != nil {
		return err
	}
	return s.cleanupEmptyAlbums(ctx, libraryID)
}

// --- Database helpers ---

func ensureArtist(ctx context.Context, tx *sql.Tx, libraryID int64, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Unknown Artist"
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO music_artists (library_id, name)
VALUES (?, ?)
ON CONFLICT(library_id, name) DO NOTHING
`, libraryID, name); err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `
SELECT id FROM music_artists WHERE library_id=? AND name=?
`, libraryID, name).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

func ensureAlbum(ctx context.Context, tx *sql.Tx, libraryID int64, artistName, albumTitle string, year int, isCompilation bool) (int64, int64, error) {
	artistName = strings.TrimSpace(artistName)
	albumTitle = strings.TrimSpace(albumTitle)
	if artistName == "" {
		artistName = "Unknown Artist"
	}
	if albumTitle == "" {
		albumTitle = "Unknown Album"
	}

	artistID, err := ensureArtist(ctx, tx, libraryID, artistName)
	if err != nil {
		return 0, 0, err
	}

	comp := 0
	if isCompilation {
		comp = 1
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO music_albums (library_id, artist_id, album_artist_id, title, year, is_compilation)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(library_id, artist_id, title, year) DO UPDATE SET
  album_artist_id=excluded.album_artist_id,
  is_compilation=excluded.is_compilation
`, libraryID, artistID, artistID, albumTitle, year, comp); err != nil {
		return 0, 0, err
	}

	var albumID int64
	if err := tx.QueryRowContext(ctx, `
SELECT id FROM music_albums WHERE library_id=? AND artist_id=? AND title=? AND year=?
`, libraryID, artistID, albumTitle, year).Scan(&albumID); err != nil {
		return 0, 0, err
	}
	return artistID, albumID, nil
}

// finalizeCompilations finds the compilations a per-file scan cannot see and
// makes each one a Various Artists album. It runs after every file is scanned,
// so it sees the whole track set and its result does not depend on walk order.
//
// A compilation without a compilation tag reaches this pass in one of two
// shapes. One album row holds tracks by several artists (one album-artist tag
// across the disc), or — when every track names its own artist as album
// artist, or names none and falls back to its track artist — the disc is split
// into one single-artist row per artist. Both are a cluster: the
// non-compilation albums of one title+year whose files share an album folder
// (albumDirKey). A single multi-artist row is a cluster of one. A cluster is
// promoted when its tracks are by two or more track artists and none holds a
// strict majority of them: an album that is mostly one act (a credit variant
// such as "Diana Ross & The Supremes" beside "The Supremes", or an album with a
// stray track) stays that act's album.
func (s *Scanner) finalizeCompilations(ctx context.Context, libraryID int64) error {
	// Run the whole consolidation in one transaction so an interrupted run
	// rolls back to the clean pre-finalize state rather than leaving a
	// half-merged library. There is no file or network I/O in the loop, so the
	// write transaction is brief.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// promoteToVA drops an empty Various Artists album.
	if err := followPlays(ctx, tx, libraryID); err != nil {
		return fmt.Errorf("follow plays: %w", err)
	}
	clusters, err := compilationClusters(ctx, tx, libraryID)
	if err != nil {
		return fmt.Errorf("find compilations: %w", err)
	}
	var promoted, albums, tracks, skipped int
	for _, c := range clusters {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if !c.noMajority() {
			skipped++
			continue
		}
		target, err := promoteToVA(ctx, tx, libraryID, c.lead(), c.title, c.year)
		if err != nil {
			return err
		}
		if err := mergeAlbumsInto(ctx, tx, target, c.ids); err != nil {
			return fmt.Errorf("merge album variants: %w", err)
		}
		promoted++
		albums += len(c.ids)
		tracks += c.total
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if promoted > 0 {
		slog.Info("scan: compilations promoted", "library_id", libraryID,
			"clusters", promoted, "albums", albums, "tracks", tracks, "skipped_majority", skipped)
	}
	return nil
}

// albumCluster is one compilation candidate: albums of one title+year whose
// files share an album folder.
type albumCluster struct {
	title    string
	year     int
	ids      []int64       // member album ids, ascending
	count    map[int64]int // member album id -> its track count
	byArtist map[int64]int // track artist id -> tracks across the cluster
	total    int
}

// noMajority reports whether no single track artist holds more than half the
// cluster's tracks — the mark of a various-artists album.
func (c albumCluster) noMajority() bool {
	most := 0
	for _, n := range c.byArtist {
		most = max(most, n)
	}
	return c.total > 0 && most*2 <= c.total
}

// lead is the member the cluster is promoted onto: the one holding the most
// tracks (the likeliest to carry the release's match and art), the lowest id
// on a tie.
func (c albumCluster) lead() int64 {
	lead := c.ids[0]
	for _, id := range c.ids[1:] {
		if c.count[id] > c.count[lead] {
			lead = id
		}
	}
	return lead
}

// compilationClusters groups a library's non-compilation albums by title+year
// and, within a group, links the albums whose files share an album folder
// (transitively: an artist with tracks on CD 1 and CD 2 joins both). Only
// clusters whose tracks are by two or more artists are returned, ordered by
// their first album id so a run is deterministic.
//
// Two kinds of album never join another: the "Unknown Album" placeholder
// (loose untagged tracks that share a folder are not a compilation, though a
// single such row holding several artists is judged on its own as before),
// and albums already marked compilation — a VA album spanning several
// artists' folders (a tagged "Essentials" series) would otherwise link each
// artist's own album of that title into one cluster.
func compilationClusters(ctx context.Context, tx *sql.Tx, libraryID int64) ([]albumCluster, error) {
	type albumRow struct {
		id    int64
		title string
		year  int
	}
	type groupKey struct {
		title string
		year  int
		id    int64 // non-zero only for a placeholder title, which never groups
	}
	groups := map[groupKey][]albumRow{}
	rows, err := tx.QueryContext(ctx, `
SELECT id, trim(title), lower(trim(title)), year FROM music_albums
WHERE library_id = ? AND COALESCE(is_compilation, 0) = 0
ORDER BY id`, libraryID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a albumRow
		var k groupKey
		if err := rows.Scan(&a.id, &a.title, &k.title, &a.year); err != nil {
			rows.Close()
			return nil, err
		}
		k.year = a.year
		if k.title == "unknown album" {
			k.id = a.id
		}
		groups[k] = append(groups[k], a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// Track counts per album and track artist, for the whole library in one read.
	perAlbum := map[int64]map[int64]int{}
	rows, err = tx.QueryContext(ctx, `
SELECT album_id, artist_id, COUNT(*) FROM music_tracks
WHERE library_id = ? GROUP BY album_id, artist_id`, libraryID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var album, artist int64
		var n int
		if err := rows.Scan(&album, &artist, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if perAlbum[album] == nil {
			perAlbum[album] = map[int64]int{}
		}
		perAlbum[album][artist] = n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var out []albumCluster
	for _, members := range groups {
		// parent links the albums of one group that share a folder.
		parent := make([]int, len(members))
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(i int) int {
			for parent[i] != i {
				parent[i] = parent[parent[i]]
				i = parent[i]
			}
			return i
		}
		if len(members) > 1 {
			byDir := map[string]int{}
			for i, a := range members {
				dirs, err := albumTrackDirs(ctx, tx, []int64{a.id})
				if err != nil {
					return nil, err
				}
				for d := range dirs {
					if j, ok := byDir[d]; ok {
						parent[find(i)] = find(j)
					} else {
						byDir[d] = i
					}
				}
			}
		}
		byRoot := map[int]*albumCluster{}
		var order []int
		for i, a := range members {
			r := find(i)
			c := byRoot[r]
			if c == nil {
				c = &albumCluster{title: a.title, year: a.year, count: map[int64]int{}, byArtist: map[int64]int{}}
				byRoot[r] = c
				order = append(order, r)
			}
			c.ids = append(c.ids, a.id)
			for artist, n := range perAlbum[a.id] {
				c.byArtist[artist] += n
				c.count[a.id] += n
				c.total += n
			}
		}
		for _, r := range order {
			if c := byRoot[r]; len(c.byArtist) > 1 {
				out = append(out, *c)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ids[0] < out[j].ids[0] })
	return out, nil
}

// promoteToVA makes album lead a Various Artists compilation and returns the
// album the cluster now belongs to: lead itself, or the existing Various
// Artists album of the same title+year.
//
// music_albums has UNIQUE(library_id, artist_id, title, year), so at most one
// Various Artists album can exist for a title+year, and reparenting lead to VA
// would collide with it. So: reuse the existing VA album when it holds tracks,
// or drop it when it is an empty orphan (a stale shell left by a prior
// promotion whose tracks later moved) so lead — which carries the match/art —
// is promoted in its place.
func promoteToVA(ctx context.Context, tx *sql.Tx, libraryID, lead int64, title string, year int) (int64, error) {
	vaID, err := ensureArtist(ctx, tx, libraryID, "Various Artists")
	if err != nil {
		return 0, err
	}
	target := lead
	var existingVAID int64
	var existingVATracks int
	err = tx.QueryRowContext(ctx, `
SELECT al.id, (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id)
FROM music_albums al
WHERE al.library_id = ? AND al.artist_id = ? AND lower(al.title) = lower(?) AND al.year = ? AND al.id <> ?
LIMIT 1
`, libraryID, vaID, strings.TrimSpace(title), year, lead).Scan(&existingVAID, &existingVATracks)
	switch {
	case err == sql.ErrNoRows:
		// No conflicting VA album -- promote lead below.
	case err != nil:
		return 0, err
	case existingVATracks > 0:
		target = existingVAID
	default:
		if _, err := tx.ExecContext(ctx, "DELETE FROM music_albums WHERE id = ?", existingVAID); err != nil {
			return 0, err
		}
	}

	if target == lead {
		if _, err := tx.ExecContext(ctx, `
UPDATE music_albums SET is_compilation = 1, artist_id = ?, album_artist_id = ? WHERE id = ?
`, vaID, vaID, lead); err != nil {
			return 0, fmt.Errorf("mark compilation: %w", err)
		}
	} else if _, err := tx.ExecContext(ctx, `
UPDATE music_albums SET is_compilation = 1, album_artist_id = ? WHERE id = ?
`, vaID, target); err != nil {
		return 0, fmt.Errorf("mark compilation: %w", err)
	}
	return target, nil
}

// mergeAlbumsInto moves every track of the given albums onto target, and their
// play history with them. The emptied rows are left for cleanupEmptyAlbums.
func mergeAlbumsInto(ctx context.Context, tx *sql.Tx, target int64, ids []int64) error {
	args := []any{target}
	for _, id := range ids {
		if id != target {
			args = append(args, id)
		}
	}
	if len(args) == 1 {
		return nil
	}
	in := "(" + strings.TrimSuffix(strings.Repeat("?,", len(args)-1), ",") + ")"
	if _, err := tx.ExecContext(ctx, "UPDATE music_tracks SET album_id = ? WHERE album_id IN "+in, args...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE play_history SET album_id = ? WHERE album_id IN "+in, args...)
	return err
}

// discDirPattern matches disc-split subfolders so a multi-part album's tracks
// normalize to one shared directory key: the numbered disc synonyms (Disc 1,
// CD2, Disk 3, Vol 1, Vol. 2, Volume 3, Part 1, Pt. 2) plus vinyl sides
// (Side A, Side 1). Deliberately nothing looser — an arbitrary subfolder name
// (per-artist dirs, bonus/, Extras) must NOT collapse, because folding those
// re-opens the over-merge the co-location rule exists to prevent; the layout
// matrix in variant_layout_test.go pins both directions.
var discDirPattern = regexp.MustCompile(`(?i)^(?:(?:cd|dis[ck]|vol(?:ume)?\.?|pt\.?|part)\s*\d+|side\s*(?:\d+|[a-d]))$`)

// albumDirKey is the directory an album physically lives in, derived from one
// of its track paths: the file's directory, with a disc subfolder collapsed
// onto its parent.
func albumDirKey(absPath string) string {
	dir := filepath.Dir(absPath)
	if discDirPattern.MatchString(filepath.Base(dir)) {
		dir = filepath.Dir(dir)
	}
	return dir
}

// albumTrackDirs returns the set of albumDirKey values across all tracks of
// the given albums, each taken from where the file was before Hespera first
// tidied it (the earliest organize_moves record), else where it is. Tidy names
// files a fragment under its own artist's folder, so the current folder would
// say a compilation's pieces were never together; Hespera's own moves must not
// change which album a track belongs to.
func albumTrackDirs(ctx context.Context, tx *sql.Tx, albumIDs []int64) (map[string]bool, error) {
	dirs := make(map[string]bool)
	for _, id := range albumIDs {
		rows, err := tx.QueryContext(ctx, `
SELECT COALESCE((SELECT m.old_path FROM organize_moves m
                 WHERE m.tbl = 'music_tracks' AND m.row_id = t.id ORDER BY m.id LIMIT 1), t.abs_path)
FROM music_tracks t WHERE t.album_id = ?`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return nil, err
			}
			dirs[albumDirKey(p)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return dirs, nil
}

// --- Checksum ---

func (s *Scanner) resolveTrackChecksum(ctx context.Context, libraryID int64, absPath string, fileSize int64, mtimeUnix int64) (string, error) {
	var existingChecksum string
	var existingSize int64
	var existingMTime int64
	err := s.DB.QueryRowContext(ctx, `
SELECT checksum_sha256, file_size_bytes, mtime_unix
FROM music_tracks
WHERE library_id=? AND abs_path=?
`, libraryID, absPath).Scan(&existingChecksum, &existingSize, &existingMTime)
	if err == nil {
		if existingChecksum != "" && existingSize == fileSize && existingMTime == mtimeUnix {
			return existingChecksum, nil
		}
	} else if err != sql.ErrNoRows {
		return "", err
	}
	return checksumSHA256(absPath)
}

func checksumSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// --- Art ---

// recoverTrackMeta is the last-resort fallback when music.ReadTrackMeta fails
// outright — dhowden/tag aborts the whole parse on a single malformed tag,
// which would otherwise drop the entire track (not just its art). MP3 already
// has a pure-Go ID3v2 fallback inside ReadTrackMeta; this covers the other
// containers (FLAC/M4A/OGG/...) by recovering the tag dictionary and embedded
// cover via ffprobe/ffmpeg. It only spawns a process on that failure path, so
// the happy path stays pure-Go.
func recoverTrackMeta(ctx context.Context, path string) (music.TrackMeta, error) {
	if strings.EqualFold(filepath.Ext(path), ".mp3") {
		// MP3's pure-Go fallback already ran inside ReadTrackMeta; if that
		// failed too there is nothing ffprobe would add.
		return music.TrackMeta{}, errors.New("no ffprobe fallback for mp3")
	}
	tags, hasArt, err := video.ProbeTags(ctx, path)
	if err != nil {
		return music.TrackMeta{}, err
	}
	meta := music.TrackMetaFromTags(tags, path)
	if hasArt {
		if data, aerr := video.ExtractCoverArt(ctx, path); aerr == nil {
			meta.SetArt("", data)
		} else if aerr != nil {
			slog.Warn("scan recover cover", "path", path, "err", aerr)
		}
	}
	return meta, nil
}

func saveEmbeddedArt(ctx context.Context, tx *sql.Tx, thumbDir string, libraryID, artistID, albumID int64, meta music.TrackMeta) error {
	if err := music.VerifyImage(meta.ArtMIME, meta.ArtBytes); err != nil {
		return err
	}
	ext, err := music.ArtFileExt(meta.ArtMIME)
	if err != nil {
		return err
	}
	h := sha1.Sum([]byte(fmt.Sprintf("lib=%d artist=%d album=%d", libraryID, artistID, albumID)))
	name := hex.EncodeToString(h[:]) + ext
	outPath := filepath.Join(thumbDir, name)

	// Atomic writes below mean any file already at outPath is complete (never a
	// truncated partial), so reusing it without a rewrite is safe.
	if _, err := os.Stat(outPath); err == nil {
		_, _ = tx.ExecContext(ctx, "UPDATE music_albums SET art_path=? WHERE id=?", outPath, albumID)
		return nil
	}

	if err := fsutil.WriteFileAtomic(outPath, meta.ArtBytes, 0o644); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE music_albums SET art_path=? WHERE id=?", outPath, albumID)
	return err
}

// --- Cleanup ---

// relinkMovedTracks detects tracks moved or renamed to a new path (same content)
// and carries their irreplaceable per-track state — play history (and the lyrics
// cache) — onto the new row before pruneMissingTracks deletes the orphaned old
// row. "Same file" is recognized by (file_size_bytes, checksum_sha256); a byte
// checksum match guarantees identical tags, so the new row's album/artist
// grouping equals the old one's and only the track id needs re-pointing. A
// transfer happens only when exactly one orphan and exactly one surviving row
// share a signature, so duplicate-content files are never mis-linked.
func (s *Scanner) relinkMovedTracks(ctx context.Context, libraryID int64, root string, skipped ...string) error {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, abs_path, file_size_bytes, checksum_sha256 FROM music_tracks WHERE library_id=?`, libraryID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type sig struct {
		size     int64
		checksum string
	}
	cleanRoot := filepath.Clean(root)
	rootPrefix := cleanRoot + string(os.PathSeparator)
	var orphans []struct {
		id int64
		k  sig
	}
	survivors := map[sig][]int64{}
	orphanCount := map[sig]int{}
	for rows.Next() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		var id, size int64
		var absPath, checksum string
		if err := rows.Scan(&id, &absPath, &size, &checksum); err != nil {
			return err
		}
		if checksum == "" {
			continue // no content signature to match on
		}
		clean := filepath.Clean(absPath)
		if clean != cleanRoot && !strings.HasPrefix(clean, rootPrefix) {
			continue
		}
		if pathguard.WithinAny(clean, skipped) {
			continue // under a dir the walk could not read: unknown, not missing
		}
		k := sig{size, checksum}
		if _, err := os.Stat(clean); err == nil {
			survivors[k] = append(survivors[k], id)
		} else if os.IsNotExist(err) {
			orphans = append(orphans, struct {
				id int64
				k  sig
			}{id, k})
			orphanCount[k]++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, o := range orphans {
		cand := survivors[o.k]
		if len(cand) != 1 || orphanCount[o.k] != 1 {
			continue // ambiguous signature: leave the orphan for prune
		}
		if err := s.transferTrackState(ctx, o.id, cand[0]); err != nil {
			slog.Warn("scan relink", "from", o.id, "to", cand[0], "err", err)
		}
	}
	return nil
}

// transferTrackState re-points a moved track's play history, lyrics cache, and
// playlist membership from the orphaned old row (fromID) onto the new row
// (toID). The orphan itself is deleted afterwards by pruneMissingTracks.
func (s *Scanner) transferTrackState(ctx context.Context, fromID, toID int64) error {
	// One transaction so a failure on a later update doesn't leave play_history
	// re-pointed while the rest still references the about-to-be-pruned orphan.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transfer: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE play_history SET track_id=? WHERE track_id=?`, toID, fromID); err != nil {
		return fmt.Errorf("transfer play_history: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE lyrics_cache SET track_id=? WHERE track_id=?`, toID, fromID); err != nil {
		return fmt.Errorf("transfer lyrics_cache: %w", err)
	}
	// OR IGNORE: if a playlist somehow already contains the new row, the PK
	// (playlist_id, track_id) blocks the re-point — drop the orphan's entry
	// instead of failing (prune would cascade it anyway).
	if _, err := tx.ExecContext(ctx,
		`UPDATE OR IGNORE playlist_tracks SET track_id=? WHERE track_id=?`, toID, fromID); err != nil {
		return fmt.Errorf("transfer playlist_tracks: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM playlist_tracks WHERE track_id=?`, fromID); err != nil {
		return fmt.Errorf("clear orphan playlist_tracks: %w", err)
	}
	return tx.Commit()
}

func (s *Scanner) pruneMissingTracks(ctx context.Context, libraryID int64, root string, skipped ...string) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, abs_path FROM music_tracks WHERE library_id=?`, libraryID)
	if err != nil {
		return err
	}
	defer rows.Close()

	cleanRoot := filepath.Clean(root)
	rootPrefix := cleanRoot + string(os.PathSeparator)
	staleIDs := make([]int64, 0, 64)
	for rows.Next() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		var id int64
		var absPath string
		if err := rows.Scan(&id, &absPath); err != nil {
			return err
		}
		clean := filepath.Clean(absPath)
		if clean != cleanRoot && !strings.HasPrefix(clean, rootPrefix) {
			continue
		}
		if pathguard.WithinAny(clean, skipped) {
			continue // under a dir the walk could not read: unknown, not missing
		}
		if _, err := os.Stat(clean); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			slog.Warn("prune stat", "path", clean, "err", err)
			continue
		}
		staleIDs = append(staleIDs, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(staleIDs) == 0 {
		return nil
	}
	// One transaction for the whole prune: N autocommit DELETEs are N fsyncs on
	// WAL; a single commit is one — the difference matters when a large move/delete
	// orphans thousands of rows.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range staleIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM music_tracks WHERE id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Scanner) cleanupEmptyAlbums(ctx context.Context, libraryID int64) error {
	if err := followPlays(ctx, s.DB, libraryID); err != nil {
		return fmt.Errorf("follow plays: %w", err)
	}
	if _, err := s.DB.ExecContext(ctx, `
DELETE FROM music_albums
WHERE library_id = ?
  AND NOT EXISTS (
    SELECT 1 FROM music_tracks t WHERE t.album_id = music_albums.id
  )
`, libraryID); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `
DELETE FROM music_artists
WHERE library_id = ?
  AND NOT EXISTS (
    SELECT 1 FROM music_albums al
    WHERE al.artist_id = music_artists.id
       OR al.album_artist_id = music_artists.id
  )
  AND NOT EXISTS (
    SELECT 1 FROM music_tracks t WHERE t.artist_id = music_artists.id
  )
`, libraryID)
	return err
}
