package web

// Books → Textbooks: open college textbooks from two catalogs.
//
//   - OpenStax (Rice University; CC BY, some CC BY-NC-SA) gets Free books'
//     whole treatment: its catalog is downloaded on Set up, and Add downloads
//     a book's PDF from OpenStax's own asset host into the Books library.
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
	"sort"
	"strings"
	"time"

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
	InLibrary, Downloading              bool
	BookID                              int64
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
	data["Cards"] = h.textbookCards(ctx, target, books)
	data["Total"] = len(all)
	h.render(w, "books_textbooks.html", data)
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

func (h *Handler) textbookCards(ctx context.Context, lib bookLibrary, books []textbooks.Book) []textbookCard {
	out := make([]textbookCard, 0, len(books))
	for _, b := range books {
		c := textbookCard{Slug: b.Slug, Title: b.Title, Byline: b.Byline(), License: textbooks.ShortLicense(b.License), Cover: b.Cover}
		if dst, err := textbookDestination(lib, b); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.BookID = h.bookIDAt(ctx, lib.ID, dst)
			} else {
				c.Downloading = h.textbookBusy(dst)
			}
		}
		out = append(out, c)
	}
	return out
}

// textbookDestination is <library>/Textbooks/<Title>.pdf.
func textbookDestination(lib bookLibrary, b textbooks.Book) (string, error) {
	dst := filepath.Join(lib.Root, textbooks.Folder, gutenberg.SafeName(b.Title, b.Slug)+".pdf")
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// textbookBusy reports whether a download into dst is running.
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
	dst, err := textbookDestination(lib, b)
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
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimTextbook(dst) {
			return fail(http.StatusConflict, "This book is already downloading.")
		}
		err := h.downloadTextbook(dctx, b, dst)
		h.releaseTextbook(dst)
		if err != nil {
			slog.Warn("openstax add", "slug", b.Slug, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this book: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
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

// downloadTextbook downloads b's PDF into a hidden temp beside dst, checks
// it is a PDF, and renames it into place.
func (h *Handler) downloadTextbook(ctx context.Context, b textbooks.Book, dst string) error {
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
	err = h.textbooksClient().PDF(ctx, b, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, textbooks.ErrTooLarge) {
		return fmt.Errorf("the book is larger than %d MB", textbooks.MaxPDFBytes>>20)
	}
	if err != nil {
		return err
	}
	if !fileIsPDF(tmpName) {
		return errors.New("OpenStax didn't send a PDF")
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(tmpName, dst)
}
