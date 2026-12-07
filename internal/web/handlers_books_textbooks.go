package web

// Books → Textbooks: open college textbooks from two catalogs.
//
//   - OpenStax (Rice University; CC BY, some CC BY-NC-SA) gets Free books'
//     whole treatment: its catalog is downloaded on Set up, and Add builds the
//     book as an EPUB from OpenStax's online edition (real MathML, so every
//     formula survives) into the Books library — or, when OpenStax has no
//     online edition of it or the build fails, downloads its PDF from
//     OpenStax's own asset host. EPUB over PDF: see CLAUDE.md.
//   - The Open Textbook Library (University of Minnesota) is searched live
//     through its API when the user submits a search. It is a catalog, not a
//     host — each book lives on whatever site published it — so each result
//     opens the book's page there, in the user's browser, and what they
//     download comes in through handlers_books_intake.go.
//
// Nothing here contacts either source before the user acts.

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
	"sort"
	"strings"
	"time"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/pathguard"
	"hespera/internal/textbooks"
)

const (
	// otlTimeout bounds the live search made while the page renders.
	otlTimeout = 8 * time.Second
	// textbookCatalogTimeout bounds Set up's fetch of the 1 MB catalog.
	textbookCatalogTimeout = 30 * time.Second
	// textbookDownloadTimeout bounds one PDF download, which outlives the
	// request that started it.
	textbookDownloadTimeout = 30 * time.Minute
)

// textbooksFetcher is the seam between the handlers and the two sites Hespera
// itself contacts for Textbooks. A Handler field so no test makes a live
// request.
type textbooksFetcher interface {
	Catalog(ctx context.Context, w io.Writer) error
	PDF(ctx context.Context, b textbooks.Book, w io.Writer) error
	EPUB(ctx context.Context, b textbooks.Book, w io.Writer) error
	SearchOTL(ctx context.Context, q string) ([]textbooks.OTLBook, int, error)
}

func (h *Handler) textbooksClient() textbooksFetcher {
	if h.textbooksSrc != nil {
		return h.textbooksSrc
	}
	return textbooks.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// textbookCard is one OpenStax book on the page.
type textbookCard struct {
	Slug, Title, Byline, License, Cover string
	// Subject is the book's subjects, comma-separated; Format is what Add
	// gives (or gave) — EPUB or PDF, "" when an old catalog can't say yet.
	Subject, Format        string
	InLibrary, Downloading bool
	BookID                 int64
	Back                   string // the page to come back to after a non-JS Add
}

// textbookFacet is one subject button.
type textbookFacet struct {
	Label, Href string
	Count       int
	Active      bool
}

func (h *Handler) booksTextbooks(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/books/textbooks" {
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
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksTextbooks", "err", err)
		return
	}
	target, hasLib := h.freeTarget(ctx, libs)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	subject := strings.TrimSpace(r.URL.Query().Get("subject"))
	back := r.URL.Path
	if q != "" {
		back += "?q=" + url.QueryEscape(q)
	} else if subject != "" {
		back += "?subject=" + url.QueryEscape(subject)
	}
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Textbooks",
		"Q":          q,
		"Error":      r.URL.Query().Get("error"),
		"Added":      uploadAdded(r),
		"Back":       back,
	}
	if !hasLib || !h.openstax.Ready() {
		data["NeedsSetup"] = true
		data["NeedsLibrary"] = !hasLib
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "Books")
		data["MediaRoot"] = h.cfg.MediaRoot
		data["Library"] = target
		h.render(w, "books_textbooks.html", data)
		return
	}
	data["Library"] = target
	data["Libraries"] = libs
	data["ListDate"] = h.openstax.RefreshedAt().Format("2 Jan 2006")
	data["Incoming"] = h.incomingTray(r, intakeTextbooks.Key)
	data["OTLHome"] = textbooks.OTLHome

	all := h.openstax.Books()
	searching := len([]rune(q)) >= freeMinQuery
	data["Searching"] = searching
	var books []textbooks.Book
	switch {
	case searching:
		for _, b := range all {
			if b.Matches(q) {
				books = append(books, b)
			}
		}
		h.otlSection(ctx, q, data)
	default:
		data["Subjects"] = textbookFacets(all, subject)
		for _, b := range all {
			if subject == "" || containsString(b.Subjects, subject) {
				books = append(books, b)
			}
		}
		data["Subject"] = subject
	}
	fl := newFreeList(w, r, textbookCols, "")
	data["FreeList"] = fl
	cards := h.textbookCards(ctx, target, books, catalogHasArchiveIDs(all))
	for i := range cards {
		cards[i].Back = back
	}
	sortTextbooks(cards, fl.Sort, fl.Desc)
	data["Cards"] = cards
	data["Total"] = len(all)
	data["OTLList"] = subFreeList(r, otlCols, "")
	h.render(w, "books_textbooks.html", data)
}

// textbookCols is the OpenStax list. With no ?sort= it keeps the catalog's
// order (or the search's).
var textbookCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Authors", Key: "authors"},
	{Label: "Subject", Key: "subject"},
	{Label: "Licence"},
	{Label: "Format"},
	{},
}

// otlCols is the Open Textbook Library's results, which keep the site's own
// order: no heading sorts.
var otlCols = []listCol{
	{Label: "Title"},
	{Label: "Author"},
	{Label: "Year", Num: true},
	{Label: "Licence"},
	{},
}

func sortTextbooks(cards []textbookCard, key string, desc bool) {
	slices.SortStableFunc(cards, func(a, b textbookCard) int {
		switch key {
		case "title":
			return cmpText(a.Title, b.Title, desc)
		case "authors":
			return cmpText(a.Byline, b.Byline, desc)
		case "subject":
			return cmpText(a.Subject, b.Subject, desc)
		}
		return 0
	})
}

// textbookFacets is one button per subject, by size, then name.
func textbookFacets(books []textbooks.Book, active string) []textbookFacet {
	counts := map[string]int{}
	for _, b := range books {
		for _, s := range b.Subjects {
			counts[s]++
		}
	}
	out := make([]textbookFacet, 0, len(counts)+1)
	for s, n := range counts {
		out = append(out, textbookFacet{Label: s, Count: n, Active: s == active,
			Href: "/books/textbooks?" + url.Values{"subject": {s}}.Encode()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Label < out[j].Label
	})
	return append([]textbookFacet{{Label: "All", Count: len(books), Active: active == "", Href: "/books/textbooks"}}, out...)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// otlSection fills the search's Open Textbook Library results — or the
// reason there are none, which never fails the page.
func (h *Handler) otlSection(ctx context.Context, q string, data map[string]any) {
	data["OTLSearchURL"] = textbooks.OTLSearchURL(q)
	ctx, cancel := context.WithTimeout(ctx, otlTimeout)
	defer cancel()
	books, total, err := h.textbooksClient().SearchOTL(ctx, q)
	if err != nil {
		slog.Warn("open textbook library search failed", "err", err)
		data["OTLError"] = "The Open Textbook Library didn't answer."
		return
	}
	data["OTL"] = books
	data["OTLTotal"] = total
	data["OTLSearched"] = true
}

// textbookCards builds the cards; withIDs is whether the catalog carries
// archive ids at all (catalogHasArchiveIDs), which decides what a book
// without one will be added as.
func (h *Handler) textbookCards(ctx context.Context, lib bookLibrary, books []textbooks.Book, withIDs bool) []textbookCard {
	out := make([]textbookCard, 0, len(books))
	for _, b := range books {
		c := textbookCard{Slug: b.Slug, Title: b.Title, Byline: b.Byline(), License: textbooks.ShortLicense(b.License), Cover: b.Cover,
			Subject: strings.Join(b.Subjects, ", ")}
		// What downloadTextbook will make: the EPUB when the catalog gives
		// the book's archive id. A catalog with no ids anywhere predates the
		// EPUB path and is refreshed on Add, so it can't say yet.
		switch {
		case b.UUID != "":
			c.Format = "EPUB"
		case withIDs:
			c.Format = "PDF"
		}
		if base, err := textbookBase(lib, b); err == nil {
			if dst := textbookPresent(base); dst != "" {
				c.InLibrary = true
				c.Format = strings.ToUpper(strings.TrimPrefix(filepath.Ext(dst), "."))
				c.BookID = h.bookIDAt(ctx, lib.ID, dst)
			} else {
				c.Downloading = h.textbookBusy(base)
			}
		}
		out = append(out, c)
	}
	return out
}

// textbookBase is <library>/Textbooks/<Title>, without an extension: the
// book is saved there as .epub, or as .pdf when it has to be the PDF.
func textbookBase(lib bookLibrary, b textbooks.Book) (string, error) {
	base := filepath.Join(lib.Root, textbooks.Folder, gutenberg.SafeName(b.Title, b.Slug))
	if !pathguard.WithinRoot(base+".epub", lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return base, nil
}

// textbookPresent is the copy of a book already in the library, the EPUB
// first; "" when there is none.
func textbookPresent(base string) string {
	for _, ext := range []string{".epub", ".pdf"} {
		if _, err := os.Stat(base + ext); err == nil {
			return base + ext
		}
	}
	return ""
}

// catalogHasArchiveIDs reports whether the saved catalog came from a fetch
// that asked for archive ids.
func catalogHasArchiveIDs(books []textbooks.Book) bool {
	for _, b := range books {
		if b.UUID != "" {
			return true
		}
	}
	return false
}

// textbookBusy reports whether a download into base is running.
func (h *Handler) textbookBusy(dst string) bool {
	h.textbookMu.Lock()
	defer h.textbookMu.Unlock()
	return h.textbookDownloads[dst]
}

// claimTextbook marks dst as downloading; false when it already is.
func (h *Handler) claimTextbook(dst string) bool {
	h.textbookMu.Lock()
	defer h.textbookMu.Unlock()
	if h.textbookDownloads[dst] {
		return false
	}
	if h.textbookDownloads == nil {
		h.textbookDownloads = map[string]bool{}
	}
	h.textbookDownloads[dst] = true
	return true
}

func (h *Handler) releaseTextbook(dst string) {
	h.textbookMu.Lock()
	delete(h.textbookDownloads, dst)
	h.textbookMu.Unlock()
}

// --- actions ---------------------------------------------------------------------

func textbooksBack(r *http.Request, msg string) string {
	return booksBack(r.FormValue("back"), "/books/textbooks", msg)
}

// booksTextbooksSetup is the tab's one-press start: the Books library if
// there is none, then OpenStax's catalog (1 MB, fetched while the user
// waits).
func (h *Handler) booksTextbooksSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if msg, err := h.ensureBooksLibrary(ctx, r.FormValue("folder")); err != nil {
		httpError(w, 500, "internal server error", "create books library failed", "handler", "booksTextbooksSetup", "err", err)
		return
	} else if msg != "" {
		http.Redirect(w, r, textbooksBack(r, msg), http.StatusSeeOther)
		return
	}
	if !h.openstax.Ready() {
		if err := h.refreshOpenStax(ctx); err != nil {
			http.Redirect(w, r, textbooksBack(r, "Couldn't get OpenStax's list of books: "+err.Error()), http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, "/books/textbooks", http.StatusSeeOther)
}

func (h *Handler) refreshOpenStax(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, textbookCatalogTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := h.textbooksClient().Catalog(ctx, &buf); err != nil {
		return err
	}
	n, err := h.openstax.Replace(buf.Bytes())
	if err != nil {
		return err
	}
	slog.Info("openstax catalog refreshed", "books", n)
	return nil
}

// booksTextbooksRefresh re-fetches the catalog now.
func (h *Handler) booksTextbooksRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg := ""
	if err := h.refreshOpenStax(r.Context()); err != nil {
		msg = "Couldn't update the list of books: " + err.Error()
	}
	http.Redirect(w, r, textbooksBack(r, msg), http.StatusSeeOther)
}

func (h *Handler) booksTextbooksAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addTextbook(r.Context(), r.FormValue("id"))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, textbooksBack(r, res.Message), http.StatusSeeOther)
}

func (h *Handler) addTextbook(ctx context.Context, slug string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	b, ok := h.openstax.Book(strings.TrimSpace(slug))
	if !ok {
		return fail(http.StatusNotFound, "That book isn't in OpenStax's list.")
	}
	libs, err := h.bookLibraries(ctx)
	if err != nil {
		slog.Error("openstax add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	lib, ok := h.freeTarget(ctx, libs)
	if !ok {
		return fail(http.StatusConflict, "Set up a Books library first.")
	}
	base, err := textbookBase(lib, b)
	if err != nil {
		slog.Error("openstax add: destination escaped the library", "slug", b.Slug, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this book.")
	}
	// The download and its scan are bound to the server, not the request: a
	// textbook runs to 100 MB, and leaving the page mustn't throw it away or
	// leave it saved but not in the library.
	dctx, cancel := context.WithTimeout(h.bgCtx, textbookDownloadTimeout)
	defer cancel()
	state := "present"
	dst := textbookPresent(base)
	if dst == "" {
		if !h.claimTextbook(base) {
			return fail(http.StatusConflict, "This book is already downloading.")
		}
		if b.UUID == "" && !catalogHasArchiveIDs(h.openstax.Books()) {
			// A catalog saved before the EPUB path has no archive ids; one
			// refresh gets them, and failing it only means the PDF. (A
			// current catalog without an id for this one book is OpenStax's
			// answer, so it isn't re-fetched on every Add.)
			if err := h.refreshOpenStax(dctx); err != nil {
				slog.Warn("openstax add: catalog refresh for the book's archive id failed", "slug", b.Slug, "err", err)
			} else if nb, ok := h.openstax.Book(b.Slug); ok {
				b = nb
			}
		}
		dst, err = h.downloadTextbook(dctx, b, base)
		h.releaseTextbook(base)
		if err != nil {
			slog.Warn("openstax add", "slug", b.Slug, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this book: "+err.Error())
		}
		state = "added"
	}
	bookID, err := h.ingest(dctx, lib, dst)
	if err != nil {
		slog.Warn("openstax add: ingest failed", "slug", b.Slug, "err", err)
		return fail(http.StatusInternalServerError, "The book was saved but couldn't be added to the library: "+err.Error())
	}
	// OpenStax's own title and authors, not the PDF's: the catalog names
	// every author, and the PDF's Info dict carries none worth listing.
	// (The scanner once listed Calculus Volume 1 as "Layer 1"; PDFMeta now
	// follows the trailer to the real Info dict.)
	if _, err := h.db.ExecContext(dctx, `UPDATE books SET title=?, author=? WHERE id=?`, b.Title, b.Byline(), bookID); err != nil {
		slog.Warn("openstax add: couldn't set the title", "slug", b.Slug, "err", err)
	}
	slog.Info("openstax add", "slug", b.Slug, "outcome", state, "library_id", lib.ID, "book_id", bookID)
	return addResult{OK: true, State: state, BookID: bookID, Href: bookReaderHref(bookID)}, http.StatusOK
}

// downloadTextbook saves book b at base: as an EPUB built from OpenStax's
// online edition when the catalog gives the book's archive id, else — or
// when that build fails for any reason but the server stopping — as its PDF.
// It returns the path written.
func (h *Handler) downloadTextbook(ctx context.Context, b textbooks.Book, base string) (string, error) {
	dir := filepath.Dir(base)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return "", fmt.Errorf("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	if b.UUID != "" {
		err := h.saveTextbookAs(ctx, base+".epub", func(w io.Writer) error {
			return h.textbooksClient().EPUB(ctx, b, w)
		}, func(tmp string) error {
			if _, err := bookscan.ParseEPUB(tmp); err != nil {
				return fmt.Errorf("the EPUB built from OpenStax's online edition didn't read back: %w", err)
			}
			return nil
		})
		if err == nil {
			return base + ".epub", nil
		}
		if ctx.Err() != nil {
			return "", err
		}
		slog.Warn("openstax add: no EPUB, adding the PDF", "slug", b.Slug, "err", err)
	}
	err := h.saveTextbookAs(ctx, base+".pdf", func(w io.Writer) error {
		return h.textbooksClient().PDF(ctx, b, w)
	}, func(tmp string) error {
		if !fileIsPDF(tmp) {
			return errors.New("OpenStax didn't send a PDF")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return base + ".pdf", nil
}

// saveTextbookAs writes one copy into a hidden temp beside dst, checks it,
// and renames it into place.
func (h *Handler) saveTextbookAs(ctx context.Context, dst string, fill func(io.Writer) error, check func(tmp string) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".hespera-dl-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	err = fill(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, textbooks.ErrTooLarge) {
		return fmt.Errorf("the book is larger than %d MB", textbooks.MaxPDFBytes>>20)
	}
	if err != nil {
		return err
	}
	if err := check(tmpName); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(tmpName, dst)
}
