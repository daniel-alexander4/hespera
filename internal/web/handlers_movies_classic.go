package web

// Movies → Free movies → Classic films: the Internet Archive's feature films
// marked public domain (internal/classicfilms), searched and paged like
// Prelinger's. Add downloads the film's one playable copy, checks it against
// the archive's size and SHA-1, saves it as
// <Movies library>/Classic Films/<Title> (<Year>).mp4 and scans it; the
// library scan chain then matches it to TMDB like any file the user copied
// in. Rules: internal/classicfilms/CLAUDE.md.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hespera/internal/classicfilms"
	"hespera/internal/iarchive"
	"hespera/internal/moviescan"
	"hespera/internal/pathguard"
)

// classicFilmAddTimeout bounds one add (download, check, scan). The films
// measured were 0.4–0.85 GB, about a minute at archive.org's usual speed.
const classicFilmAddTimeout = time.Hour

// classicFetcher is the seam between the handlers and archive.org: a Handler
// field, so no test makes a live request.
type classicFetcher interface {
	Search(ctx context.Context, q, sort string, n, page int) ([]classicfilms.Film, int, error)
	Lookup(ctx context.Context, id string) (classicfilms.Film, bool, error)
	Files(ctx context.Context, id string) ([]iarchive.File, error)
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

func (h *Handler) classicClient() classicFetcher {
	if h.classicSrc != nil {
		return h.classicSrc
	}
	return classicfilms.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// movieSourceTab is one entry in Free movies' source row.
type movieSourceTab struct{ Key, Name string }

var movieSourceTabs = []movieSourceTab{{"blender", "Blender open movies"}, {"classic", "Classic films"}}

// moviesFreeSource reads ?src=: Classic films, or the Blender list.
func moviesFreeSource(r *http.Request) string {
	if r.FormValue("src") == "classic" {
		return "classic"
	}
	return "blender"
}

// classicFilmCard is one film on the page.
type classicFilmCard struct {
	classicfilms.Film
	InLibrary, Downloading bool
	FileID                 int64
	// Refused is why an earlier add found the film can't be added, "" if not.
	Refused string
	// Back is the page an Add returns to without JavaScript.
	Back string
}

// classicRefusal is why film id can't be added, "" when no add has said so.
func (h *Handler) classicRefusal(id string) string {
	h.freeAddMu.Lock()
	defer h.freeAddMu.Unlock()
	return h.classicRefused[id]
}

func (h *Handler) refuseClassic(id, why string) {
	h.freeAddMu.Lock()
	defer h.freeAddMu.Unlock()
	if h.classicRefused == nil {
		h.classicRefused = map[string]string{}
	}
	h.classicRefused[id] = why
}

func (c classicFilmCard) DownloadsText() string { return freeShowCount(c.Downloads) }

var classicFilmCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Year", Key: "year", Num: true, Desc: true},
	{Label: "Length", Num: true},
	{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
	{},
}

// moviesFreeClassic fills data with one page of the archive's search; the
// caller has the library and renders.
func (h *Handler) moviesFreeClassic(w http.ResponseWriter, r *http.Request, lib bookLibrary, data map[string]any) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	searching := len([]rune(q)) >= freeMinQuery
	if !searching {
		q = ""
	}
	data["Q"] = q
	data["Searching"] = searching
	fl := newFreeList(w, r, classicFilmCols, "")
	data["FreeList"] = fl
	page := pageParam(r)
	query := fl.carry(r, url.Values{"src": {"classic"}, "q": {q}})
	back := withPage("/movies/free?"+encodeNonEmpty(query), page)
	sctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	defer cancel()
	films, total, err := h.classicClient().Search(sctx, q, iarchive.SortParam(fl.Sort, fl.Desc), listPageSize, page)
	if err != nil {
		slog.Warn("classic films search failed", "err", err)
		data["SearchError"] = "The Internet Archive didn't answer. Try again in a moment."
	}
	cards := make([]classicFilmCard, 0, len(films))
	for _, f := range films {
		c := classicFilmCard{Film: f, Back: back, Refused: h.classicRefusal(f.ID)}
		if dst, err := classicFilmDestination(lib, f); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.FileID = h.movieFileIDAt(ctx, lib.ID, dst)
			} else {
				c.Downloading = h.freeAddBusy(dst)
			}
		}
		cards = append(cards, c)
	}
	data["ClassicFilms"] = cards
	data["Pager"] = archivePager(page, total, "/movies/free", query)
	data["ArchiveSearchURL"] = "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`collection:"` + classicfilms.CollectionID + `"`}}.Encode()
}

// classicFilmDestination is <library>/Classic Films/<Title> (<Year>).mp4.
func classicFilmDestination(lib bookLibrary, f classicfilms.Film) (string, error) {
	if !iarchive.ValidID(f.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dst := filepath.Join(lib.Root, classicfilms.Folder, f.FileName())
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// moviesFreeClassicBack is the page an Add returns to: back when it is the
// Classic films page, with msg as its error line.
func moviesFreeClassicBack(back, msg string) string {
	if !strings.HasPrefix(back, "/movies/free?") || strings.ContainsAny(back, "\\\r\n") {
		back = "/movies/free?src=classic"
	}
	if msg == "" {
		return back
	}
	return back + "&error=" + url.QueryEscape(msg)
}

func (h *Handler) moviesFreeClassicAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addClassicFilm(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, moviesFreeClassicBack(r.FormValue("back"), res.Message), http.StatusSeeOther)
}

// addClassicFilm downloads one film, scans it, and queues the library scan
// chain, which matches it to TMDB when a key is set.
func (h *Handler) addClassicFilm(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	// Only a film inside the filter is ever downloaded: the id comes from
	// the browser.
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	f, ok, err := h.classicClient().Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("classic film add: lookup failed", "id", id, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, "That isn't one of the Internet Archive's public-domain feature films.")
	}
	libs, err := h.librariesOfType(ctx, "movies")
	if err != nil {
		slog.Error("classic film add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	if len(libs) == 0 {
		return fail(http.StatusConflict, "Set up a Movies library first.")
	}
	lib := libs[0]
	dst, err := classicFilmDestination(lib, f)
	if err != nil {
		slog.Error("classic film add: destination escaped the library", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this film.")
	}
	// Bound to the server, not the request: leaving the page mustn't throw a
	// half-downloaded film away.
	dctx, cancelAdd := context.WithTimeout(h.bgCtx, classicFilmAddTimeout)
	defer cancelAdd()
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimFreeAdd(dst) {
			return fail(http.StatusConflict, "This film is already being added.")
		}
		err := h.downloadClassicFilm(dctx, f, dst)
		h.releaseFreeAdd(dst)
		if errors.Is(err, classicfilms.ErrSeveralParts) || errors.Is(err, classicfilms.ErrNoVideo) {
			// The item itself: no press will change it.
			slog.Info("classic film add", "id", f.ID, "outcome", "refused", "err", err)
			why := capitalize(err.Error()) + "."
			h.refuseClassic(f.ID, why)
			return addResult{Message: why, Final: true}, http.StatusUnprocessableEntity
		}
		if err != nil {
			slog.Warn("classic film add", "id", f.ID, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	fileID, err := moviescan.New(h.cfg, h.db).ScanFile(dctx, lib.ID, dst)
	if err != nil {
		slog.Warn("classic film add: scan failed", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "The film was saved but couldn't be added to the library: "+err.Error())
	}
	// The scan chain matches it to TMDB and makes its thumbnails.
	if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
		slog.Warn("classic film add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	slog.Info("classic film add", "id", f.ID, "outcome", state, "library_id", lib.ID, "movie_file_id", fileID)
	res := addResult{OK: true, State: state, BookID: fileID, Href: "/movie/player?file=" + strconv.FormatInt(fileID, 10)}
	if h.effectiveTMDBKey(ctx) == "" {
		res.Message = "Added. It shows under Movies once a TMDB key is set."
	}
	return res, http.StatusOK
}

// downloadClassicFilm downloads f's playable copy into a hidden folder beside
// dst, checks it against the archive's size and SHA-1, and renames it into
// place.
func (h *Handler) downloadClassicFilm(ctx context.Context, f classicfilms.Film, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	src := h.classicClient()
	files, err := src.Files(ctx, f.ID)
	if err != nil {
		return err
	}
	file, err := classicfilms.PickFile(files)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "film.mp4")
	if err := downloadChecked(ctx, src, f.ID, file, part, classicfilms.MaxFilmBytes); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}

// capitalize upper-cases s's first letter (an error string starts lower-case).
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
