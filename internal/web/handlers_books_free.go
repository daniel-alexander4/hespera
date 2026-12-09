package web

// Books → Free books: browse Project Gutenberg's catalog and copy books into a
// Books library.
//
// Nothing here contacts Gutenberg until the user presses Set up — the podcast
// directory's rule (an outside service is reached by a user's action, never by
// a page render), which is why there is no Settings toggle. Search and browse
// read the local catalog (internal/gutenberg.Store); the only requests to
// gutenberg.org are the catalog download and the download of a book the user
// picked, and both are built from fixed URLs and an integer ebook number.
//
// Adding is synchronous, like a podcast subscribe: the user is looking at the
// card and needs to know whether it worked, so the reply is the finished state
// ("✓ Read", linking to the book) rather than a job id to poll.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
	"hespera/internal/pathguard"
)

const (
	gutenbergCatalogJob    = "gutenberg_catalog"
	gutenbergCatalogMaxAge = 30 * 24 * time.Hour
	// gutenbergLibraryKey is the Books library Add copies into when there is
	// more than one ("Adding to: …"). Unset → the first Books library.
	gutenbergLibraryKey = "gutenberg_library_id"
	// freeSectionCap bounds the Authors / Subjects sections of a search, like
	// the "/" palette's sections.
	freeSectionCap = 6
	freeMinQuery   = 2
	// projectURL is the contact Gutenberg asks automated clients to carry.
	projectURL = "https://github.com/daniel-alexander4/hespera"
	// staleTempAge: a download temp older than this belongs to a crashed add.
	staleTempAge = time.Hour
)

// gutenbergFetcher is the seam between the handlers and gutenberg.org — a
// Handler field like podcasts and powerOff, so no test makes a live request.
type gutenbergFetcher interface {
	Catalog(ctx context.Context, w io.Writer) error
	EPUB(ctx context.Context, id int, w io.Writer) error
}

func (h *Handler) gutenbergClient() gutenbergFetcher {
	if h.gutenberg != nil {
		return h.gutenberg
	}
	return gutenberg.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// --- libraries ---------------------------------------------------------------

type bookLibrary struct {
	ID   int64
	Name string
	Root string
}

func (h *Handler) bookLibraries(ctx context.Context) ([]bookLibrary, error) {
	return h.librariesOfType(ctx, "books")
}

// librariesOfType is every library of one type, oldest first.
func (h *Handler) librariesOfType(ctx context.Context, libType string) ([]bookLibrary, error) {
	rows, err := h.db.QueryContext(ctx, "SELECT id, name, root_path FROM libraries WHERE type=? ORDER BY id", libType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bookLibrary
	for rows.Next() {
		var l bookLibrary
		if err := rows.Scan(&l.ID, &l.Name, &l.Root); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// freeTarget is the library Add copies into: the saved choice while it is
// still a Books library, else the first one. ok=false when there is none.
func (h *Handler) freeTarget(ctx context.Context, libs []bookLibrary) (bookLibrary, bool) {
	if len(libs) == 0 {
		return bookLibrary{}, false
	}
	if saved, err := strconv.ParseInt(h.appSetting(ctx, gutenbergLibraryKey), 10, 64); err == nil {
		for _, l := range libs {
			if l.ID == saved {
				return l, true
			}
		}
	}
	return libs[0], true
}

// freeDestination is where ebook c lands in lib, and whether that path stays
// inside the library (it always should — SafeName strips separators and dot
// names — but the check is what makes it a property rather than a hope).
func freeDestination(lib bookLibrary, c gutenberg.Card) (string, error) {
	dst := filepath.Join(append([]string{lib.Root}, gutenberg.RelPath(c.ID, c.Title, c.Author)...)...)
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", fmt.Errorf("refusing a path outside the library: %s", dst)
	}
	return dst, nil
}

// bookIDAt is the books row for a file already in lib, 0 if not scanned yet.
// abs_path is stored symlink-resolved (bookscan), so the lookup resolves too.
func (h *Handler) bookIDAt(ctx context.Context, libID int64, path string) int64 {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	var id int64
	_ = h.db.QueryRowContext(ctx, "SELECT id FROM books WHERE library_id=? AND abs_path=?", libID, resolved).Scan(&id)
	return id
}

// --- catalog -----------------------------------------------------------------

type catalogJob struct {
	Active bool
	Failed bool
	Error  string
}

func (h *Handler) gutenbergJob(ctx context.Context) catalogJob {
	return h.latestCatalogJob(ctx, gutenbergCatalogJob)
}

// latestCatalogJob is the state of the newest job of a catalog-download type
// (Gutenberg's, Mutopia's).
func (h *Handler) latestCatalogJob(ctx context.Context, jobType string) catalogJob {
	var status, msg string
	err := h.db.QueryRowContext(ctx,
		"SELECT status, error FROM scan_jobs WHERE job_type=? ORDER BY id DESC LIMIT 1", jobType,
	).Scan(&status, &msg)
	if err != nil {
		return catalogJob{}
	}
	return catalogJob{
		Active: status == "queued" || status == "running",
		Failed: status == "failed",
		Error:  msg,
	}
}

// enqueueCatalogRefresh starts a catalog download unless one is already queued
// or running.
func (h *Handler) enqueueCatalogRefresh(ctx context.Context, createdBy string) {
	if h.gutenbergJob(ctx).Active {
		return
	}
	if _, err := h.jobs.EnqueueUnique(gutenbergCatalogJob, 0, createdBy, func(ctx context.Context, jobID, _ int64) error {
		return h.refreshCatalog(ctx, jobID)
	}); err != nil {
		slog.Warn("gutenberg: enqueue catalog refresh failed", "err", err)
	}
}

func (h *Handler) refreshCatalog(ctx context.Context, jobID int64) error {
	var buf bytes.Buffer
	if err := h.gutenbergClient().Catalog(ctx, &buf); err != nil {
		return fmt.Errorf("download the Project Gutenberg catalog: %w", err)
	}
	books, skipped, err := h.catalog.Replace(ctx, &buf)
	if err != nil {
		return fmt.Errorf("read the Project Gutenberg catalog: %w", err)
	}
	_, _ = h.db.ExecContext(ctx, "UPDATE scan_jobs SET progress_current=?, progress_total=? WHERE id=?", books, books, jobID)
	// The category tiles are the page's landing view and a full-catalog count;
	// computing them here keeps that cost off the first visit after a refresh.
	for _, lang := range []string{"en", ""} {
		_, _ = h.catalog.Categories(ctx, lang)
	}
	slog.Info("gutenberg catalog refreshed", "books", books, "skipped_rows", skipped)
	return nil
}

// --- page --------------------------------------------------------------------

type freeCard struct {
	ID       int
	Title    string
	Author   string
	CoverURL string
	// InLibrary: the file is already in the target library. BookID is its
	// books row (0 until a scan has ingested it), which makes the card's
	// button a Read link.
	InLibrary bool
	BookID    int64
	// The list view's columns: the author's years ("1775–1817"), the
	// language codes, the first subject heading and the year the book joined
	// Gutenberg. Each is "" when the catalog does not say.
	Lived    string
	Language string
	Subject  string
	Released string
	// Back is the page an Add without JS returns to (the action's define is
	// called with the card, so it cannot reach the page's own Back).
	Back string
}

// gutenbergLanguageNames names the catalog's two-letter codes, the languages
// Gutenberg holds more than a handful of books in. A code not here is shown
// as it is.
var gutenbergLanguageNames = map[string]string{
	"en": "English", "fr": "French", "de": "German", "fi": "Finnish", "nl": "Dutch",
	"it": "Italian", "es": "Spanish", "pt": "Portuguese", "hu": "Hungarian", "zh": "Chinese",
	"el": "Greek", "grc": "Ancient Greek", "la": "Latin", "sv": "Swedish", "eo": "Esperanto",
	"da": "Danish", "ca": "Catalan", "pl": "Polish", "tl": "Tagalog", "ja": "Japanese",
	"no": "Norwegian", "cy": "Welsh", "ru": "Russian", "cs": "Czech", "is": "Icelandic",
	"he": "Hebrew", "ga": "Irish", "ro": "Romanian", "af": "Afrikaans", "ang": "Old English",
}

// gutenbergLanguages is a book's ";"-separated codes as names, "en; fr" →
// "English, French".
func gutenbergLanguages(codes string) string {
	var out []string
	for _, c := range strings.Split(codes, ";") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if n, ok := gutenbergLanguageNames[strings.ToLower(c)]; ok {
			c = n
		}
		out = append(out, c)
	}
	return strings.Join(out, ", ")
}

// freeBookCols is Free books' list. Lived sorts by birth year, Released by
// the date the book joined Gutenberg, newest first on the first click.
var freeBookCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Author", Key: "author"},
	{Label: "Lived", Key: "lived", Num: true},
	{Label: "Language"},
	{Label: "Subject"},
	{Label: "Released", Key: "released", Num: true, Desc: true},
	{},
}

type freeFacet struct {
	Label string
	Count int
	Href  string
}

// freeQuery is the page's state, rendered back into every link so the
// language choice survives navigation.
type freeQuery struct {
	Q, Lang, Author, Subject, Category string
}

func readFreeQuery(r *http.Request) freeQuery {
	v := r.URL.Query()
	q := freeQuery{
		Q:        strings.TrimSpace(v.Get("q")),
		Lang:     v.Get("lang"),
		Author:   v.Get("author"),
		Subject:  v.Get("subject"),
		Category: v.Get("category"),
	}
	if q.Lang != "all" {
		q.Lang = "en"
	}
	return q
}

// sqlLang is the language filter the store takes ("" = every language).
func (q freeQuery) sqlLang() string {
	if q.Lang == "all" {
		return ""
	}
	return q.Lang
}

func (q freeQuery) values() url.Values {
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("q", q.Q)
	if q.Lang == "all" {
		v.Set("lang", "all")
	}
	set("author", q.Author)
	set("subject", q.Subject)
	set("category", q.Category)
	return v
}

// href builds a Free-books link carrying the language choice; kind/value pick
// a list (author/subject/category) and drop the search.
func (q freeQuery) href(kind, value string) string {
	v := url.Values{}
	if q.Lang == "all" {
		v.Set("lang", "all")
	}
	v.Set(kind, value)
	return "/books/free?" + v.Encode()
}

func (h *Handler) booksFree(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/books/free" {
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
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksFree", "err", err)
		return
	}
	target, hasLib := h.freeTarget(ctx, libs)
	q := readFreeQuery(r)
	job := h.gutenbergJob(ctx)
	ready := h.catalog.Ready()

	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Free books",
		"FreeTab":    true,
		"Query":      q,
		"Error":      r.URL.Query().Get("error"),
		"Added":      uploadAdded(r),
		"Back":       freeBackURL(r),
	}
	if !hasLib || !ready {
		data["NeedsLibrary"] = !hasLib
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "Books")
		data["MediaRoot"] = h.cfg.MediaRoot
		data["Library"] = target
		data["CatalogReady"] = ready
		switch {
		case hasLib && job.Active:
			data["CatalogPending"] = true
		case job.Failed && hasLib:
			data["Error"] = job.Error
			data["NeedsSetup"] = true
		default:
			data["NeedsSetup"] = true
		}
		h.render(w, "books_free.html", data)
		return
	}

	// A catalog a month old is refreshed in the background on the next visit;
	// the page keeps serving the current one meanwhile. So is one built before
	// the catalog kept Issued, birth years and subjects (NeedsRefill): its
	// list view shows those columns empty until the rebuild lands.
	if time.Since(h.catalog.RefreshedAt()) > gutenbergCatalogMaxAge || h.catalog.NeedsRefill() {
		h.enqueueCatalogRefresh(ctx, "user")
	}
	data["Library"] = target
	data["Libraries"] = libs
	data["CatalogDate"] = h.catalog.RefreshedAt().Format("2 Jan 2006")
	data["CatalogRefreshing"] = job.Active

	lang := q.sqlLang()
	var cards []gutenberg.Card
	var total int
	listKind, listValue := "", ""
	switch {
	case q.Author != "":
		listKind, listValue = gutenberg.KindAuthor, q.Author
		data["Heading"] = gutenberg.DisplayName(q.Author)
	case q.Subject != "":
		listKind, listValue = gutenberg.KindSubject, q.Subject
		data["Heading"] = q.Subject
	case q.Category != "":
		listKind, listValue = gutenberg.KindCategory, q.Category
		data["Heading"] = q.Category
	}
	// The list view's order: a list of one author/subject/category is by
	// title today, so Title is its marked default; a search's own order
	// (titles starting with the query first) is none of the columns.
	defSort := ""
	if listKind != "" {
		defSort = "title"
	}
	fl := newFreeList(w, r, freeBookCols, defSort)
	data["FreeList"] = fl
	order := gutenberg.Order{Key: fl.Sort, Desc: fl.Desc}
	size := listPageSize
	if fl.List {
		size = freeListRows
	}
	// The offset comes from the requested page; paginate clamps it against the
	// total the query returns, and a page past the end is re-read at the clamp.
	page := pageParam(r)
	offset := (page - 1) * size
	fetch := func(off int) ([]gutenberg.Card, int, error) {
		if listKind != "" {
			return h.catalog.ListFacet(ctx, listKind, listValue, lang, order, size, off)
		}
		return h.catalog.SearchTitles(ctx, q.Q, lang, order, size, off)
	}
	switch {
	case listKind != "":
		cards, total, err = fetch(offset)
	case len([]rune(q.Q)) >= freeMinQuery:
		data["Searching"] = true
		if r.URL.Query().Get("grid") != "1" {
			data["Authors"] = h.freeFacets(ctx, q, gutenberg.KindAuthor)
			data["Subjects"] = h.freeFacets(ctx, q, gutenberg.KindSubject)
		}
		cards, total, err = fetch(offset)
	default:
		cats, cerr := h.catalog.Categories(ctx, lang)
		if cerr != nil {
			httpError(w, 500, "internal server error", "load categories failed", "handler", "booksFree", "err", cerr)
			return
		}
		facets := make([]freeFacet, 0, len(cats))
		for _, c := range cats {
			facets = append(facets, freeFacet{Label: c.Value, Count: c.Count, Href: q.href("category", c.Value)})
		}
		data["Categories"] = facets
		h.render(w, "books_free.html", data)
		return
	}
	nav, clamped := paginateBy(page, total, size, "/books/free")
	if err == nil && clamped != offset {
		cards, _, err = fetch(clamped)
	}
	if err != nil {
		httpError(w, 500, "internal server error", "catalog query failed", "handler", "booksFree", "err", err)
		return
	}
	// The pager's links carry the order, so page 2 continues the sort.
	pv := fl.carry(r, q.values())
	nav.Query = template.URL(pv.Encode())
	data["Page"] = nav
	data["Total"] = total
	data["Cards"] = h.freeCards(ctx, target, cards, freeBackURL(r))
	// "Add all" only when the whole list is on this one page: a category runs
	// to thousands of books, and a button that adds 4,000 is not a button
	// anyone means to press.
	data["AddAll"] = listKind != "" && total >= 2 && total <= size

	if r.URL.Query().Get("grid") == "1" {
		h.renderFragment(w, "books_free.html", "free-cards", data)
		return
	}
	h.render(w, "books_free.html", data)
}

func (h *Handler) freeFacets(ctx context.Context, q freeQuery, kind string) []freeFacet {
	found, err := h.catalog.MatchFacets(ctx, kind, q.Q, q.sqlLang(), freeSectionCap)
	if err != nil {
		slog.Warn("gutenberg: facet search failed", "kind", kind, "err", err)
		return nil
	}
	out := make([]freeFacet, 0, len(found))
	for _, f := range found {
		label := f.Value
		if kind == gutenberg.KindAuthor {
			label = gutenberg.DisplayName(f.Value)
		}
		out = append(out, freeFacet{Label: label, Count: f.Count, Href: q.href(kind, f.Value)})
	}
	return out
}

func (h *Handler) freeCards(ctx context.Context, lib bookLibrary, cards []gutenberg.Card, back string) []freeCard {
	out := make([]freeCard, 0, len(cards))
	for _, c := range cards {
		lived, _, _ := gutenberg.Lifespan(c.Author)
		fc := freeCard{
			ID:       c.ID,
			Title:    gutenberg.ShortTitle(c.Title),
			Author:   gutenberg.DisplayName(c.Author),
			CoverURL: gutenberg.CoverURL(c.ID),
			Lived:    lived,
			Language: gutenbergLanguages(c.Language),
			Subject:  c.Subject,
			Released: gutenberg.IssuedYear(c.Issued),
			Back:     back,
		}
		if dst, err := freeDestination(lib, c); err == nil {
			if _, err := os.Stat(dst); err == nil {
				fc.InLibrary = true
				fc.BookID = h.bookIDAt(ctx, lib.ID, dst)
			}
		}
		out = append(out, fc)
	}
	return out
}

// --- actions -----------------------------------------------------------------

// freeBackURL is this page's own URL minus any error message — where a no-JS
// action on it returns to.
func freeBackURL(r *http.Request) string {
	v := r.URL.Query()
	v.Del("error")
	v.Del("added")
	v.Del("grid")
	if len(v) == 0 {
		return "/books/free"
	}
	return "/books/free?" + v.Encode()
}

// freeBack is the same-origin page an action returns to without JS: only a
// Free-books or Sheet-music URL, never an arbitrary one from the form.
func freeBack(r *http.Request, msg string) string {
	return booksBack(r.FormValue("back"), "/books/free", msg)
}

// booksBack accepts back only when it is one of the catalog tabs' own pages
// (the library choice is shared between them); anything else falls back to
// def.
func booksBack(back, def, msg string) string {
	ok := false
	for _, p := range []string{"/books/free", "/books/sheet", "/books/comics", "/books/textbooks"} {
		if back == p || strings.HasPrefix(back, p+"?") || strings.HasPrefix(back, p+"/") {
			ok = true
		}
	}
	if !ok || strings.ContainsAny(back, "\\\r\n") {
		back = def
	}
	if msg == "" {
		return back
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	return back + sep + "error=" + url.QueryEscape(msg)
}

// booksFreeSetup is the one-press start: create the Books library (and its
// folder) if there is none, then fetch the catalog.
func (h *Handler) booksFreeSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if msg, err := h.ensureBooksLibrary(ctx, r.FormValue("folder")); err != nil {
		httpError(w, 500, "internal server error", "create books library failed", "handler", "booksFreeSetup", "err", err)
		return
	} else if msg != "" {
		http.Redirect(w, r, freeBack(r, msg), http.StatusSeeOther)
		return
	}
	if !h.catalog.Ready() {
		h.enqueueCatalogRefresh(ctx, "user")
	}
	http.Redirect(w, r, "/books/free", http.StatusSeeOther)
}

// ensureBooksLibrary creates a Books library (and its folder) when there is
// none — the shared first step of the catalog tabs' Set up.
func (h *Handler) ensureBooksLibrary(ctx context.Context, folder string) (msg string, err error) {
	return h.ensureLibrary(ctx, "books", "Books", folder)
}

// ensureLibrary creates a library of libType named name (and its folder)
// when there is none of that type. folder is the user's choice ("" →
// <media>/<name>). msg is a refusal to show the user; err is a failure of
// Hespera's own.
func (h *Handler) ensureLibrary(ctx context.Context, libType, name, folder string) (msg string, err error) {
	libs, err := h.librariesOfType(ctx, libType)
	if err != nil || len(libs) > 0 {
		return "", err
	}
	folder = strings.TrimSpace(folder)
	if folder == "" {
		folder = filepath.Join(h.cfg.MediaRoot, name)
	}
	folder = filepath.Clean(folder)
	if !filepath.IsAbs(folder) || !pathguard.WithinRoot(folder, h.cfg.MediaRoot) {
		return "The folder must be inside your media folder (" + h.cfg.MediaRoot + ").", nil
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "Couldn't create the folder: " + err.Error(), nil
	}
	id, err := h.createLibrary(ctx, name, libType, folder)
	if err != nil {
		return "", err
	}
	slog.Info("created library", "type", libType, "library_id", id, "root", folder)
	// The folder may already hold some; list them too.
	if _, err := h.EnqueueLibraryScan(ctx, id, "user"); err != nil {
		slog.Warn("scan of new library failed to enqueue", "type", libType, "library_id", id, "err", err)
	}
	return "", nil
}

// booksFreeRefresh re-downloads the catalog now.
func (h *Handler) booksFreeRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	h.enqueueCatalogRefresh(r.Context(), "user")
	http.Redirect(w, r, freeBack(r, ""), http.StatusSeeOther)
}

// booksFreeStatus is what the "Getting the catalog…" page polls.
func (h *Handler) booksFreeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	job := h.gutenbergJob(r.Context())
	msg := ""
	if job.Failed {
		msg = job.Error
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":   h.catalog.Ready() && !job.Active,
		"pending": job.Active,
		"error":   msg,
	})
}

// booksFreeLibrary saves which Books library Add copies into.
func (h *Handler) booksFreeLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.FormValue("library"), 10, 64)
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksFreeLibrary", "err", err)
		return
	}
	for _, l := range libs {
		if l.ID == id {
			if err := h.saveAPIKey(ctx, gutenbergLibraryKey, strconv.FormatInt(id, 10)); err != nil {
				httpError(w, 500, "internal server error", "save library choice failed", "handler", "booksFreeLibrary", "err", err)
				return
			}
			http.Redirect(w, r, freeBack(r, ""), http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, freeBack(r, "That isn't a Books library."), http.StatusSeeOther)
}

// addResult is the Add reply the card renders.
type addResult struct {
	OK      bool   `json:"ok"`
	State   string `json:"state,omitempty"` // added | present
	BookID  int64  `json:"book_id,omitempty"`
	Href    string `json:"href,omitempty"`
	Message string `json:"message,omitempty"`
	// Final marks a refusal that pressing again can't change (the item itself
	// can't be added), so the page offers no Retry.
	Final bool `json:"final,omitempty"`
}

// booksFreeAdd copies one ebook into the target library and ingests it.
func (h *Handler) booksFreeAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addFreeBook(r.Context(), r.FormValue("id"))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, freeBack(r, res.Message), http.StatusSeeOther)
}

func (h *Handler) addFreeBook(ctx context.Context, rawID string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	id, err := strconv.Atoi(strings.TrimSpace(rawID))
	if err != nil || id <= 0 {
		return fail(http.StatusBadRequest, "That isn't a Project Gutenberg book number.")
	}
	book, err := h.catalog.Book(ctx, id)
	if err != nil {
		return fail(http.StatusNotFound, "That book isn't in the catalog.")
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		slog.Error("gutenberg add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		return fail(http.StatusConflict, "Set up a Books library first.")
	}
	dst, err := freeDestination(lib, book)
	if err != nil {
		slog.Error("gutenberg add: destination escaped the library", "id", id, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this book.")
	}

	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := h.downloadFreeBook(ctx, id, dst); err != nil {
			slog.Warn("gutenberg add", "id", id, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this book: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}

	scanner := bookscan.New(h.cfg, h.db)
	bookID, err := scanner.ScanFile(ctx, lib.ID, dst)
	if err != nil {
		slog.Warn("gutenberg add: ingest failed", "id", id, "path", dst, "err", err)
		return fail(http.StatusInternalServerError, "The book was saved but couldn't be added to the library: "+err.Error())
	}
	// The cover thumbnail is cosmetic and needs ffmpeg — leave it to the
	// background, like the scan chain does.
	_, _ = h.jobs.EnqueueUnique("book_thumb", lib.ID, "system", func(ctx context.Context, jobID, libID int64) error {
		return scanner.GenerateThumbsMissing(ctx, jobID, libID)
	})
	slog.Info("gutenberg add", "id", id, "outcome", state, "library_id", lib.ID, "book_id", bookID)
	return addResult{OK: true, State: state, BookID: bookID, Href: bookReaderHref(bookID)}, http.StatusOK
}

// downloadFreeBook writes ebook id to dst: into a hidden temp file in the same
// folder (the scanner and the folder watcher both skip dot-files, so neither
// sees a half-written book), checked to be a zip, then renamed into place.
func (h *Handler) downloadFreeBook(ctx context.Context, id int, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The folder is under the library root by construction; resolving it
	// catches a symlink inside the library pointing somewhere else.
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return fmt.Errorf("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)

	tmp, err := os.CreateTemp(dir, ".hespera-dl-*.epub")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // a no-op once renamed
	err = h.gutenbergClient().EPUB(ctx, id, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, gutenberg.ErrTooLarge) {
		return fmt.Errorf("it is larger than %d MB", gutenberg.MaxBookBytes>>20)
	}
	if err != nil {
		return err
	}
	if !isZipFile(tmpName) {
		return errors.New("the download wasn't an EPUB file")
	}
	// A file that appeared meanwhile is left alone. Two Adds of one book racing
	// past this check both rename, which is harmless: they downloaded the same
	// bytes.
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(tmpName, dst)
}

func isZipFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil {
		return false
	}
	return bytes.Equal(magic, []byte("PK\x03\x04"))
}

// archivePager pages an Internet Archive search for a free tab: total is
// the search's match count, held to the pages the archive will serve
// (iarchive.MaxResults), and query carries the tab's other parameters.
func archivePager(page, total int, basePath string, query url.Values) pageNav {
	if limit := iarchive.MaxResults / listPageSize * listPageSize; total > limit {
		total = limit
	}
	for k, v := range query {
		if len(v) == 0 || v[0] == "" {
			delete(query, k)
		}
	}
	nav, _ := paginate(page, total, basePath)
	nav.Query = template.URL(query.Encode())
	return nav
}

// withPage adds page to a tab's back link when it is past the first.
func withPage(back string, page int) string {
	if page <= 1 {
		return back
	}
	sep := "?"
	if strings.Contains(back, "?") {
		sep = "&"
	}
	return back + sep + "page=" + strconv.Itoa(page)
}

// archiveDownloader writes one of an archive.org item's files to w, capped
// at max bytes. *iarchive.Client is one; the free tabs' test fakes are others.
type archiveDownloader interface {
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

// downloadTo writes one of item id's files to path.
func downloadTo(ctx context.Context, src archiveDownloader, id, name, path string, max int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = src.Download(ctx, id, name, f, max)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// freeAddBusy reports whether a free tab's add into dst is running.
func (h *Handler) freeAddBusy(dst string) bool {
	h.freeAddMu.Lock()
	defer h.freeAddMu.Unlock()
	return h.freeAdds[dst]
}

// claimFreeAdd marks dst as being added; false when it already is. One map for
// every free tab: destinations never collide across libraries' folders.
func (h *Handler) claimFreeAdd(dst string) bool {
	h.freeAddMu.Lock()
	defer h.freeAddMu.Unlock()
	if h.freeAdds[dst] {
		return false
	}
	if h.freeAdds == nil {
		h.freeAdds = map[string]bool{}
	}
	h.freeAdds[dst] = true
	return true
}

func (h *Handler) releaseFreeAdd(dst string) {
	h.freeAddMu.Lock()
	delete(h.freeAdds, dst)
	h.freeAddMu.Unlock()
}

// sweepStaleDownloads removes temps a crashed or killed add left behind — a
// file, or a folder (a zipped sheet-music piece being unpacked, a LibriVox
// book's parts). A temp is stale only when nothing in it has been written for
// staleTempAge: a folder's own mtime moves only when an entry is added or
// removed, so a live add writing into one part for over an hour would
// otherwise read as abandoned and be deleted out from under it.
func sweepStaleDownloads(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".hespera-dl-") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if newest := newestModTime(path); !newest.IsZero() && time.Since(newest) > staleTempAge {
			if os.RemoveAll(path) == nil {
				removed++
			}
		}
	}
	if removed > 0 {
		slog.Info("gutenberg: removed stale download temps", "dir", dir, "count", removed)
	}
}

// newestModTime is the latest mtime of path or anything under it; zero when
// none of it can be read.
func newestModTime(path string) time.Time {
	var newest time.Time
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest
}
