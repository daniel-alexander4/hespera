package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
)

// The books vertical's browse/read surfaces. Reading happens in the app window
// itself — a Chromium — so EPUB spine documents and CBZ page images render
// natively and PDFs through nib's vendored pdf.js; the server only lists,
// serves zip entries by exact name and whole files, stores the reading
// position, and writes a PDF's markup back into it (bookSave). No provider matching exists for
// books: everything shown is embedded or filename-derived metadata.

type bookCard struct {
	ID       int64
	Title    string
	Author   string
	HasThumb bool
	// Href is where the card opens: the reader for a book, /book/series for a
	// folder of comics shown as one card (ID is then its first episode, whose
	// cover the card shows, and Episodes counts them).
	Href     string
	Episodes int
}

// booksHome renders the paginated cover grid (alphabetical by title), with the
// same in-place `?grid=1` fragment paging the other browse grids use.
func (h *Handler) booksHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/books" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()

	libTabs, scope, lib := h.mediaHomeLibraries(r, "books", "/books")
	cards, nav, total, err := h.bookCardsPage(ctx, scope, pageParam(r), "/books")
	if err != nil {
		httpError(w, 500, "internal server error", "load books failed", "handler", "booksHome", "err", err)
		return
	}
	nav.Query = libraryQuery(lib)

	if r.URL.Query().Get("grid") == "1" {
		h.renderFragment(w, "books_home.html", "book-cards", map[string]any{"Cards": cards})
		return
	}

	libs, err := h.bookLibraries(ctx)
	if err != nil {
		httpError(w, 500, "internal server error", "load book libraries failed", "handler", "booksHome", "err", err)
		return
	}
	// The empty state covers no book at all, whether or not a Books library
	// exists: Free books, Sheet music and Comics each create an empty one at
	// Set up, and an empty grid rendered as a blank page (Pi 5 TV, 2026-12-05).
	data := map[string]any{
		"Breadcrumb":   []crumb{bcHome},
		"Title":        "Books",
		"LibraryTabs":  libTabs,
		"Cards":        cards,
		"Page":         nav,
		"LibraryEmpty": len(libs) == 0 || total == 0,
		"Deleted":      r.URL.Query().Get("deleted"),
		"Error":        r.URL.Query().Get("error"),
		"Added":        uploadAdded(r),
		"Back":         "/books",
	}
	// The upload needs a library to file into; the empty state still offers
	// it, since a first book is exactly what it is for.
	if lib, ok := h.freeTarget(ctx, libs); ok {
		data["Library"] = lib
	}
	h.render(w, "books_home.html", data)
}

type bookRow struct {
	id                    int64
	absPath               string
	format, title, author string
	pageCount             int
}

func (h *Handler) loadBook(ctx context.Context, id int64) (bookRow, error) {
	var b bookRow
	err := h.db.QueryRowContext(ctx,
		"SELECT id, abs_path, format, title, author, page_count FROM books WHERE id=?", id,
	).Scan(&b.id, &b.absPath, &b.format, &b.title, &b.author, &b.pageCount)
	return b, err
}

func (h *Handler) loadBookProgress(ctx context.Context, id int64) (spine int, frac float64, completed bool, err error) {
	var c int
	err = h.db.QueryRowContext(ctx,
		"SELECT spine_index, scroll_fraction, completed FROM book_reading_progress WHERE book_id=?", id,
	).Scan(&spine, &frac, &c)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil // never opened
	}
	return spine, frac, c == 1, err
}

// bookReadable reports whether the reader can open this format: parsed Tier-1
// archives plus PDF (which pdf.js renders, pdf_reader.js). format ” (corrupt Tier-1)
// and Tier-2 formats list but don't read.
func bookReadable(format string) bool {
	return format == "epub" || isComic(format) || format == "pdf"
}

// isComic: a page-image archive, zip (CBZ) or RAR (CBR). Their pages are read
// through bookscan.ComicEntry, which picks the decoder from the bytes.
func isComic(format string) bool { return format == "cbz" || format == "cbr" }

// bookReaderHref is where every "open this book" link goes: straight into the
// reader, which resumes at the stored place (and sends a format it can't read
// on to the detail page). The detail page stays one step away, through the
// reader bar's Details link, for Start over.
func bookReaderHref(id int64) string { return fmt.Sprintf("/book/reader?id=%d", id) }

// bookView is the detail page: cover, metadata, Read/Resume.
func (h *Handler) bookView(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	b, err := h.loadBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	spine, frac, completed, err := h.loadBookProgress(r.Context(), id)
	if err != nil {
		notePlaceUnread(r.Context(), "book", id, err)
	}
	unitName := "Chapter"
	if isComic(b.format) || b.format == "pdf" {
		unitName = "Page"
	}
	var thumb string
	_ = h.db.QueryRowContext(r.Context(), "SELECT thumb_path FROM books WHERE id=?", id).Scan(&thumb)
	h.render(w, "book_view.html", map[string]any{
		"Breadcrumb":  shelfCrumbs(h.collectionOf(r.Context(), bookCollectionQuery, id), bcBooks),
		"Title":       b.title,
		"ID":          b.id,
		"BookTitle":   b.title,
		"Author":      b.author,
		"Format":      strings.ToUpper(b.format),
		"Readable":    bookReadable(b.format),
		"PageCount":   b.pageCount,
		"UnitName":    unitName,
		"HasProgress": spine > 0 || frac > 0.01,
		"AtUnit":      spine + 1,
		"Completed":   completed,
		"HasThumb":    thumb != "" && thumb != "unavailable",
		"DeleteError": r.URL.Query().Get("error"),
	})
}

// bookReader opens the reading surface for one book. EPUB and CBZ step
// through zip entries (an iframe of spine documents / an image sequence); a
// PDF opens in pdf.js (pdf_reader.js) at its stored page. ?begin=1 starts from the
// top instead of the stored position; ?end=1 opens on the last page (Prev
// stepping back from the next episode of a series).
//
// A comic is read as part of its series: the comics either side of it in the
// same folder (comicNeighbors) are handed to the page, and paging past either
// end of this one carries on into them. The page names the comic and its place
// in the series, since nothing else on it does.
func (h *Handler) bookReader(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	b, err := h.loadBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !bookReadable(b.format) {
		http.Redirect(w, r, fmt.Sprintf("/books/view?id=%d", id), http.StatusSeeOther)
		return
	}
	clean, err := h.resolveMediaPath(b.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}

	var entries []string
	switch b.format {
	case "epub":
		m, err := bookscan.ParseEPUB(clean)
		if err != nil {
			httpError(w, 500, "book is unreadable", "epub parse failed", "handler", "bookReader", "err", err)
			return
		}
		entries = m.Spine
	case "cbz", "cbr":
		entries, err = bookscan.ComicPages(clean)
		if err != nil {
			httpError(w, 500, "book is unreadable", "comic parse failed", "handler", "bookReader", "err", err)
			return
		}
	}

	// A PDF's place is its page (spine_index = page-1). The server doesn't
	// count a PDF's pages, so the stored page goes through as it is and the
	// reader clamps it once pdf.js has opened the file.
	startIndex, startFrac := 0, 0.0
	if r.URL.Query().Get("end") == "1" {
		startIndex, startFrac = len(entries)-1, 1
	} else if r.URL.Query().Get("begin") != "1" {
		spine, frac, _, err := h.loadBookProgress(r.Context(), id)
		if err != nil {
			// Not the first page: the reader saves where it is, over the real place.
			httpError(w, 500, "Couldn't read your place in this book. Try again.", "saved place not read", "handler", "bookReader", "kind", "book", "id", id, "err", err)
			return
		}
		if spine >= 0 && (spine < len(entries) || b.format == "pdf") {
			startIndex, startFrac = spine, frac
		}
	}
	// The version a markup save hands back (bookSave), so a file changed
	// since this page was rendered is never silently overwritten.
	var fileVersion string
	if b.format == "pdf" {
		if fi, err := os.Stat(clean); err == nil {
			fileVersion = bookFileVersion(fi)
		}
	}
	var series comicPlace
	if isComic(b.format) {
		series = h.comicNeighbors(r.Context(), b)
	}
	entriesJSON, _ := json.Marshal(entries)
	h.render(w, "book_reader.html", map[string]any{
		"PrevBook":    series.prev,
		"NextBook":    series.next,
		"SeriesPos":   series.pos,
		"SeriesCount": series.count,
		// Every book opens straight into the reader from where it is listed,
		// so that is what it climbs back to; the detail page (Start over) is
		// the bar's Details link.
		"Breadcrumb":    shelfCrumbs(h.collectionOf(r.Context(), bookCollectionQuery, b.id), bcBooks),
		"Title":         b.title,
		"ID":            b.id,
		"BookTitle":     b.title,
		"Kind":          b.format,
		"EntriesJSON":   string(entriesJSON),
		"EntryCount":    len(entries),
		"StartIndex":    startIndex,
		"StartFraction": startFrac,
		"FileVersion":   fileVersion,
		"EPUB":          h.bookEPUB(r.Context(), b),
	})
}

// bookAsset serves one zip entry of an EPUB/CBZ by exact name:
// /book/asset/{id}/{entry path inside the archive}. Relative references inside
// EPUB spine documents (images, CSS) resolve to sibling asset URLs naturally.
// Names are looked up in the archive, never on the filesystem — traversal is
// impossible by construction.
func (h *Handler) bookAsset(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/book/asset/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(rest[:slash], 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	entry := rest[slash+1:]

	b, err := h.loadBook(r.Context(), id)
	if err != nil || (b.format != "epub" && !isComic(b.format)) {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveMediaPath(b.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}
	open := bookscan.ZipEntry
	if isComic(b.format) {
		open = bookscan.ComicEntry
	}
	rc, err := open(clean, entry)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", bookAssetMIME(entry))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// A book's (X)HTML and SVG are active content served from Hespera's origin.
	// The reader's iframe is already sandbox="allow-same-origin" (no scripts),
	// but a direct navigation to this URL has no iframe around it, so the
	// response carries the same sandbox itself: scripts, forms, popups and
	// plugins off, same origin kept so the reader can still reach into the
	// frame's document to paginate it (book_reader.js frameDoc/layout).
	w.Header().Set("Content-Security-Policy", bookAssetCSP)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, rc)
}

// bookAssetCSP is the policy on every /book/asset response; see bookAsset.
const bookAssetCSP = "sandbox allow-same-origin; script-src 'none'; object-src 'none'"

func bookAssetMIME(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".xhtml", ".xml":
		return "application/xhtml+xml"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// bookFile streams the whole source file — what the PDF reader's pdf.js
// opens (range requests, so a large textbook's first page shows early).
func (h *Handler) bookFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "/book/file/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b, err := h.loadBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveMediaPath(b.absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", http.StatusInternalServerError)
		return
	}
	ct := map[string]string{
		"pdf":  "application/pdf",
		"epub": "application/epub+zip",
		"cbz":  "application/vnd.comicbook+zip",
		"cbr":  "application/vnd.comicbook-rar",
	}[b.format]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, clean)
}

// bookArt serves the generated cover thumb.
func (h *Handler) bookArt(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "/art/book/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var thumb string
	if err := h.db.QueryRowContext(r.Context(), "SELECT thumb_path FROM books WHERE id=?", id).Scan(&thumb); err != nil {
		http.NotFound(w, r)
		return
	}
	// Revalidate rather than cache for a day: a cover chosen at /books/cover
	// replaces the file behind this same URL.
	h.serveGeneratedThumbCC(w, r, thumb, "no-cache")
}

// bookReadingProgress stores the reading position. Like the playback-progress
// upserts, completed is earn-only (MAX) — the reader reports it only when this
// session actually reached the end, and never revokes a finished flag.
func (h *Handler) bookReadingProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		BookID         int64   `json:"book_id"`
		SpineIndex     int     `json:"spine_index"`
		ScrollFraction float64 `json:"scroll_fraction"`
		Completed      bool    `json:"completed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.BookID <= 0 {
		jsonError(w, "invalid progress payload", http.StatusBadRequest)
		return
	}
	// The book must exist (FK would also catch it, but answer 404, not 500).
	if _, err := h.loadBook(r.Context(), req.BookID); errors.Is(err, sql.ErrNoRows) {
		jsonError(w, "book not found", http.StatusNotFound)
		return
	}
	if req.SpineIndex < 0 {
		req.SpineIndex = 0
	}
	if req.ScrollFraction < 0 {
		req.ScrollFraction = 0
	} else if req.ScrollFraction > 1 {
		req.ScrollFraction = 1
	}
	completed := 0
	if req.Completed {
		completed = 1
	}
	if req.SpineIndex == 0 && req.ScrollFraction == 0 {
		if spine, frac, _, _ := h.loadBookProgress(r.Context(), req.BookID); spine > 0 || frac > 0 {
			logProgressReset(r, "book", req.BookID, []any{spine, frac}, []any{0, 0})
		}
	}
	_, err := h.db.ExecContext(r.Context(), `
INSERT INTO book_reading_progress (book_id, spine_index, scroll_fraction, completed, updated_at)
VALUES (?, ?, ?, ?, datetime('now'))
ON CONFLICT(book_id) DO UPDATE SET
  spine_index=excluded.spine_index,
  scroll_fraction=excluded.scroll_fraction,
  completed=MAX(completed, excluded.completed),
  updated_at=datetime('now')`,
		req.BookID, req.SpineIndex, req.ScrollFraction, completed)
	if err != nil {
		jsonError(w, "store progress failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// bookCardsPage is one page of the cover grid over the libraries in scope:
// every row, grouped — a folder of comics is one card (a series), so the grid
// can't be paged in SQL; the page is cut from the grouped list. Same sort key
// as Free books, so a quote-led Gutenberg title files under its first word in
// both tabs. total counts rows, not cards.
func (h *Handler) bookCardsPage(ctx context.Context, scope libScope, page int, base string) ([]bookCard, pageNav, int, error) {
	all, err := h.loadBookList(ctx, scope, "ORDER BY "+gutenberg.TitleSort("title")+", id")
	if err != nil {
		return nil, pageNav{}, 0, err
	}
	cards := groupSeries(all)
	// Stable: equal keys keep the query's id order.
	sort.SliceStable(cards, func(i, j int) bool {
		return gutenberg.TitleSortKey(cards[i].Title) < gutenberg.TitleSortKey(cards[j].Title)
	})
	nav, offset := paginate(page, len(cards), base)
	return cards[min(offset, len(cards)):min(offset+listPageSize, len(cards))], nav, len(all), nil
}

// loadBookRecentlyAdded feeds the Recently Added Books carousels — newest rows
// across the libraries in scope, a series as one card placed at its newest
// episode (so adding 39 episodes adds one card, not the whole row).
func (h *Handler) loadBookRecentlyAdded(ctx context.Context, scope libScope, limit int) ([]bookCard, error) {
	all, err := h.loadBookList(ctx, scope, "ORDER BY created_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	cards := groupSeries(all)
	if len(cards) > limit {
		cards = cards[:limit]
	}
	return cards, nil
}
