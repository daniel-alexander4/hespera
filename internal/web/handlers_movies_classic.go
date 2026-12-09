package web

// Movies → Free movies → Classic films: the Internet Archive's feature films
// marked public domain (internal/classicfilms), searched and paged like
// Prelinger's. Add downloads the film's one playable copy, checks it against
// the archive's size and SHA-1, saves it as
// <Movies library>/Classic Films/<Title> (<Year>).mp4 and scans it; the
// library scan chain then matches it to TMDB like any file the user copied
// in. An item of shorts or reels becomes a local show instead,
// <TV library>/Classic Films/<Title>/, one episode per part.
// Rules: internal/classicfilms/CLAUDE.md.

import (
	"context"
	"errors"
	"fmt"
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
	"hespera/internal/tvscan"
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
	// ShowHref is the show an earlier add made of the item's parts.
	ShowHref string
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
	tvLibs, _ := h.librariesOfType(ctx, "tv")
	cards := make([]classicFilmCard, 0, len(films))
	for _, f := range films {
		c := classicFilmCard{Film: f, Back: back, Refused: h.classicRefusal(f.ID)}
		if dst, err := classicFilmDestination(lib, f); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.FileID = h.movieFileIDAt(ctx, lib.ID, dst)
			} else if len(tvLibs) > 0 && classicShowPresent(tvLibs[0], f) {
				c.ShowHref = h.classicShowHref(ctx, f)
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

// classicShowDir is <TV library>/Classic Films/<Title>/, an item of parts.
func classicShowDir(lib bookLibrary, f classicfilms.Film) (string, error) {
	if !iarchive.ValidID(f.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dir := filepath.Join(lib.Root, classicfilms.Folder, f.ShowFolder())
	if !pathguard.WithinRoot(dir, lib.Root) || dir == filepath.Join(lib.Root, classicfilms.Folder) {
		return "", errors.New("destination escapes the library")
	}
	return dir, nil
}

// classicShowPresent reports whether an earlier add put f's parts in lib.
func classicShowPresent(lib bookLibrary, f classicfilms.Film) bool {
	dir, err := classicShowDir(lib, f)
	return err == nil && len(classicShowParts(dir)) > 0
}

// classicShowParts is the parts in a show's folder.
func classicShowParts(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") && strings.EqualFold(filepath.Ext(e.Name()), ".mp4") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// classicShowHref is the page of the show f's parts were kept as; /tv until
// the show exists.
func (h *Handler) classicShowHref(ctx context.Context, f classicfilms.Film) string {
	if sid := h.localShowNamed(ctx, f.ShowName()); sid != "" {
		return "/tv/series/" + url.PathEscape(sid)
	}
	return "/tv"
}

// addClassicFilm adds one item: a film is downloaded into the Movies library
// and the library scan chain matches it to TMDB when a key is set; an item
// of shorts or reels becomes a local show in the TV library.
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
	if _, err := os.Stat(dst); err == nil {
		return h.finishClassicFilm(ctx, dctx, f, lib, dst, "present")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	if tvLibs, _ := h.librariesOfType(ctx, "tv"); len(tvLibs) > 0 && classicShowPresent(tvLibs[0], f) {
		dir, _ := classicShowDir(tvLibs[0], f)
		return h.finishClassicShow(dctx, f, tvLibs[0], dir, "present")
	}
	// One claim per item, whichever it turns out to be.
	if !h.claimFreeAdd(dst) {
		return fail(http.StatusConflict, "This film is already being added.")
	}
	defer h.releaseFreeAdd(dst)
	src := h.classicClient()
	files, err := src.Files(dctx, f.ID)
	if err != nil {
		slog.Warn("classic film add: file list failed", "id", f.ID, "err", err)
		return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
	}
	choice, err := classicfilms.Pick(files)
	if errors.Is(err, classicfilms.ErrSeveralParts) || errors.Is(err, classicfilms.ErrNoVideo) || errors.Is(err, classicfilms.ErrTooManyParts) {
		// The item itself: no press will change it.
		slog.Info("classic film add", "id", f.ID, "outcome", "refused", "err", err)
		why := capitalize(err.Error()) + "."
		h.refuseClassic(f.ID, why)
		return addResult{Message: why, Final: true}, http.StatusUnprocessableEntity
	}
	if err != nil {
		return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
	}
	if choice.Parts == nil {
		if err := h.downloadClassicFilm(dctx, f.ID, choice.Film, dst); err != nil {
			slog.Warn("classic film add", "id", f.ID, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
		}
		return h.finishClassicFilm(ctx, dctx, f, lib, dst, "added")
	}
	// Shorts or reels: a show in the TV library, made if there is none.
	if msg, err := h.ensureLibrary(ctx, "tv", "TV", ""); err != nil || msg != "" {
		if err != nil {
			slog.Error("classic film add: TV library", "err", err)
			msg = "Couldn't set up a TV library."
		}
		return fail(http.StatusConflict, "This item is several films, which go to TV as a show. "+msg)
	}
	tvLibs, err := h.librariesOfType(ctx, "tv")
	if err != nil || len(tvLibs) == 0 {
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	dir, err := classicShowDir(tvLibs[0], f)
	if err != nil {
		slog.Error("classic film add: show folder escaped the library", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this show.")
	}
	if err := h.downloadClassicParts(dctx, f.ID, choice.Parts, dir); err != nil {
		slog.Warn("classic film add", "id", f.ID, "outcome", "failed", "parts", len(choice.Parts), "err", err)
		return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
	}
	return h.finishClassicShow(dctx, f, tvLibs[0], dir, "added")
}

// finishClassicFilm scans a film in place and queues the library scan chain,
// which matches it to TMDB and makes its thumbnails.
func (h *Handler) finishClassicFilm(ctx, dctx context.Context, f classicfilms.Film, lib bookLibrary, dst, state string) (addResult, int) {
	fileID, err := moviescan.New(h.cfg, h.db).ScanFile(dctx, lib.ID, dst)
	if err != nil {
		slog.Warn("classic film add: scan failed", "id", f.ID, "err", err)
		return addResult{Message: "The film was saved but couldn't be added to the library: " + err.Error()}, http.StatusInternalServerError
	}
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

// finishClassicShow scans a show's parts, keeps them as one local show named
// for the item, gives it the item's picture and queues the library scan
// chain (thumbnails, trickplay).
func (h *Handler) finishClassicShow(dctx context.Context, f classicfilms.Film, lib bookLibrary, dir, state string) (addResult, int) {
	scanner := tvscan.New(h.cfg, h.db)
	var ids []int64
	for _, p := range classicShowParts(dir) {
		id, err := scanner.ScanFile(dctx, lib.ID, p)
		if err != nil {
			slog.Warn("classic film add: scan failed", "id", f.ID, "file", p, "err", err)
			return addResult{Message: "The parts were saved but couldn't be added to the library: " + err.Error()}, http.StatusInternalServerError
		}
		ids = append(ids, id)
	}
	if _, err := tvscan.KeepLocal(dctx, h.db, f.ShowName(), ids); err != nil && !errors.Is(err, tvscan.ErrNothingToKeep) {
		slog.Warn("classic film add: keep failed", "id", f.ID, "err", err)
		return addResult{Message: "The parts were saved but couldn't be made a show: " + err.Error()}, http.StatusInternalServerError
	}
	h.saveLocalPoster(dctx, h.localShowNamed(dctx, f.ShowName()), f.ID)
	if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
		slog.Warn("classic film add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	slog.Info("classic film add", "id", f.ID, "outcome", state, "as", "show", "library_id", lib.ID, "parts", len(ids))
	return addResult{OK: true, State: state, Href: h.classicShowHref(dctx, f)}, http.StatusOK
}

// downloadClassicFilm downloads one file into a hidden folder beside dst,
// checks it against the archive's size and SHA-1, and renames it into place.
func (h *Handler) downloadClassicFilm(ctx context.Context, id string, file iarchive.File, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	tmp, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "film.mp4")
	if err := downloadChecked(ctx, h.classicClient(), id, file, part, classicfilms.MaxFilmBytes); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}

// downloadClassicParts downloads every part, each checked, into a hidden
// folder beside dir and renames the folder into place whole, so the show's
// folder only ever holds every part (a failed part leaves nothing).
func (h *Handler) downloadClassicParts(ctx context.Context, id string, parts []iarchive.File, dir string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, parent); err != nil {
		return errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(parent)
	tmp, err := os.MkdirTemp(parent, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	used := map[string]bool{}
	for _, p := range parts {
		name := classicfilms.PartFileName(p)
		for n := 2; used[strings.ToLower(name)]; n++ {
			name = strings.TrimSuffix(classicfilms.PartFileName(p), ".mp4") + " (" + strconv.Itoa(n) + ").mp4"
		}
		used[strings.ToLower(name)] = true
		if err := downloadChecked(ctx, h.classicClient(), id, p, filepath.Join(tmp, name), classicfilms.MaxFilmBytes); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
	}
	// An empty folder left by an earlier try is replaced; one holding files
	// is someone's and is never touched.
	if len(classicShowParts(dir)) > 0 {
		return errors.New("the show's folder already holds files")
	}
	_ = os.Remove(dir)
	return os.Rename(tmp, dir)
}

// capitalize upper-cases s's first letter (an error string starts lower-case).
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
