package web

// Deleting media from a library: a film, a TV episode or a whole show, an
// audiobook. The books delete (handlers_books_delete.go) set the shape and
// shares the file half: a library IS its folder, so the FILE is deleted —
// a row dropped while its file stays would be re-added by the next scan.
//
// Every file is checked before any is touched: it must resolve, symlinks
// followed, inside the root of the library its row belongs to, and be a
// regular file. One that fails refuses the whole delete and nothing changes.
// A file already gone from disk just loses its row. Subtitle and marker
// files named after the video (Film.srt, Film.en.srt, Film.edl, Film.nfo)
// go with it, and folders left empty are removed up to, never including,
// the library root. A failure part-way (permissions) keeps the rows of the
// files still on disk and reports why on the page the delete came from.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hespera/internal/museums"
	"hespera/internal/pathguard"
	"hespera/internal/photoscan"
)

// libraryFile is one media file to delete.
type libraryFile struct {
	ID      int64
	AbsPath string
	LibRoot string
	Thumb   string // a generated thumbnail to remove with it ('' = none)
}

// deletableFile checks one file. It returns the resolved path to remove, ""
// when the file is already gone, or a refusal for the user.
func deletableFile(absPath, libRoot string) (string, string) {
	if _, err := os.Lstat(absPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ""
		}
		return "", "Couldn't check the file: " + err.Error()
	}
	resolved, err := pathguard.ResolveExistingUnderRoot(libRoot, absPath)
	if err != nil || resolved == filepath.Clean(libRoot) {
		return "", "This file isn't inside the library's folder, so Hespera won't delete it."
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return "", "This isn't a regular file, so Hespera won't delete it."
	}
	return resolved, ""
}

// sidecarExts are the files named after a video that go with it.
var sidecarExts = map[string]bool{".srt": true, ".vtt": true, ".ass": true, ".ssa": true, ".sub": true, ".idx": true, ".edl": true, ".nfo": true}

// removeSidecars removes the regular files beside video named
// "<video stem>.<…>.<sidecar ext>". Best-effort: a sidecar that won't go is
// logged, never a reason to keep the video.
func removeSidecars(video string) {
	dir := filepath.Dir(video)
	stem := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video)) + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, stem) || !sidecarExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			slog.Warn("media delete: sidecar not removed", "path", filepath.Join(dir, name), "err", err)
		}
	}
}

// deleteLibraryFiles deletes files, all or nothing at the check: every file
// is checked first and one refusal touches nothing. Then each is removed (with
// its sidecars when sidecars is set), and deleteRow drops its row. It returns
// how many rows went, and a message for the user when it stopped.
func (h *Handler) deleteLibraryFiles(ctx context.Context, files []libraryFile, sidecars bool, deleteRow func(id int64) error) (int, string) {
	resolved := make([]string, len(files))
	for i, f := range files {
		p, refusal := deletableFile(f.AbsPath, f.LibRoot)
		if refusal != "" {
			slog.Warn("media delete refused", "path", f.AbsPath, "reason", refusal)
			return 0, refusal
		}
		resolved[i] = p
	}
	thumbs := filepath.Join(h.cfg.DataDir, "thumbs")
	done := 0
	for i, f := range files {
		if p := resolved[i]; p != "" {
			if err := os.Remove(p); err != nil {
				slog.Warn("media delete: file not removed", "path", p, "err", err)
				return done, "Couldn't delete " + filepath.Base(p) + ": " + permissionHint(err)
			}
			if sidecars {
				removeSidecars(p)
			}
			h.removeEmptyParents(filepath.Dir(p), f.LibRoot)
		}
		if err := deleteRow(f.ID); err != nil {
			slog.Error("media delete: file removed but row delete failed", "id", f.ID, "err", err)
			return done, "The file is gone but Hespera couldn't forget it. A library scan will."
		}
		if f.Thumb != "" && f.Thumb != "unavailable" && pathguard.WithinRoot(f.Thumb, thumbs) {
			_ = os.Remove(f.Thumb)
		}
		done++
		slog.Info("media deleted", "id", f.ID, "path", f.AbsPath, "file_removed", resolved[i] != "")
	}
	return done, ""
}

// fileGone reports a progress write refused because its file's row is gone:
// a player still open after the file was deleted (its own leave-the-page
// beacon, or another window) is a 404, not a server error.
func fileGone(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

// postOnly answers a non-POST with 405 and reports whether to go on.
func postOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

// withQuery adds k=v to a local path.
func withQuery(path, k, v string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + k + "=" + url.QueryEscape(v)
}

// deletedLanding is where a delete lands: the page the item was listed on —
// its media type's page (own), or its Free Resources collection's Added tab.
func deletedLanding(coll, own string) string {
	if col, ok := freeCollectionByKey(coll); ok {
		return col.Home() + "?tab=added"
	}
	return own
}

// movieDelete deletes a film: every matched file of its TMDB id.
func (h *Handler) movieDelete(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	ctx := r.Context()
	tmdbID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("tmdb_id")))
	if err != nil || tmdbID <= 0 {
		http.NotFound(w, r)
		return
	}
	rows, err := h.db.QueryContext(ctx,
		`SELECT f.id, f.abs_path, l.root_path, f.guessed_title FROM movie_files f JOIN libraries l ON l.id=f.library_id
		 WHERE f.tmdb_id=? AND f.match_status='matched' ORDER BY f.id`, tmdbID)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	var files []libraryFile
	title := ""
	for rows.Next() {
		var f libraryFile
		var guessed string
		if err := rows.Scan(&f.ID, &f.AbsPath, &f.LibRoot, &guessed); err == nil {
			files = append(files, f)
			if title == "" {
				title = guessed
			}
		}
	}
	rows.Close()
	if len(files) == 0 {
		http.NotFound(w, r)
		return
	}
	if t := strings.TrimSpace(r.FormValue("title")); t != "" {
		title = t
	}
	page := fmt.Sprintf("/movie/%d", tmdbID)
	landing := deletedLanding(h.collectionOf(ctx, movieCollectionQuery, tmdbID), "/movies")
	if _, msg := h.deleteLibraryFiles(ctx, files, true, func(id int64) error {
		_, err := h.db.ExecContext(ctx, "DELETE FROM movie_files WHERE id=?", id)
		return err
	}); msg != "" {
		http.Redirect(w, r, withQuery(page, "error", msg), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, withQuery(landing, "deleted", title), http.StatusSeeOther)
}

// tvFilesWhere loads TV files for a delete: the library file plus its
// episode thumbnail.
func (h *Handler) tvFilesWhere(ctx context.Context, where string, args ...any) ([]libraryFile, error) {
	rows, err := h.db.QueryContext(ctx,
		`SELECT f.id, f.abs_path, l.root_path, f.thumb_path FROM tv_series_files f
		 JOIN libraries l ON l.id=f.library_id
		 JOIN tv_series_identities i ON i.file_id=f.id
		 WHERE `+where+` ORDER BY f.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []libraryFile
	for rows.Next() {
		var f libraryFile
		if err := rows.Scan(&f.ID, &f.AbsPath, &f.LibRoot, &f.Thumb); err == nil {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

func (h *Handler) deleteTVRow(ctx context.Context) func(int64) error {
	return func(id int64) error {
		_, err := h.db.ExecContext(ctx, "DELETE FROM tv_series_files WHERE id=?", id)
		return err
	}
}

// dropShowChoice forgets a deleted show's audio/subtitle choice: called once
// the show, or its last episode, is deleted here. (A file that vanishes from
// disk leaves the choice: the show coming back — a re-download, an upgraded
// file — starts with it again.)
func (h *Handler) dropShowChoice(ctx context.Context, seriesID string) {
	if _, err := h.db.ExecContext(ctx, "DELETE FROM tv_series_track_prefs WHERE series_id=?", seriesID); err != nil {
		slog.Warn("tv track choice: drop failed", "series", seriesID, "err", err)
	}
}

// tvSeriesDelete deletes a whole show: every file matched to it, extras
// included.
func (h *Handler) tvSeriesDelete(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	ctx := r.Context()
	// Any id that names no show matches no files below and is a 404.
	seriesID := strings.TrimSpace(r.FormValue("series_id"))
	files, err := h.tvFilesWhere(ctx, "i.series_id=? AND i.status='matched'", seriesID)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	if len(files) == 0 {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	landing := deletedLanding(h.collectionOf(ctx, seriesCollectionQuery, seriesID), "/tv")
	if _, msg := h.deleteLibraryFiles(ctx, files, true, h.deleteTVRow(ctx)); msg != "" {
		http.Redirect(w, r, withQuery("/tv/series/"+url.PathEscape(seriesID), "error", msg), http.StatusSeeOther)
		return
	}
	h.dropShowChoice(ctx, seriesID)
	http.Redirect(w, r, withQuery(landing, "deleted", name), http.StatusSeeOther)
}

// tvEpisodeDelete deletes one episode's file and returns to its season.
func (h *Handler) tvEpisodeDelete(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	ctx := r.Context()
	fileID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("file")), 10, 64)
	if err != nil || fileID <= 0 {
		http.NotFound(w, r)
		return
	}
	var seriesID string
	var season int
	if err := h.db.QueryRowContext(ctx,
		"SELECT series_id, season_number FROM tv_series_identities WHERE file_id=?", fileID,
	).Scan(&seriesID, &season); err != nil {
		http.NotFound(w, r)
		return
	}
	files, err := h.tvFilesWhere(ctx, "f.id=?", fileID)
	if err != nil || len(files) == 0 {
		http.NotFound(w, r)
		return
	}
	page := fmt.Sprintf("/tv/season/?series=%s&season=%d", url.QueryEscape(seriesID), season)
	landing := deletedLanding(h.collectionOf(ctx, seriesCollectionQuery, seriesID), "/tv")
	if _, msg := h.deleteLibraryFiles(ctx, files, true, h.deleteTVRow(ctx)); msg != "" {
		http.Redirect(w, r, withQuery(page, "error", msg), http.StatusSeeOther)
		return
	}
	var left int
	_ = h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tv_series_identities WHERE series_id=? AND status='matched'", seriesID).Scan(&left)
	if left == 0 {
		page = landing // the show's last episode: its pages are gone too
		h.dropShowChoice(ctx, seriesID)
	}
	http.Redirect(w, r, withQuery(page, "deleted", strings.TrimSpace(r.FormValue("name"))), http.StatusSeeOther)
}

// audiobookDelete deletes an audiobook.
func (h *Handler) audiobookDelete(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	ctx := r.Context()
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var f libraryFile
	var title string
	if err := h.db.QueryRowContext(ctx,
		`SELECT a.id, a.abs_path, l.root_path, a.thumb_path, a.title FROM audiobooks a JOIN libraries l ON l.id=a.library_id WHERE a.id=?`, id,
	).Scan(&f.ID, &f.AbsPath, &f.LibRoot, &f.Thumb, &title); err != nil {
		http.NotFound(w, r)
		return
	}
	landing := deletedLanding(h.collectionOf(ctx, audiobookCollectionQuery, id), "/audiobooks")
	if _, msg := h.deleteLibraryFiles(ctx, []libraryFile{f}, false, func(id int64) error {
		_, err := h.db.ExecContext(ctx, "DELETE FROM audiobooks WHERE id=?", id)
		return err
	}); msg != "" {
		http.Redirect(w, r, withQuery(fmt.Sprintf("/audiobook/player?file=%d", id), "error", msg), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, withQuery(landing, "deleted", title), http.StatusSeeOther)
}

// photoDelete (POST /photos/delete?<the viewer's list>, form id) deletes one
// picture or clip: its file (a clip's same-stem sidecars too), its row
// (progress cascades), its grid thumbnail and cached rendition, and for a
// museum's work the art_works credit line, so the Museum art card offers Add
// again. It lands on the next photo of the same list (else the previous, else
// the list) saying what went. The file rules are deleteLibraryFiles'.
func (h *Handler) photoDelete(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	ctx := r.Context()
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var f libraryFile
	var kind, takenAt, coll string
	if err := h.db.QueryRowContext(ctx, `
SELECT p.id, p.abs_path, l.root_path, p.thumb_path, p.kind, p.taken_at, l.collection
FROM photos p JOIN libraries l ON l.id = p.library_id WHERE p.id=?`, id,
	).Scan(&f.ID, &f.AbsPath, &f.LibRoot, &f.Thumb, &kind, &takenAt, &coll); err != nil {
		http.NotFound(w, r)
		return
	}
	filters := parsePhotoFilters(r)
	filters.Coll = coll
	ctxQ := filters.query("")
	view := func(pid int64) string {
		u := "/photos/view?id=" + strconv.FormatInt(pid, 10)
		if ctxQ != "" {
			u += "&" + ctxQ
		}
		return u
	}
	// The way on, found before the row goes.
	prev, next := h.photoNeighbors(ctx, filters, id, takenAt)
	name := filepath.Base(f.AbsPath)
	key, rest := museums.KeyInName(strings.TrimSuffix(name, filepath.Ext(name)))
	if key != "" {
		name = rest
	}
	if _, msg := h.deleteLibraryFiles(ctx, []libraryFile{f}, kind == "video", func(id int64) error {
		_, err := h.db.ExecContext(ctx, "DELETE FROM photos WHERE id=?", id)
		return err
	}); msg != "" {
		http.Redirect(w, r, withQuery(view(id), "error", msg), http.StatusSeeOther)
		return
	}
	rendition := filepath.Join(h.cfg.DataDir, "thumbs", "photos", photoscan.ThumbFileNames(id)[1])
	if err := os.Remove(rendition); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("photo delete: rendition not removed", "path", rendition, "err", err)
	}
	if source, sid, ok := museums.ParseKey(key); ok && coll == "art" {
		if _, err := h.db.ExecContext(ctx, "DELETE FROM art_works WHERE source=? AND source_id=?", source, sid); err != nil {
			slog.Warn("photo delete: credit line", "key", key, "err", err)
		}
	}
	to := ""
	switch {
	case next > 0:
		to = view(next)
	case prev > 0:
		to = view(prev)
	default:
		to = "/photos"
		if ctxQ != "" {
			to += "?" + ctxQ
		}
		if col, ok := freeCollectionByKey(coll); ok {
			to = col.Home() + "?tab=added"
		}
	}
	http.Redirect(w, r, withQuery(to, "deleted", name), http.StatusSeeOther)
}
