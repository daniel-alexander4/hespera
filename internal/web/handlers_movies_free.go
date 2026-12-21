package web

// Movies → Free movies: the Blender Foundation's open movies (CC BY), a fixed
// list in internal/openmovies, each pinned to one Internet Archive file by
// size and SHA-1. Add downloads the file, checks it against the pin, saves it
// as <Movies library>/Blender/<Title> (<Year>).<ext>, scans it, and — with a
// TMDB key — matches it to the film's own TMDB id. Rules:
// internal/openmovies/CLAUDE.md.
//
// Nothing here contacts archive.org before an Add: the page is drawn from the
// list in the binary (the posters are the browser's own requests).

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hespera/internal/iarchive"
	"hespera/internal/moviescan"
	"hespera/internal/openmovies"
	"hespera/internal/pathguard"
	"hespera/internal/tmdb"
)

// openMovieAddTimeout bounds one add (download, check, scan). The largest film
// is 855 MB.
const openMovieAddTimeout = time.Hour

func (h *Handler) openMovieClient() archiveDownloader {
	if h.openMovieSrc != nil {
		return h.openMovieSrc
	}
	return iarchive.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// openMovieCard is one film on the page.
type openMovieCard struct {
	openmovies.Film
	InLibrary, Downloading bool
	FileID                 int64
}

func (h *Handler) moviesFree(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/movies/free" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	src := moviesFreeSource(r)
	key := moviesFreeCollection(src)
	lib, hasLib, err := h.findOpenLibrary(ctx, key, "movies")
	if err != nil {
		httpError(w, 500, "internal server error", "load free movies library failed", "handler", "moviesFree", "err", err)
		return
	}
	data := map[string]any{
		"Breadcrumb":   []crumb{bcHome, bcFree},
		"Title":        "Free movies",
		"Error":        r.URL.Query().Get("error"),
		"Src":          src,
		"MovieSources": movieSourceTabs,
		"FreeTab":      key,
		"SaveTo":       openSaveTo(key, "movies"),
	}
	if !hasLib {
		data["NeedsSetup"] = true
		h.render(w, "movies_free.html", data)
		return
	}
	if src == "classic" {
		h.moviesFreeClassic(w, r, lib, data)
		h.render(w, "movies_free.html", data)
		return
	}
	fl := newFreeList(w, r, openMovieCols, "")
	data["FreeList"] = fl
	cards := make([]openMovieCard, 0, len(openmovies.Films))
	for _, f := range openmovies.Films {
		c := openMovieCard{Film: f}
		if dst, err := openMovieDestination(lib, f); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.FileID = h.movieFileIDAt(ctx, lib.ID, dst)
			} else {
				c.Downloading = h.freeAddBusy(dst)
			}
		}
		cards = append(cards, c)
	}
	sortOpenMovies(cards, fl.Sort, fl.Desc)
	data["Cards"] = cards
	h.render(w, "movies_free.html", data)
}

// openMovieCols is Free movies' list: the film, then what CC BY asks to be
// credited, then its download size. With no ?sort= the list keeps the
// catalog's order, which is oldest first.
var openMovieCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Year", Key: "year", Num: true},
	{Label: "Length", Key: "length", Num: true},
	{Label: "Made by", Key: "credit"},
	{Label: "Licence", Key: "licence"},
	{Label: "Size", Key: "size", Num: true, Desc: true},
	{},
}

func sortOpenMovies(cards []openMovieCard, key string, desc bool) {
	slices.SortStableFunc(cards, func(a, b openMovieCard) int {
		switch key {
		case "title":
			return cmpText(a.Title, b.Title, desc)
		case "year":
			return cmpNum(a.Year, b.Year, desc)
		case "length":
			return cmpNum(a.Minutes, b.Minutes, desc)
		case "credit":
			return cmpText(a.Credit, b.Credit, desc)
		case "licence":
			return cmpText(a.Licence, b.Licence, desc)
		case "size":
			return cmpNum(a.Size, b.Size, desc)
		}
		return 0
	})
}

// openMovieDestination is <Open movies library>/<Title> (<Year>).<ext>.
func openMovieDestination(lib bookLibrary, f openmovies.Film) (string, error) {
	dst := filepath.Join(lib.Root, f.FileName())
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// movieFileIDAt is the movie_files row for a file already in lib, 0 if not
// scanned yet. abs_path is stored symlink-resolved, so the lookup resolves too.
func (h *Handler) movieFileIDAt(ctx context.Context, libID int64, path string) int64 {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	var id int64
	_ = h.db.QueryRowContext(ctx, "SELECT id FROM movie_files WHERE library_id=? AND abs_path=?", libID, resolved).Scan(&id)
	return id
}

// moviesFreeBack is the tab's page, with msg as its error line.
func moviesFreeBack(msg string) string {
	if msg == "" {
		return "/movies/free"
	}
	return "/movies/free?error=" + url.QueryEscape(msg)
}

// moviesFreeCollection is the Free Resources collection a Free movies source
// adds to.
func moviesFreeCollection(src string) string {
	if src == "classic" {
		return "classic"
	}
	return "movies"
}

// moviesFreeSetup makes the source's Free Resources library: the press that lets
// the tab reach archive.org.
func (h *Handler) moviesFreeSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg := ""
	if _, err := h.ensureOpenLibrary(r.Context(), moviesFreeCollection(moviesFreeSource(r)), "movies"); err != nil {
		slog.Warn("free movies setup", "err", err)
		msg = "Couldn't make the library: " + err.Error()
	}
	if moviesFreeSource(r) == "classic" {
		http.Redirect(w, r, moviesFreeClassicBack("", msg), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, moviesFreeBack(msg), http.StatusSeeOther)
}

func (h *Handler) moviesFreeAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addOpenMovie(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, moviesFreeBack(res.Message), http.StatusSeeOther)
}

func (h *Handler) addOpenMovie(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	// Only a film on the list is ever downloaded: the id comes from the browser.
	f, ok := openmovies.ByID(id)
	if !ok {
		return fail(http.StatusNotFound, "That isn't one of the open movies.")
	}
	lib, err := h.ensureOpenLibrary(ctx, "movies", "movies")
	if err != nil {
		slog.Error("open movie add: open movies library", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't make the Open movies library: "+err.Error())
	}
	dst, err := openMovieDestination(lib, f)
	if err != nil {
		slog.Error("open movie add: destination escaped the library", "id", f.ArchiveID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this film.")
	}
	// Bound to the server, not the request: leaving the page mustn't throw a
	// half-downloaded film away.
	dctx, cancelAdd := context.WithTimeout(h.bgCtx, openMovieAddTimeout)
	defer cancelAdd()
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimFreeAdd(dst) {
			return fail(http.StatusConflict, "This film is already being added.")
		}
		err := h.downloadOpenMovie(dctx, f, dst)
		h.releaseFreeAdd(dst)
		if err != nil {
			slog.Warn("open movie add", "id", f.ArchiveID, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	fileID, err := moviescan.New(h.cfg, h.db).ScanFile(dctx, lib.ID, dst)
	if err != nil {
		slog.Warn("open movie add: scan failed", "id", f.ArchiveID, "err", err)
		return fail(http.StatusInternalServerError, "The film was saved but couldn't be added to the library: "+err.Error())
	}
	matched := h.matchOpenMovie(dctx, fileID, f)
	// The library scan chain makes thumbnails and reprobes a failed probe; the
	// file itself is already listed.
	if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
		slog.Warn("open movie add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	slog.Info("open movie add", "id", f.ArchiveID, "outcome", state, "library_id", lib.ID, "movie_file_id", fileID, "matched", matched)
	res := addResult{OK: true, State: state, BookID: fileID, Href: "/movie/player?file=" + strconv.FormatInt(fileID, 10)}
	if !matched {
		// Without a TMDB key nothing in Movies can show it yet; it waits in the
		// review list like any other unmatched film.
		res.Message = "Added. It shows under Movies once a TMDB key is set."
	}
	return res, http.StatusOK
}

// matchOpenMovie gives the new file the film's own TMDB id — the list knows
// it, so there is nothing to guess — and fetches the film's details, as a
// manual match does. Without a TMDB key it does nothing: the grid needs those
// details, so the file waits in the review list for the key like any other.
// A file the user already matched or skipped is left alone.
func (h *Handler) matchOpenMovie(ctx context.Context, fileID int64, f openmovies.Film) bool {
	if h.effectiveTMDBKey(ctx) == "" {
		return false
	}
	matched, wrote := h.setOpenMovieMatch(ctx, fileID, f)
	if wrote {
		tmdbID := f.TMDBID
		h.enqueueMovieMetaFetch(ctx, fmt.Sprintf("movie-meta:%d", tmdbID), "movie_metadata_fetch",
			func(ctx context.Context, m *tmdb.Matcher) error { return m.FetchMovieMetadata(ctx, tmdbID) })
	}
	return matched
}

// setOpenMovieMatch writes the film's TMDB id onto an unmatched or new row.
// matched is whether the row is matched afterwards; wrote whether this call
// matched it (a row the user already matched or skipped is left alone).
func (h *Handler) setOpenMovieMatch(ctx context.Context, fileID int64, f openmovies.Film) (matched, wrote bool) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := h.db.ExecContext(ctx, `
UPDATE movie_files SET
  tmdb_id=?, match_status='matched', match_source='catalog', match_confidence=1.0, matched_at=?
WHERE id=? AND match_status IN ('', 'unmatched')`, f.TMDBID, now, fileID)
	if err != nil {
		slog.Warn("open movie add: match failed", "id", f.ArchiveID, "err", err)
		return false, false
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, true
	}
	var status string
	_ = h.db.QueryRowContext(ctx, "SELECT match_status FROM movie_files WHERE id=?", fileID).Scan(&status)
	return status == "matched", false
}

// downloadOpenMovie downloads f into a hidden folder beside dst, checks it
// against the pinned size and SHA-1, and renames it into place. The hidden
// folder is removed whatever happens (the scanner skips dot folders, and a
// crash's leftover is swept by the next add into the same folder).
func (h *Handler) downloadOpenMovie(ctx context.Context, f openmovies.Film, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return fmt.Errorf("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	tmp, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	part := filepath.Join(tmp, "film"+filepath.Ext(dst))
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	sum := sha1.New()
	cw := &countingWriter{w: io.MultiWriter(out, sum)}
	err = h.openMovieClient().Download(ctx, f.ArchiveID, f.File, cw, openmovies.MaxBytes)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, iarchive.ErrTooLarge) {
		return fmt.Errorf("the file is larger than %d MB", openmovies.MaxBytes>>20)
	}
	if err != nil {
		return err
	}
	if cw.n != f.Size || hex.EncodeToString(sum.Sum(nil)) != f.SHA1 {
		return errors.New("the download doesn't match the Internet Archive's copy of the film")
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}
