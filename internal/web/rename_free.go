package web

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hespera/internal/video"
)

// The free collections' folder was "Open Media" until v0.85.0; it is "Free
// Resources" now (Dan, 2026-12-21: "yes, rename the folder too").
// renameFreeFolder moves the old folder to the new name once, at boot, and
// points every saved path at it, so nothing is rescanned and no progress,
// match, cover or playlist is lost.

// oldFreeDir is the folder's name before v0.85.0.
const oldFreeDir = "Open Media"

// freeFolderRenamedKey marks the rename as done.
const freeFolderRenamedKey = "free_folder_renamed"

// freePathTables are the tables whose rows hold a path under the media
// folder. Every other path Hespera keeps is under its data folder.
var freePathTables = []string{"music_tracks", "tv_series_files", "movie_files", "photos", "books", "audiobooks"}

// renameFreeFolder renames <media>/Open Media to <media>/Free Resources and
// rewrites libraries.root_path and every abs_path under it, in that order:
// the folder is renamed first, then the rows in one transaction, and if the
// transaction fails the folder is renamed back. The marker is set only when
// there is nothing left to do, so a deferred rename is tried again at the
// next start.
//
// Deferred, touching nothing:
//   - the old folder is missing but rows still point into it (an unmounted
//     media folder — marking it done would strand those rows);
//   - both folders exist and the new one isn't empty (never merged blind).
//
// Seek-bar preview sprites are keyed by path (video.TrickplayKey), so each
// moved video's sprite folder is renamed to its new key; a failure there
// only means the sprites are made again by the next scan.
func (h *Handler) renameFreeFolder(ctx context.Context) {
	if h.appSetting(ctx, freeFolderRenamedKey) == "1" {
		return
	}
	media := h.cfg.MediaRoot
	if media == "" {
		return
	}
	from := filepath.Join(media, oldFreeDir)
	to := filepath.Join(media, openMediaDir)
	if from == to {
		return
	}
	// The prefixes rows may carry: as configured, and with links resolved
	// (a scanner may have stored either).
	prefixes := []string{from}
	if real, err := filepath.EvalSymlinks(from); err == nil && real != from {
		prefixes = append(prefixes, real)
	}

	st, err := os.Stat(from)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if n := h.rowsUnder(ctx, prefixes); n > 0 {
			slog.Warn("free resources: rename deferred, the old folder is missing but rows point into it",
				"folder", from, "rows", n)
			return
		}
		h.markFreeFolderRenamed(ctx)
		return
	case err != nil:
		slog.Warn("free resources: rename deferred", "folder", from, "err", err)
		return
	case !st.IsDir():
		slog.Warn("free resources: rename deferred, not a folder", "folder", from)
		return
	}
	if entries, err := os.ReadDir(to); err == nil {
		if len(entries) > 0 {
			slog.Warn("free resources: rename deferred, both folders exist", "from", from, "to", to)
			return
		}
		if err := os.Remove(to); err != nil {
			slog.Warn("free resources: rename deferred", "to", to, "err", err)
			return
		}
	}

	videos := h.videosUnder(ctx, prefixes)
	if err := os.Rename(from, to); err != nil {
		slog.Warn("free resources: rename deferred", "from", from, "to", to, "err", err)
		return
	}
	rows, err := h.repointPrefix(ctx, prefixes, to)
	if err != nil {
		if back := os.Rename(to, from); back != nil {
			slog.Error("free resources: rows not updated and the folder couldn't be put back",
				"from", from, "to", to, "err", err, "rename_back", back)
			return
		}
		slog.Warn("free resources: rename undone, rows not updated", "err", err)
		return
	}
	sprites := h.moveTrickplay(videos, prefixes, to)
	h.markFreeFolderRenamed(ctx)
	slog.Info("free resources: folder renamed", "from", from, "to", to, "rows", rows, "sprites", sprites)
}

func (h *Handler) markFreeFolderRenamed(ctx context.Context) {
	if err := h.saveAPIKey(ctx, freeFolderRenamedKey, "1"); err != nil {
		slog.Warn("free resources: mark renamed", "err", err)
	}
}

// underClause matches a column equal to a prefix or below it. substr, not
// LIKE: a path may hold % or _.
func underClause(col string, prefixes []string) (string, []any) {
	var parts []string
	var args []any
	for _, p := range prefixes {
		parts = append(parts, "("+col+" = ? OR substr("+col+", 1, ?) = ?)")
		args = append(args, p, len(p)+1, p+string(filepath.Separator))
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// rowsUnder counts the libraries and files whose path is under a prefix.
func (h *Handler) rowsUnder(ctx context.Context, prefixes []string) int {
	total := 0
	for _, t := range append([]string{"libraries"}, freePathTables...) {
		col := "abs_path"
		if t == "libraries" {
			col = "root_path"
		}
		where, args := underClause(col, prefixes)
		var n int
		if h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+t+" WHERE "+where, args...).Scan(&n) == nil {
			total += n
		}
	}
	return total
}

// movedVideo is a video row whose sprite folder is keyed by its old path.
type movedVideo struct {
	path  string
	mtime int64
	size  int64
}

func (h *Handler) videosUnder(ctx context.Context, prefixes []string) []movedVideo {
	var out []movedVideo
	for _, t := range []string{"tv_series_files", "movie_files"} {
		where, args := underClause("abs_path", prefixes)
		rows, err := h.db.QueryContext(ctx, "SELECT abs_path, mtime_unix, file_size_bytes FROM "+t+" WHERE "+where, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var v movedVideo
			if rows.Scan(&v.path, &v.mtime, &v.size) == nil {
				out = append(out, v)
			}
		}
		rows.Close()
	}
	return out
}

// newPath is p with its prefix (one of prefixes) replaced by to.
func newPath(p string, prefixes []string, to string) string {
	for _, pre := range prefixes {
		if p == pre {
			return to
		}
		if strings.HasPrefix(p, pre+string(filepath.Separator)) {
			return to + p[len(pre):]
		}
	}
	return p
}

// repointPrefix rewrites root_path and every abs_path under prefixes to sit
// under to, in one transaction. Returns the rows changed.
func (h *Handler) repointPrefix(ctx context.Context, prefixes []string, to string) (int64, error) {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var total int64
	for _, t := range append([]string{"libraries"}, freePathTables...) {
		col := "abs_path"
		if t == "libraries" {
			col = "root_path"
		}
		for _, pre := range prefixes {
			where, args := underClause(col, []string{pre})
			res, err := tx.ExecContext(ctx,
				"UPDATE "+t+" SET "+col+" = ? || substr("+col+", ?) WHERE "+where,
				append([]any{to, len(pre) + 1}, args...)...)
			if err != nil {
				return 0, err
			}
			n, _ := res.RowsAffected()
			total += n
		}
	}
	return total, tx.Commit()
}

// moveTrickplay renames each moved video's sprite folder to the key of its
// new path. Returns how many moved.
func (h *Handler) moveTrickplay(videos []movedVideo, prefixes []string, to string) int {
	root := h.trickplayCacheRoot()
	moved := 0
	for _, v := range videos {
		mt := time.Unix(v.mtime, 0)
		oldDir := filepath.Join(root, video.TrickplayKey(v.path, mt, v.size))
		if _, err := os.Stat(oldDir); err != nil {
			continue
		}
		newDir := filepath.Join(root, video.TrickplayKey(newPath(v.path, prefixes, to), mt, v.size))
		if os.Rename(oldDir, newDir) == nil {
			moved++
		}
	}
	return moved
}
