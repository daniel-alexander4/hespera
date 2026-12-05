package web

import (
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hespera/internal/bookscan"
	"hespera/internal/pathguard"
)

// booksDelete removes one book from the library: it deletes the book's FILE
// from the library folder, then its row (reading progress goes with it by
// cascade) and its generated cover. Deleting the file is the point — a books
// library IS its folder, so a row dropped while the file stays would be
// re-added by the next scan.
//
// Guards: POST only (and same-origin, via the global csrfGuard); the file must
// resolve, symlinks followed, inside the root of the library the row belongs
// to, and must be a regular file — a row whose path points anywhere else is
// refused and nothing is touched. A file already gone from disk just has its
// row removed. A failed delete (permissions) leaves the row and reports the
// error on the book's page.
//
// After the file goes, folders it leaves empty are removed too, up to but
// never including the library root (Free books files live two folders deep,
// Project Gutenberg/<Author>/, and an emptied author folder is clutter). A
// folder with anything left in it stays: os.Remove refuses a non-empty one.
func (h *Handler) booksDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var absPath, title, libRoot string
	err = h.db.QueryRowContext(ctx,
		`SELECT b.abs_path, b.title, l.root_path FROM books b JOIN libraries l ON l.id = b.library_id WHERE b.id=?`, id,
	).Scan(&absPath, &title, &libRoot)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	back := func(reason string) {
		slog.Warn("book delete refused", "book_id", id, "path", absPath, "reason", reason)
		http.Redirect(w, r, "/books/view?id="+strconv.FormatInt(id, 10)+"&error="+url.QueryEscape(reason), http.StatusSeeOther)
	}

	removed := false
	if _, statErr := os.Lstat(absPath); statErr == nil {
		resolved, err := pathguard.ResolveExistingUnderRoot(libRoot, absPath)
		if err != nil || resolved == filepath.Clean(libRoot) {
			back("This file isn't inside the library's folder, so Hespera won't delete it.")
			return
		}
		fi, err := os.Stat(resolved)
		if err != nil || !fi.Mode().IsRegular() {
			back("This isn't a regular file, so Hespera won't delete it.")
			return
		}
		if err := os.Remove(resolved); err != nil {
			back("Couldn't delete the file: " + permissionHint(err))
			return
		}
		removed = true
		h.removeEmptyParents(filepath.Dir(resolved), libRoot)
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		back("Couldn't check the file: " + statErr.Error())
		return
	}

	if _, err := h.db.ExecContext(ctx, "DELETE FROM books WHERE id=?", id); err != nil {
		slog.Error("book delete: file removed but row delete failed", "book_id", id, "err", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	for _, name := range bookscan.ThumbFileNames(id) {
		_ = os.Remove(filepath.Join(h.cfg.DataDir, "thumbs", "books", name))
	}
	slog.Info("book deleted", "book_id", id, "path", absPath, "file_removed", removed)
	http.Redirect(w, r, "/books?deleted="+url.QueryEscape(title), http.StatusSeeOther)
}

// removeEmptyParents removes dir and then each parent while they are empty,
// stopping at (never removing) root or anything outside it. Symlinks in root
// are resolved first so the containment check compares like with like.
func (h *Handler) removeEmptyParents(dir, root string) {
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	root = filepath.Clean(root)
	for d := filepath.Clean(dir); d != root && pathguard.WithinRoot(d, root); d = filepath.Dir(d) {
		if err := os.Remove(d); err != nil {
			return // not empty (or not ours to remove): everything above it stays
		}
	}
}

// permissionHint turns the common failure into something actionable.
func permissionHint(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return "Hespera doesn't have permission to change that folder."
	}
	return err.Error()
}
