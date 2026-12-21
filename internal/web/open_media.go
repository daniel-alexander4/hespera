package web

// Free Resources: every free collection's files live in libraries of their own,
// under <media>/Free Resources/<Resource>, marked by libraries.collection, and show
// only on that collection's page (/free/<key>), never in My TV, Movies, Books or
// Audiobooks. Rules: internal/web/CLAUDE.md, Free Resources.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"hespera/internal/classicfilms"
	"hespera/internal/comics"
	"hespera/internal/gutenberg"
	"hespera/internal/librivox"
	"hespera/internal/ocw"
	"hespera/internal/opencourses"
	"hespera/internal/openmovies"
	"hespera/internal/pathguard"
	"hespera/internal/prelinger"
	"hespera/internal/sheetmusic"
	"hespera/internal/textbooks"
)

// openMediaDir is the tree's folder under the media folder: "Free Resources"
// since v0.85.0, when renameFreeFolder moved the old "Open Media" folder.
const openMediaDir = "Free Resources"

// openMediaMovedKey marks the one-time move of the free folders out of the
// user's own libraries as done (see moveToOpenMedia).
const openMediaMovedKey = "open_media_moved"

// openLib is one Free Resources library: the collection it belongs to (the Open
// Media hub key), its media type, its folder under Free Resources and its name.
type openLib struct {
	Key, Type, Rel, Name string
}

// openLibs is every Free Resources library. Classic films is the one collection
// with two: its features, and the films that come in parts, kept as TV shows
// in a folder inside it (scans never walk into another library's folder).
var openLibs = []openLib{
	{"books", "books", "Free Books", "Free books"},
	{"textbooks", "books", "Textbooks", "Textbooks"},
	{"sheet", "books", "Sheet Music", "Sheet music"},
	{"comics", "books", "Comics", "Comics"},
	{"audiobooks", "audiobooks", "Free Audiobooks", "Free audiobooks"},
	{"ocw", "tv", "College Courses", "College courses"},
	{"prelinger", "tv", "Archive Films", "Archive films"},
	{"soundies", "tv", "Soundies", "Soundies"},
	{"movies", "movies", "Open Movies", "Open movies"},
	{"classic", "movies", "Classic Films", "Classic films"},
	{"classic", "tv", filepath.Join("Classic Films", "Shorts"), "Classic film shorts"},
	{"art", "home_media", "Museum Art", "Museum art"},
}

func openLibFor(key, libType string) (openLib, bool) {
	for _, l := range openLibs {
		if l.Key == key && l.Type == libType {
			return l, true
		}
	}
	return openLib{}, false
}

// findOpenLibrary is the collection's library of libType, ok=false when none
// has been made yet.
func (h *Handler) findOpenLibrary(ctx context.Context, key, libType string) (bookLibrary, bool, error) {
	var l bookLibrary
	err := h.db.QueryRowContext(ctx,
		"SELECT id, name, root_path FROM libraries WHERE collection=? AND type=? ORDER BY id LIMIT 1",
		key, libType).Scan(&l.ID, &l.Name, &l.Root)
	if errors.Is(err, sql.ErrNoRows) {
		return bookLibrary{}, false, nil
	}
	if err != nil {
		return bookLibrary{}, false, err
	}
	return l, true, nil
}

// openLibrary is where the collection's files are: its library, or — before
// the first add has made it — the library that add will make, with ID 0. A page
// reads this to tell what is already added; nothing is created.
func (h *Handler) openLibrary(ctx context.Context, key, libType string) (bookLibrary, error) {
	l, ok, err := h.findOpenLibrary(ctx, key, libType)
	if err != nil || ok {
		return l, err
	}
	ol, known := openLibFor(key, libType)
	if !known {
		return bookLibrary{}, fmt.Errorf("no Free Resources library for %s/%s", key, libType)
	}
	return bookLibrary{Name: ol.Name, Root: filepath.Join(h.cfg.MediaRoot, openMediaDir, ol.Rel)}, nil
}

// ensureOpenLibrary is the collection's library of libType, made (folder and
// row) when there is none yet.
func (h *Handler) ensureOpenLibrary(ctx context.Context, key, libType string) (bookLibrary, error) {
	h.openMu.Lock()
	defer h.openMu.Unlock()
	if l, ok, err := h.findOpenLibrary(ctx, key, libType); err != nil || ok {
		return l, err
	}
	ol, known := openLibFor(key, libType)
	if !known {
		return bookLibrary{}, fmt.Errorf("no Free Resources library for %s/%s", key, libType)
	}
	root := filepath.Join(h.cfg.MediaRoot, openMediaDir, ol.Rel)
	if !pathguard.WithinRoot(root, h.cfg.MediaRoot) {
		return bookLibrary{}, fmt.Errorf("refusing a library outside the media folder: %s", root)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return bookLibrary{}, fmt.Errorf("couldn't create %s: %w", root, err)
	}
	res, err := h.db.ExecContext(ctx,
		"INSERT INTO libraries (name, type, root_path, collection) VALUES (?, ?, ?, ?)",
		ol.Name, libType, root, key)
	if err != nil {
		return bookLibrary{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return bookLibrary{}, err
	}
	// No scan: the library is new and empty, and whatever puts the first
	// file in it scans that file itself — a library scan queued here would
	// run beside that add and contend for the same rows.
	slog.Info("created library", "type", libType, "collection", key, "library_id", id, "root", root)
	return bookLibrary{ID: id, Name: ol.Name, Root: root}, nil
}

// --- what a list reads -------------------------------------------------------

// libScope chooses which libraries a list reads: the user's own (the zero
// value), one Free Resources collection, or every library (search, and home's
// Continue watching) — and, through inLibrary, one library inside the first
// two (a media home's library tab).
type libScope struct {
	key string
	all bool
	lib int64
}

// inLibrary narrows s to the one library id (0 leaves s as it is). The
// collection condition still applies, so an id outside s reads nothing.
func (s libScope) inLibrary(id int64) libScope {
	s.lib = id
	return s
}

var (
	ownLibraries = libScope{}
	allLibraries = libScope{all: true}
)

func collectionScope(key string) libScope { return libScope{key: key} }

// scopeMark is where a scoped query takes its condition on the file table's
// library, always aliased f.
const scopeMark = "/*libscope*/"

// scoped fills each scopeMark in q and returns the arguments that go first —
// every mark sits before the query's own placeholders.
func (s libScope) scoped(q string) (string, []any) {
	n := strings.Count(q, scopeMark)
	if s.all {
		return strings.ReplaceAll(q, scopeMark, ""), nil
	}
	cond := " AND f.library_id IN (SELECT id FROM libraries WHERE collection = ?)"
	args := make([]any, 0, 2*n)
	for range n {
		args = append(args, s.key)
		if s.lib != 0 {
			args = append(args, s.lib)
		}
	}
	if s.lib != 0 {
		cond += " AND f.library_id = ?"
	}
	return strings.ReplaceAll(q, scopeMark, cond), args
}

// --- the move out of the user's own libraries ---------------------------------

// legacyFolder is where a free collection used to save inside the user's own
// library of libType, and the folder inside its Free Resources library it moves to.
type legacyFolder struct {
	libType, folder string
	key, sub        string
}

func legacyFolders() []legacyFolder {
	out := []legacyFolder{
		{"books", gutenberg.Folder, "books", ""},
		{"books", textbooks.Folder, "textbooks", ""},
		{"books", sheetmusic.Folder, "sheet", ""},
		{"books", comics.Folder, "comics", ""},
		{"audiobooks", librivox.Folder, "audiobooks", librivox.Folder},
		{"audiobooks", opencourses.AudioFolder, "audiobooks", opencourses.AudioFolder},
		{"movies", openmovies.Folder, "movies", ""},
		{"movies", classicfilms.Folder, "classic", ""},
		{"tv", classicfilms.Folder, "classic", ""},
		{"tv", ocw.Folder, "ocw", ocw.Folder},
		{"tv", prelinger.Folder, "prelinger", ""},
	}
	for _, s := range opencourses.Sources {
		out = append(out, legacyFolder{"tv", s.Folder, "ocw", s.Folder})
	}
	return out
}

// fileTable is the table holding one row per file for a library type.
var fileTable = map[string]string{
	"tv": "tv_series_files", "movies": "movie_files", "books": "books", "audiobooks": "audiobooks",
}

// moveToOpenMedia moves what the free collections saved into the user's own
// libraries before Free Resources existed into the collections' libraries, once.
// Each file is renamed and its row updated in place — same id, new library and
// path — so progress, matches, local shows and covers stay with it; a rescan
// would instead delete the old row and lose them. It runs at boot, before any
// scan can be queued. A library whose folder is missing or empty (a drive not
// mounted yet) defers the whole move to the next start, as does any file that
// could not be moved; nothing is ever overwritten.
func (h *Handler) moveToOpenMedia(ctx context.Context) {
	if h.appSetting(ctx, openMediaMovedKey) == "1" {
		return
	}
	rows, err := h.db.QueryContext(ctx,
		"SELECT id, type, root_path FROM libraries WHERE collection='' AND type IN ('tv','movies','books','audiobooks') ORDER BY id")
	if err != nil {
		slog.Warn("open media: list libraries", "err", err)
		return
	}
	type own struct {
		id        int64
		typ, root string
	}
	var libs []own
	for rows.Next() {
		var l own
		if err := rows.Scan(&l.id, &l.typ, &l.root); err != nil {
			rows.Close()
			slog.Warn("open media: list libraries", "err", err)
			return
		}
		libs = append(libs, l)
	}
	rows.Close()

	complete := true
	rescan := map[int64]bool{}
	for _, l := range libs {
		if entries, err := os.ReadDir(l.root); err != nil || len(entries) == 0 {
			slog.Warn("open media: move deferred, library folder missing or empty", "library_id", l.id, "root", l.root)
			complete = false
			continue
		}
		root, err := filepath.EvalSymlinks(l.root)
		if err != nil {
			complete = false
			continue
		}
		for _, lf := range legacyFolders() {
			if lf.libType != l.typ {
				continue
			}
			src := filepath.Join(root, lf.folder)
			if !h.legacyHasFiles(ctx, l.id, src) {
				continue
			}
			dst, err := h.ensureOpenLibrary(ctx, lf.key, lf.libType)
			if err != nil {
				slog.Warn("open media: make library", "collection", lf.key, "type", lf.libType, "err", err)
				complete = false
				continue
			}
			to := filepath.Join(dst.Root, lf.sub)
			moved, skipped, failed := h.moveTree(ctx, l.typ, l.id, src, dst.ID, to)
			slog.Info("open media: moved", "collection", lf.key, "from_library", l.id, "from", src,
				"to", to, "moved", moved, "skipped", skipped, "failed", failed)
			if skipped+failed > 0 {
				complete = false
			}
			rescan[dst.ID] = true
		}
	}
	ids := make([]int64, 0, len(rescan))
	for id := range rescan {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if _, err := h.EnqueueLibraryScan(ctx, id, "user"); err != nil {
			slog.Warn("open media: scan failed to enqueue", "library_id", id, "err", err)
		}
	}
	if complete {
		if err := h.saveAPIKey(ctx, openMediaMovedKey, "1"); err != nil {
			slog.Warn("open media: save marker", "err", err)
		}
	}
}

// legacyHasFiles reports whether src still holds anything to move: the folder
// itself, or a row under it left by a move interrupted between its rename and
// its row update.
func (h *Handler) legacyHasFiles(ctx context.Context, libID int64, src string) bool {
	if fi, err := os.Stat(src); err == nil && fi.IsDir() {
		return true
	}
	var n int
	_ = h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+
		"SELECT 1 FROM tv_series_files WHERE library_id=? AND substr(abs_path,1,?)=? UNION ALL "+
		"SELECT 1 FROM movie_files WHERE library_id=? AND substr(abs_path,1,?)=? UNION ALL "+
		"SELECT 1 FROM books WHERE library_id=? AND substr(abs_path,1,?)=? UNION ALL "+
		"SELECT 1 FROM audiobooks WHERE library_id=? AND substr(abs_path,1,?)=?)",
		prefixArgs(libID, src, 4)...).Scan(&n)
	return n > 0
}

func prefixArgs(libID int64, dir string, times int) []any {
	p := dir + string(os.PathSeparator)
	var out []any
	for i := 0; i < times; i++ {
		out = append(out, libID, len(p), p)
	}
	return out
}

// moveTree moves every file under src (hidden ones and the hidden download
// folders aside) to the same place under to, and points each file's row at
// its new library and path. A row whose file an earlier, interrupted run
// already moved is pointed at it too. Folders src leaves empty are removed.
func (h *Handler) moveTree(ctx context.Context, libType string, fromLib int64, src string, toLib int64, to string) (moved, skipped, failed int) {
	table := fileTable[libType]

	// Rows an interrupted run renamed but never updated.
	if rows, err := h.db.QueryContext(ctx,
		"SELECT abs_path FROM "+table+" WHERE library_id=? AND substr(abs_path,1,?)=?",
		prefixArgs(fromLib, src, 1)...); err == nil {
		var stale []string
		for rows.Next() {
			var p string
			if rows.Scan(&p) == nil {
				stale = append(stale, p)
			}
		}
		rows.Close()
		for _, old := range stale {
			rel, err := filepath.Rel(src, old)
			if err != nil {
				continue
			}
			np := filepath.Join(to, rel)
			if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if _, err := os.Stat(np); err != nil {
				continue
			}
			if err := h.repointRow(ctx, table, fromLib, old, toLib, np); err != nil {
				slog.Warn("open media: update row", "path", np, "err", err)
				failed++
				continue
			}
			moved++
		}
	}

	var dirs []string
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return moved, skipped, failed
	}
	_ = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			slog.Warn("open media: read", "path", p, "err", err)
			failed++
			return nil
		}
		if p != src && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			failed++
			return nil
		}
		np := filepath.Join(to, rel)
		if _, err := os.Lstat(np); err == nil {
			slog.Warn("open media: not moved, a file is already there", "from", p, "to", np)
			skipped++
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(np), 0o755); err != nil {
			slog.Warn("open media: make folder", "path", filepath.Dir(np), "err", err)
			failed++
			return nil
		}
		if err := os.Rename(p, np); err != nil {
			slog.Warn("open media: move", "from", p, "to", np, "err", err)
			failed++
			return nil
		}
		if err := h.repointRow(ctx, table, fromLib, p, toLib, np); err != nil {
			slog.Warn("open media: update row", "path", np, "err", err)
			failed++
			return nil
		}
		moved++
		return nil
	})
	// Deepest first, so a parent empties before its turn; a folder still
	// holding something (a hidden download folder) just stays.
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
	return moved, skipped, failed
}

// repointRow moves the file row at old in fromLib to np in toLib, keeping its
// id. A row a scan already made at np (it holds no state yet) gives way first.
// A file no scan has seen has no row, which is fine: the library's scan adds it.
func (h *Handler) repointRow(ctx context.Context, table string, fromLib int64, old string, toLib int64, np string) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM "+table+" WHERE library_id=? AND abs_path=?", fromLib, old).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE library_id=? AND abs_path=?", toLib, np); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET library_id=?, abs_path=? WHERE id=?", toLib, np, id); err != nil {
		return err
	}
	return tx.Commit()
}

// openSaveTo is where a collection's library of libType keeps its files, as
// the page says it: "Free Resources/<Resource>".
func openSaveTo(key, libType string) string {
	ol, _ := openLibFor(key, libType)
	return filepath.Join(openMediaDir, ol.Rel)
}
