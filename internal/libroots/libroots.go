// Package libroots answers one question for the scanners: which folders under
// a library's root belong to another library. Library roots may nest — the
// Classic film shorts library sits inside the Classic films one, and a user's
// own library at the media folder holds Free Resources — and a folder that is
// another library's is never walked, so no file is ingested twice.
package libroots

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
)

// Nested is the set of other libraries' roots strictly inside root (both
// symlink-resolved, as the walks are), keyed by path. A query failure gives
// an empty set: the walk then behaves as it did before roots could nest.
func Nested(ctx context.Context, db *sql.DB, libraryID int64, root string) map[string]bool {
	out := map[string]bool{}
	rows, err := db.QueryContext(ctx, "SELECT root_path FROM libraries WHERE id != ?", libraryID)
	if err != nil {
		slog.Warn("libroots: read library roots", "err", err)
		return out
	}
	defer rows.Close()
	root = filepath.Clean(root)
	for rows.Next() {
		var p string
		if rows.Scan(&p) != nil || p == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		p = filepath.Clean(p)
		if p != root && strings.HasPrefix(p, root+string(filepath.Separator)) {
			out[p] = true
		}
	}
	return out
}

// Skip reports whether a walk should leave directory p alone because it is
// another library's root, and logs it at Debug when it does.
func Skip(nested map[string]bool, p string, d fs.DirEntry) bool {
	if d == nil || !d.IsDir() || !nested[p] {
		return false
	}
	slog.Debug("scan: skipped another library's folder", "path", p)
	return true
}
