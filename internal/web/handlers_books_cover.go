package web

// A cover for a PDF, picked from its own pages.
//
// Nothing on the server can draw a PDF page (no rasterizer without a heavy
// dependency — bookscan marks a PDF's cover unavailable), but the browser
// already has pdf.js for the reader. So /books/cover shows each PDF's first
// pages, drawn by book_cover.js, and the one the user picks comes back as an
// image. The server only checks it is an image, scales it to the cover size
// the cover job uses, and keeps it as the book's cover (cover_manual=1, which
// a rescan and the cover job leave alone).

import (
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

	"hespera/internal/bookscan"
	"hespera/internal/video"
)

const (
	// coverPages is how many of a PDF's first pages are offered as its cover.
	coverPages = 5
	// maxCoverIDs bounds one cover page (an upload's zip adds at most
	// maxZipParts books).
	maxCoverIDs = maxZipParts
	// maxCoverBytes bounds the rendered page an upload sends.
	maxCoverBytes = 8 << 20
	// coverMaxDim matches the cover job's thumbnails.
	coverMaxDim = 480
)

// coverBook is one PDF on the cover page.
type coverBook struct {
	ID       int64
	Title    string
	Author   string
	HasThumb bool
	Manual   bool
}

// coverBack is where the cover page's Done returns: a path under /books or
// /book, else My books. Anything with that start is a path on this site
// (the template escapes it into an href), so the prefix is the whole check.
func coverBack(back string) string {
	if back == "/books" || strings.HasPrefix(back, "/books?") || strings.HasPrefix(back, "/books/") || strings.HasPrefix(back, "/book/") {
		return back
	}
	return "/books"
}

// coverHref is the cover page for the given books, returning to back.
func coverHref(ids []int64, back string) string {
	v := url.Values{}
	for _, id := range ids {
		v.Add("id", strconv.FormatInt(id, 10))
	}
	v.Set("back", back)
	return "/books/cover?" + v.Encode()
}

// bookCover is GET: the page of each PDF's first pages; and POST: keep one
// as the cover.
func (h *Handler) bookCover(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.bookCoverPage(w, r)
	case http.MethodPost:
		h.bookCoverSave(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (h *Handler) bookCoverPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var books []coverBook
	seen := map[int64]bool{}
	for _, raw := range r.URL.Query()["id"] {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if len(seen) > maxCoverIDs {
			break
		}
		var b coverBook
		var format, thumb string
		var manual int
		err = h.db.QueryRowContext(ctx,
			"SELECT id, title, author, format, thumb_path, cover_manual FROM books WHERE id=?", id,
		).Scan(&b.ID, &b.Title, &b.Author, &format, &thumb, &manual)
		if err != nil || format != "pdf" {
			continue
		}
		b.HasThumb = thumb != "" && thumb != "unavailable"
		b.Manual = manual == 1
		books = append(books, b)
	}
	if len(books) == 0 {
		http.NotFound(w, r)
		return
	}
	back := coverBack(r.URL.Query().Get("back"))
	// An upload sends its outcome along in back; say it here too, where the
	// user lands first.
	var outcome url.Values
	if u, err := url.Parse(back); err == nil {
		outcome = u.Query()
	}
	added, _ := strconv.Atoi(outcome.Get("added"))
	title := "Choose a cover"
	if len(books) > 1 {
		title = "Choose covers"
	}
	h.render(w, "book_cover.html", map[string]any{
		"Breadcrumb": []crumb{bcHome, bcBooks},
		"Title":      title,
		"Books":      books,
		"Back":       back,
		"Pages":      coverPages,
		"Added":      max(added, 0),
		"Error":      outcome.Get("error"),
	})
}

// bookCoverSave keeps an image of one of a PDF's pages as its cover. JSON
// in reply, for book_cover.js.
func (h *Handler) bookCoverSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code int, msg string) {
		writeJSON(w, code, map[string]any{"ok": false, "error": msg})
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCoverBytes+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(http.StatusBadRequest, "The page didn't arrive whole.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(http.StatusNotFound, "No such book.")
		return
	}
	var format string
	if err := h.db.QueryRowContext(ctx, "SELECT format FROM books WHERE id=?", id).Scan(&format); err != nil {
		fail(http.StatusNotFound, "No such book.")
		return
	}
	if format != "pdf" {
		fail(http.StatusBadRequest, "Only a PDF's cover is chosen from its pages.")
		return
	}
	page, _ := strconv.Atoi(r.FormValue("page"))
	f, _, err := r.FormFile("image")
	if err != nil {
		fail(http.StatusBadRequest, "No page image came with the request.")
		return
	}
	defer f.Close()

	dir := filepath.Join(h.cfg.DataDir, "thumbs", "books")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	src, err := os.CreateTemp(dir, ".cover-pick-*")
	if err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	srcName := src.Name()
	defer os.Remove(srcName)
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if ct := http.DetectContentType(head); ct != "image/jpeg" && ct != "image/png" && ct != "image/webp" {
		src.Close()
		fail(http.StatusBadRequest, "That isn't an image of a page.")
		return
	}
	_, werr := src.Write(head)
	if werr == nil {
		_, werr = io.Copy(src, f)
	}
	if cerr := src.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}

	// Scaled into a temp beside the cover, then renamed over it, so the grid
	// never serves a half-written file.
	dst := filepath.Join(dir, bookscan.ThumbFileNames(id)[0])
	tmpDst := filepath.Join(dir, fmt.Sprintf(".cover-%d-%s.webp", id, filepath.Base(srcName)))
	defer os.Remove(tmpDst)
	if err := video.PhotoThumb(ctx, srcName, tmpDst, coverMaxDim, 0, false); err != nil {
		if errors.Is(err, video.ErrBusy) {
			fail(http.StatusServiceUnavailable, "Hespera is busy with other images. Try again in a moment.")
			return
		}
		slog.Warn("book cover: scale failed", "book_id", id, "err", err)
		fail(http.StatusBadRequest, "That page couldn't be made into a cover.")
		return
	}
	if err := os.Rename(tmpDst, dst); err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	if _, err := h.db.ExecContext(ctx, "UPDATE books SET thumb_path=?, cover_manual=1 WHERE id=?", dst, id); err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	slog.Info("book cover chosen", "book_id", id, "page", page)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cover": fmt.Sprintf("/art/book/%d", id)})
}
