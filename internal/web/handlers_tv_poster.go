package web

// A free show's poster. A course or film added from TV → Free shows lands as a
// local show (tvscan.KeepLocal), which TMDB never gives art; the tab already
// shows archive.org's picture of the item (iarchive.CoverURL), so the add
// saves that picture once as the show's poster — downloaded under thumbs/tv
// like TMDB art, never hotlinked. Best-effort: a failed fetch leaves the show
// on the placeholder and never fails the add.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"hespera/internal/iarchive"
	"hespera/internal/tvscan"
)

const (
	// localPosterMaxBytes caps a fetched picture. archive.org's item
	// thumbnails are a few KB to a few hundred (the Prelinger collection's
	// is 5.8 KB).
	localPosterMaxBytes = 5 << 20
	// localPosterTimeout bounds the fetch, which a film add waits for.
	localPosterTimeout = 20 * time.Second
)

// archiveCoverFetcher is the seam to archive.org's item pictures. A Handler
// field, so no test makes a live request.
type archiveCoverFetcher interface {
	Cover(ctx context.Context, id string, w io.Writer, max int64) error
}

func (h *Handler) archiveCovers() archiveCoverFetcher {
	if h.freeArtSrc != nil {
		return h.freeArtSrc
	}
	return iarchive.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// posterExts maps the image types a poster may be, by their sniffed bytes.
var posterExts = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// saveLocalPoster gives local show seriesID archive item archiveID's picture
// as its poster, unless the show already has one (a user's or an earlier
// fetch's): nothing is refetched and nothing overwritten.
func (h *Handler) saveLocalPoster(ctx context.Context, seriesID, archiveID string) {
	if !tvscan.IsLocalSeries(seriesID) || !iarchive.ValidID(archiveID) {
		return
	}
	h.localPosterMu.Lock()
	defer h.localPosterMu.Unlock()
	if h.localPosterPresent(ctx, seriesID) {
		return
	}
	fctx, cancel := context.WithTimeout(ctx, localPosterTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := h.archiveCovers().Cover(fctx, archiveID, &buf, localPosterMaxBytes); err != nil {
		slog.Warn("free shows: poster fetch failed", "series_id", seriesID, "item", archiveID, "err", err)
		return
	}
	ext := posterExts[http.DetectContentType(buf.Bytes())]
	if ext == "" {
		slog.Warn("free shows: poster isn't a jpeg, png or webp", "series_id", seriesID, "item", archiveID)
		return
	}
	dir := filepath.Join(h.cfg.DataDir, "thumbs", "tv")
	dst := filepath.Join(dir, seriesID+"_poster"+ext)
	if err := writeFileAtomic(dir, dst, buf.Bytes()); err != nil {
		slog.Warn("free shows: poster write failed", "series_id", seriesID, "err", err)
		return
	}
	stored, err := recordLocalPoster(ctx, h.db, seriesID, dst)
	if err != nil {
		slog.Warn("free shows: poster record failed", "series_id", seriesID, "err", err)
	}
	if !stored {
		// Someone's poster got there first; drop ours unless it is the very
		// file that poster names.
		var kept string
		_ = h.db.QueryRowContext(ctx, `SELECT art_path FROM tv_series_art WHERE art_type='series_poster' AND tmdb_series_id=?`, seriesID).Scan(&kept)
		if kept != dst {
			_ = os.Remove(dst)
		}
		return
	}
	slog.Info("free shows: poster saved", "series_id", seriesID, "item", archiveID)
}

// localPosterPresent reports whether seriesID already has a poster (a failed
// read counts as yes: never fetch over what can't be checked).
func (h *Handler) localPosterPresent(ctx context.Context, seriesID string) bool {
	var p string
	err := h.db.QueryRowContext(ctx,
		`SELECT art_path FROM tv_series_art WHERE art_type='series_poster' AND tmdb_series_id=?`, seriesID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || p != ""
}

// recordLocalPoster stores path as seriesID's poster, filling an empty row
// but never replacing a stored path. stored is false when a poster was
// already there. tmdb_series_id holds the local id as text (the column's
// integer affinity keeps a non-numeric value as text), so it can never equal
// a TMDB show's id.
func recordLocalPoster(ctx context.Context, db *sql.DB, seriesID, path string) (bool, error) {
	res, err := db.ExecContext(ctx, `
INSERT INTO tv_series_art (art_type, tmdb_series_id, art_path, season_number, episode_number)
VALUES ('series_poster', ?, ?, -1, -1)
ON CONFLICT(art_type, tmdb_series_id, season_number, episode_number) DO UPDATE SET
  art_path = excluded.art_path, fetched_at = datetime('now')
WHERE tv_series_art.art_path = ''`, seriesID, path)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// writeFileAtomic writes data to dst through a temporary file in dir, so a
// reader never sees half a picture.
func writeFileAtomic(dir, dst string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".poster-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
