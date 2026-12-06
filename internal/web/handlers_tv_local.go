package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"hespera/internal/tvscan"
)

// Local shows: TV that TMDB doesn't know, kept from the review page by
// "Keep as a local show" (rules in internal/tvscan/local.go).

// unidentifiedScanCap bounds how many unidentified files the review page and
// the /tv banner read to group into folders.
const unidentifiedScanCap = 5000

// unidentifiedFolder is a folder of TV files the scanner found no episode
// numbers in (no SxxEyy, not under a season folder): they carry an empty
// guessed title, so the title groups on the review page never show them.
type unidentifiedFolder struct {
	LibraryID int64
	Dir       string // absolute
	Rel       string // relative to the library root, for display
	Name      string // the local show's name if kept: the folder's own name
	FileCount int
	fileIDs   []int64
}

// unidentifiedFolders groups the unmatched, non-extra files with no identity by
// library and parent folder.
func (h *Handler) unidentifiedFolders(ctx context.Context, libraryID int64, dir string) ([]unidentifiedFolder, error) {
	q := `
SELECT f.id, f.library_id, f.abs_path, l.root_path
FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id
JOIN libraries l ON l.id = f.library_id
WHERE i.status = 'unmatched' AND i.guessed_title = '' AND f.is_extra = 0`
	var args []any
	if libraryID > 0 {
		q += ` AND f.library_id = ? AND substr(f.abs_path, 1, ?) = ?`
		prefix := dir + string(os.PathSeparator)
		args = append(args, libraryID, sqlSubstrLen(prefix), prefix)
	}
	q += ` ORDER BY f.id LIMIT ?`
	args = append(args, unidentifiedScanCap)
	rows, err := h.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct {
		lib int64
		dir string
	}
	groups := map[key]*unidentifiedFolder{}
	for rows.Next() {
		var id, lib int64
		var p, root string
		if err := rows.Scan(&id, &lib, &p, &root); err != nil {
			return nil, err
		}
		d := filepath.Dir(p)
		if libraryID > 0 && d != dir {
			continue
		}
		k := key{lib, d}
		g := groups[k]
		if g == nil {
			rel, err := filepath.Rel(root, d)
			if err != nil || rel == "." {
				rel = filepath.Base(d)
			}
			g = &unidentifiedFolder{LibraryID: lib, Dir: d, Rel: rel, Name: filepath.Base(d)}
			groups[k] = g
		}
		g.FileCount++
		g.fileIDs = append(g.fileIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]unidentifiedFolder, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rel != out[j].Rel {
			return strings.ToLower(out[i].Rel) < strings.ToLower(out[j].Rel)
		}
		return out[i].LibraryID < out[j].LibraryID
	})
	return out, nil
}

// tvMatchKeep is "Keep as a local show": POST either guessed_title (a title
// group from the review page) or library + dir (a folder of files with no
// episode numbers). The files become one local show, named after the title or
// the folder, and the browser goes to it.
func (h *Handler) tvMatchKeep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		httpError(w, 400, "bad request", "parse form failed", "handler", "tvMatchKeep", "err", err)
		return
	}
	var name string
	var fileIDs []int64
	if title := strings.TrimSpace(r.FormValue("guessed_title")); title != "" {
		name = title
		rows, err := h.db.QueryContext(r.Context(), `
SELECT file_id FROM tv_series_identities
WHERE lower(guessed_title) = lower(?) AND status = 'unmatched'`, title)
		if err != nil {
			httpError(w, 500, "internal server error", "db query failed", "handler", "tvMatchKeep", "err", err)
			return
		}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				fileIDs = append(fileIDs, id)
			}
		}
		rows.Close()
	} else {
		lib, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("library")), 10, 64)
		dir := filepath.Clean(strings.TrimSpace(r.FormValue("dir")))
		if lib <= 0 || !filepath.IsAbs(dir) {
			http.Error(w, "guessed_title, or library and dir, required", 400)
			return
		}
		folders, err := h.unidentifiedFolders(r.Context(), lib, dir)
		if err != nil {
			httpError(w, 500, "internal server error", "db query failed", "handler", "tvMatchKeep", "err", err)
			return
		}
		if len(folders) == 1 {
			name, fileIDs = folders[0].Name, folders[0].fileIDs
		}
	}

	seriesID, err := tvscan.KeepLocal(r.Context(), h.db, name, fileIDs)
	if err != nil {
		if errors.Is(err, tvscan.ErrNothingToKeep) || name == "" {
			if requestWantsJSON(r) {
				jsonError(w, "nothing left to keep — it may already be matched", http.StatusNotFound)
				return
			}
			http.Redirect(w, r, "/tv/match/review", http.StatusSeeOther)
			return
		}
		httpError(w, 500, "internal server error", "keep local show failed", "handler", "tvMatchKeep", "err", err)
		return
	}
	href := "/tv/series/" + url.PathEscape(seriesID)
	if requestWantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "series_id": seriesID, "href": href})
		return
	}
	http.Redirect(w, r, href, http.StatusSeeOther)
}

// validSeriesID accepts what a TV form may name a series by: a TMDB number or
// a local show's id.
func validSeriesID(s string) bool {
	if tvscan.IsLocalSeries(s) {
		return true
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

// seriesTitles is the name fallback for series with no TMDB metadata cached —
// every local show, and a TMDB show whose details fetch hasn't landed: the
// guessed title its matched files carry.
func (h *Handler) seriesTitles(ctx context.Context, ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := h.db.QueryContext(ctx, `
SELECT series_id, MIN(guessed_title) FROM tv_series_identities
WHERE status = 'matched' AND guessed_title != '' AND series_id IN (`+ph+`)
GROUP BY series_id`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, title string
		if rows.Scan(&id, &title) == nil {
			out[id] = title
		}
	}
	return out
}

// seriesName is a series' display name: TMDB's when cached, else its files'
// guessed title, else "".
func (h *Handler) seriesName(ctx context.Context, seriesID string) string {
	if name, _, _ := h.loadShowMetaSummary(ctx, seriesID); name != "" {
		return name
	}
	return h.seriesTitles(ctx, []string{seriesID})[seriesID]
}
