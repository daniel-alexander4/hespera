package web

// Books → Comics: one search over four free comic libraries.
//
//   - Pepper&Carrot (David Revoy's webcomic, CC BY 4.0) gets Free books' whole
//     treatment: its episode list is downloaded on Set up, and Add downloads an
//     episode's pages and packs them into a CBZ in the Books library.
//   - The Internet Archive's comics collection is searched live through its
//     API when the user submits a search. Its copyright labels are whatever
//     the uploader typed, so nothing there is added in one press: each result
//     opens on archive.org, and the user downloads it there.
//   - The Digital Comic Museum and Comic Book Plus sit behind a Cloudflare
//     browser check and an account. They are a search form and a link that
//     open in the user's browser.
//
// Every download the user makes in their browser from those three comes in
// through handlers_books_intake.go: picked up from the Downloads folder, or
// uploaded. Nothing here contacts any source before the user acts.

import (
	"bytes"
	"context"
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

	"hespera/internal/comics"
	"hespera/internal/gutenberg"
	"hespera/internal/pathguard"
)

const (
	// archiveResults bounds the Internet Archive section of a search.
	archiveResults = 12
	// archiveTimeout bounds the live search made while the page renders.
	archiveTimeout = 8 * time.Second
	// episodeListTimeout bounds Set up's fetch of the 35 KB episode list.
	episodeListTimeout = 20 * time.Second
	// maxEpisodeBytes bounds one packed episode (a dozen ~450 KB pages).
	maxEpisodeBytes = 200 << 20
)

// comicsFetcher is the seam between the handlers and the two hosts Hespera
// itself contacts for Comics. A Handler field so no test makes a live request.
type comicsFetcher interface {
	EpisodeList(ctx context.Context, w io.Writer) error
	EpisodeCBZ(ctx context.Context, e comics.Episode, w io.Writer) error
	ArchiveSearch(ctx context.Context, q string, limit int) ([]comics.ArchiveItem, error)
}

func (h *Handler) comicsClient() comicsFetcher {
	if h.comicsSrc != nil {
		return h.comicsSrc
	}
	return comics.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// comicCard is one Pepper&Carrot episode on the page.
type comicCard struct {
	Number    int
	Title     string
	Pages     int
	Cover     string
	PageURL   string
	InLibrary bool
	BookID    int64
	Back      string // the page to come back to after a non-JS Add
}

// archiveRow is one Internet Archive result.
type archiveRow struct {
	Title, Creator, Year, Href string
}

func (h *Handler) booksComics(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/books/comics" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksComics", "err", err)
		return
	}
	target, hasLib := h.freeTarget(ctx, libs)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	back := r.URL.Path
	if q != "" {
		back += "?q=" + url.QueryEscape(q)
	}
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Comics",
		"Q":          q,
		"Error":      r.URL.Query().Get("error"),
		"Added":      uploadAdded(r),
		"Back":       back,
	}
	if !hasLib || !h.episodes.Ready() {
		data["NeedsSetup"] = true
		data["NeedsLibrary"] = !hasLib
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "Books")
		data["MediaRoot"] = h.cfg.MediaRoot
		data["Library"] = target
		h.render(w, "books_comics.html", data)
		return
	}
	data["Library"] = target
	data["Libraries"] = libs
	data["ListDate"] = h.episodes.RefreshedAt().Format("2 Jan 2006")
	data["Incoming"] = h.incomingTray(r, intakeComics.Key)
	data["DCMHome"] = comics.DCMHome
	data["CBPHome"] = comics.CBPHome

	fl := newFreeList(w, r, comicCols, "")
	data["FreeList"] = fl
	episodes := h.episodes.Episodes()
	searching := len([]rune(q)) >= freeMinQuery
	data["Searching"] = searching
	if searching {
		episodes = matchEpisodes(episodes, q)
		h.archiveSection(ctx, q, data)
		al := subFreeList(r, archiveCols, "")
		data["ArchiveList"] = al
		if rows, ok := data["Archive"].([]archiveRow); ok {
			sortArchiveRows(rows, al.Sort, al.Desc)
		}
		data["DCMAction"] = comics.DCMSearchAction
		data["CBPURL"] = comics.CBPSearchURL(q)
	} else {
		data["ArchiveBrowseURL"] = comics.ArchiveSearchURL("")
	}
	cards := h.comicCards(ctx, target, episodes)
	for i := range cards {
		cards[i].Back = back
	}
	sortComicCards(cards, fl.Sort, fl.Desc)
	data["Cards"] = cards
	data["AddAll"] = !searching && len(cards) >= 2
	h.render(w, "books_comics.html", data)
}

// comicCols is the Pepper&Carrot list, in episode order with no ?sort=.
var comicCols = []listCol{
	{Label: "Episode", Key: "episode", Num: true},
	{Label: "Title", Key: "title"},
	{Label: "Pages", Num: true},
	{},
}

// archiveCols is the Internet Archive's results: the archive's own order
// with no ?sort=, or sorted here over the results on the page.
// Their keys differ from comicCols' so one ?sort= orders one table.
var archiveCols = []listCol{
	{Label: "Title", Key: "ia-title"},
	{Label: "Creator", Key: "ia-creator"},
	{Label: "Year", Key: "ia-year", Num: true},
	{},
}

func sortComicCards(cards []comicCard, key string, desc bool) {
	slices.SortStableFunc(cards, func(a, b comicCard) int {
		switch key {
		case "episode":
			return cmpNum(a.Number, b.Number, desc)
		case "title":
			return cmpText(a.Title, b.Title, desc)
		}
		return 0
	})
}

func sortArchiveRows(rows []archiveRow, key string, desc bool) {
	slices.SortStableFunc(rows, func(a, b archiveRow) int {
		switch key {
		case "ia-title":
			return cmpText(a.Title, b.Title, desc)
		case "ia-creator":
			return cmpText(a.Creator, b.Creator, desc)
		case "ia-year":
			return cmpNum(firstYear(a.Year), firstYear(b.Year), desc)
		}
		return 0
	})
}

// matchEpisodes keeps the episodes whose title holds q — or all of them when
// q names the series.
func matchEpisodes(eps []comics.Episode, q string) []comics.Episode {
	lq := strings.ToLower(q)
	if strings.Contains(lq, "pepper") || strings.Contains(lq, "carrot") {
		return eps
	}
	var out []comics.Episode
	for _, e := range eps {
		if strings.Contains(strings.ToLower(e.Title), lq) {
			out = append(out, e)
		}
	}
	return out
}

// archiveSection fills the search's Internet Archive results — or the reason
// there are none, which never fails the page.
func (h *Handler) archiveSection(ctx context.Context, q string, data map[string]any) {
	data["ArchiveSearchURL"] = comics.ArchiveSearchURL(q)
	ctx, cancel := context.WithTimeout(ctx, archiveTimeout)
	defer cancel()
	items, err := h.comicsClient().ArchiveSearch(ctx, q, archiveResults)
	if err != nil {
		slog.Warn("internet archive search failed", "err", err)
		data["ArchiveError"] = "The Internet Archive didn't answer."
		return
	}
	rows := make([]archiveRow, 0, len(items))
	for _, it := range items {
		href := it.DetailsURL()
		if href == "" {
			continue
		}
		rows = append(rows, archiveRow{Title: it.Title, Creator: it.Creator, Year: it.Year, Href: href})
	}
	data["Archive"] = rows
	data["ArchiveSearched"] = true
}

func (h *Handler) comicCards(ctx context.Context, lib bookLibrary, eps []comics.Episode) []comicCard {
	out := make([]comicCard, 0, len(eps))
	for _, e := range eps {
		c := comicCard{Number: e.Number, Title: e.Title, Pages: e.Pages, Cover: e.CoverURL(), PageURL: e.PageURL()}
		if dst, err := episodeDestination(lib, e); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.BookID = h.bookIDAt(ctx, lib.ID, dst)
			}
		}
		out = append(out, c)
	}
	return out
}

// episodeDestination is <library>/Comics/Pepper&Carrot/Episode NN - Title.cbz.
func episodeDestination(lib bookLibrary, e comics.Episode) (string, error) {
	dst := filepath.Join(lib.Root, comics.Folder, comics.SeriesFolder,
		gutenberg.SafeName(e.FileName(), fmt.Sprintf("Episode %02d", e.Number))+".cbz")
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// --- actions ---------------------------------------------------------------------

func comicsBack(r *http.Request, msg string) string {
	return booksBack(r.FormValue("back"), "/books/comics", msg)
}

// booksComicsSetup is the tab's one-press start: the Books library if there
// is none, then Pepper&Carrot's episode list (35 KB, fetched while the user
// waits).
func (h *Handler) booksComicsSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if msg, err := h.ensureBooksLibrary(ctx, r.FormValue("folder")); err != nil {
		httpError(w, 500, "internal server error", "create books library failed", "handler", "booksComicsSetup", "err", err)
		return
	} else if msg != "" {
		http.Redirect(w, r, comicsBack(r, msg), http.StatusSeeOther)
		return
	}
	if !h.episodes.Ready() {
		if err := h.refreshEpisodes(ctx); err != nil {
			http.Redirect(w, r, comicsBack(r, "Couldn't get Pepper&Carrot's episode list: "+err.Error()), http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, "/books/comics", http.StatusSeeOther)
}

func (h *Handler) refreshEpisodes(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, episodeListTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := h.comicsClient().EpisodeList(ctx, &buf); err != nil {
		return err
	}
	n, err := h.episodes.Replace(buf.Bytes())
	if err != nil {
		return err
	}
	slog.Info("pepper&carrot episode list refreshed", "episodes", n)
	return nil
}

// booksComicsRefresh re-fetches the episode list now.
func (h *Handler) booksComicsRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg := ""
	if err := h.refreshEpisodes(r.Context()); err != nil {
		msg = "Couldn't update the episode list: " + err.Error()
	}
	http.Redirect(w, r, comicsBack(r, msg), http.StatusSeeOther)
}

func (h *Handler) booksComicsAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addEpisode(r.Context(), r.FormValue("id"))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, comicsBack(r, res.Message), http.StatusSeeOther)
}

func (h *Handler) addEpisode(ctx context.Context, rawID string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	n, err := strconv.Atoi(strings.TrimSpace(rawID))
	if err != nil || n <= 0 {
		return fail(http.StatusBadRequest, "That isn't an episode number.")
	}
	e, ok := h.episodes.Episode(n)
	if !ok {
		return fail(http.StatusNotFound, "That episode isn't in Pepper&Carrot's list.")
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		slog.Error("pepper&carrot add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		return fail(http.StatusConflict, "Set up a Books library first.")
	}
	dst, err := episodeDestination(lib, e)
	if err != nil {
		slog.Error("pepper&carrot add: destination escaped the library", "episode", n, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this episode.")
	}
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := h.downloadEpisode(ctx, e, dst); err != nil {
			slog.Warn("pepper&carrot add", "episode", n, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this episode: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	bookID, err := h.ingest(ctx, lib, dst)
	if err != nil {
		slog.Warn("pepper&carrot add: ingest failed", "episode", n, "err", err)
		return fail(http.StatusInternalServerError, "The episode was saved but couldn't be added to the library: "+err.Error())
	}
	slog.Info("pepper&carrot add", "episode", n, "outcome", state, "library_id", lib.ID, "book_id", bookID)
	return addResult{OK: true, State: state, BookID: bookID, Href: bookReaderHref(bookID)}, http.StatusOK
}

// downloadEpisode packs episode e into a hidden temp beside dst, checks the
// result reads as a comic, and renames it into place.
func (h *Handler) downloadEpisode(ctx context.Context, e comics.Episode, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return fmt.Errorf("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	tmp, err := os.CreateTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	cw := &cappedWriter{w: tmp, max: maxEpisodeBytes}
	err = h.comicsClient().EpisodeCBZ(ctx, e, cw)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if !isZipFile(tmpName) {
		return errors.New("the episode didn't pack into a comic")
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(tmpName, dst)
}

type cappedWriter struct {
	w   io.Writer
	max int64
	n   int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if c.n > c.max {
		return 0, fmt.Errorf("the episode is larger than %d MB", c.max>>20)
	}
	return c.w.Write(p)
}
