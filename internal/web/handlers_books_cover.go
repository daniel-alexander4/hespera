package web

// Changing a book's cover: from its own pages or pictures, or an image the
// user uploads.
//
// Nothing on the server can draw a PDF page (no rasterizer without a heavy
// dependency — bookscan marks a PDF's cover unavailable), but the browser
// already has pdf.js for the reader. So /books/cover shows each PDF's first
// pages, drawn by book_cover.js, and the one the user picks comes back as an
// image. A comic's first pages and an EPUB's pictures are files inside the
// book, so the page shows them from /book/asset/ and a pick names the entry;
// the server reads it from the book itself. Every book also takes an uploaded
// picture. The server checks it has an image, scales it to the cover size
// the cover job uses, and keeps it as the book's cover (cover_manual=1, which
// a rescan and the cover job leave alone). Reset hands the cover back to the
// cover job.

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

	"hespera/internal/bookscan"
	"hespera/internal/video"
)

const (
	// coverPages is how many of a PDF's or a comic's first pages are offered
	// as its cover.
	coverPages = 5
	// coverImages is how many of an EPUB's pictures are offered.
	coverImages = 12
	// maxCoverIDs bounds one cover page (an upload's zip adds at most
	// maxZipParts books).
	maxCoverIDs = maxZipParts
	// maxCoverBytes bounds an image sent up: a drawn PDF page or a picture
	// the user uploads (album art's 15 MiB).
	maxCoverBytes = 15 << 20
	// maxCoverEntryBytes bounds a page or picture read out of a book: a
	// comic's scanned page can be large.
	maxCoverEntryBytes = 64 << 20
	// coverMaxDim matches the cover job's thumbnails.
	coverMaxDim = 480
)

// coverChoice is one page or picture inside a book that can be its cover.
type coverChoice struct {
	Entry string // the name inside the book
	URL   string // where the page shows it
	Label string
}

// coverBook is one book on the cover page. Kind is "pdf" (pages drawn by the
// browser), "inside" (Choices are pages or pictures in the book) or "upload"
// (an uploaded picture is the only way to change it).
type coverBook struct {
	ID       int64
	Title    string
	Author   string
	Kind     string
	Choices  []coverChoice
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

// bookAssetURL is the /book/asset URL of an entry inside book id, each path
// segment escaped (bookAsset reads the decoded path back).
func bookAssetURL(id int64, entry string) string {
	segs := strings.Split(entry, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("/book/asset/%d/%s", id, strings.Join(segs, "/"))
}

// coverEntries is every page or picture inside the book that may be its
// cover, in order: a comic's pages, an EPUB's pictures with its declared
// cover first. Nil for any other format. The page offers the first few; a
// save accepts any of them.
func coverEntries(format, path string) []string {
	switch {
	case isComic(format):
		pages, _ := bookscan.ComicPages(path)
		return pages
	case format == "epub":
		m, err := bookscan.ParseEPUB(path)
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(m.Images))
		if m.CoverEntry != "" {
			out = append(out, m.CoverEntry)
		}
		for _, e := range m.Images {
			if e != m.CoverEntry {
				out = append(out, e)
			}
		}
		return out
	}
	return nil
}

// bookCover is GET: the page of each book's possible covers; and POST: keep
// one as the cover, or reset it.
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
		var format, thumb, absPath string
		var manual int
		err = h.db.QueryRowContext(ctx,
			"SELECT id, title, author, format, thumb_path, cover_manual, abs_path FROM books WHERE id=?", id,
		).Scan(&b.ID, &b.Title, &b.Author, &format, &thumb, &manual, &absPath)
		if err != nil {
			continue
		}
		b.HasThumb = thumb != "" && thumb != "unavailable"
		b.Manual = manual == 1
		switch {
		case format == "pdf":
			b.Kind = "pdf"
		case format == "epub" || isComic(format):
			b.Kind = "upload"
			clean, err := h.resolveMediaPath(absPath)
			if err != nil {
				break
			}
			entries := coverEntries(format, clean)
			limit, label := coverImages, "Picture %d"
			if isComic(format) {
				limit, label = coverPages, "Page %d"
			}
			for i, e := range entries {
				if i == limit {
					break
				}
				c := coverChoice{Entry: e, URL: bookAssetURL(b.ID, e), Label: fmt.Sprintf(label, i+1)}
				if format == "epub" && i == 0 && strings.Contains(strings.ToLower(e), "cover") {
					c.Label = "Its cover"
				}
				b.Choices = append(b.Choices, c)
			}
			if len(b.Choices) > 0 {
				b.Kind = "inside"
			}
		default:
			b.Kind = "upload"
		}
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
		"Breadcrumb": coverCrumbs(h.collectionOf(ctx, bookCollectionQuery, books[0].ID), books, back),
		"Title":      title,
		"Books":      books,
		"Back":       back,
		"Pages":      coverPages,
		"Added":      max(added, 0),
		"Error":      outcome.Get("error"),
	})
}

// bookCoverSave keeps a cover for one book: an image sent up (a drawn PDF
// page or an uploaded picture, field "image"), a page or picture inside the
// book (field "entry"), or, with reset=1, hands the cover back to the cover
// job. JSON in reply, for book_cover.js.
func (h *Handler) bookCoverSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code int, msg string) {
		writeJSON(w, code, map[string]any{"ok": false, "error": msg})
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCoverBytes+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(http.StatusBadRequest, "The picture didn't arrive whole. A picture can be up to 15 MB.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	id, err := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(http.StatusNotFound, "No such book.")
		return
	}
	var format, absPath string
	var libID int64
	if err := h.db.QueryRowContext(ctx, "SELECT format, abs_path, library_id FROM books WHERE id=?", id).Scan(&format, &absPath, &libID); err != nil {
		fail(http.StatusNotFound, "No such book.")
		return
	}
	dir := filepath.Join(h.cfg.DataDir, "thumbs", "books")
	dst := filepath.Join(dir, bookscan.ThumbFileNames(id)[0])

	if r.FormValue("reset") == "1" {
		h.bookCoverReset(ctx, w, id, libID, dst)
		return
	}

	var src io.Reader
	var limit int64 = maxCoverBytes
	how := "upload"
	if entry := r.FormValue("entry"); entry != "" {
		clean, err := h.resolveMediaPath(absPath)
		if err != nil {
			fail(http.StatusNotFound, "The book's file isn't where it was.")
			return
		}
		found := false
		for _, e := range coverEntries(format, clean) {
			if e == entry {
				found = true
				break
			}
		}
		if !found {
			fail(http.StatusBadRequest, "That page isn't in this book.")
			return
		}
		open := bookscan.ZipEntry
		if isComic(format) {
			open = bookscan.ComicEntry
		}
		rc, err := open(clean, entry)
		if err != nil {
			fail(http.StatusNotFound, "That page couldn't be read from the book.")
			return
		}
		defer rc.Close()
		src, limit, how = rc, maxCoverEntryBytes, "entry"
	} else {
		f, _, err := r.FormFile("image")
		if err != nil {
			fail(http.StatusBadRequest, "No picture came with the request.")
			return
		}
		defer f.Close()
		src = f
		if r.FormValue("page") != "" {
			how = "page " + r.FormValue("page")
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	tmp, err := os.CreateTemp(dir, ".cover-pick-*")
	if err != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	switch http.DetectContentType(head) {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	default:
		tmp.Close()
		fail(http.StatusBadRequest, "That isn't a picture Hespera can use. Use a JPEG, PNG, WebP or GIF.")
		return
	}
	_, werr := tmp.Write(head)
	if werr == nil {
		var copied int64
		copied, werr = io.Copy(tmp, io.LimitReader(src, limit-int64(n)+1))
		if werr == nil && int64(n)+copied > limit {
			werr = errUploadTooBig
		}
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if errors.Is(werr, errUploadTooBig) {
		fail(http.StatusRequestEntityTooLarge, "That picture is too big to use as a cover.")
		return
	}
	if werr != nil {
		fail(http.StatusInternalServerError, "Couldn't save the cover.")
		return
	}

	// Scaled into a temp beside the cover, then renamed over it, so the grid
	// never serves a half-written file.
	tmpDst := filepath.Join(dir, fmt.Sprintf(".cover-%d-%s.webp", id, filepath.Base(tmpName)))
	defer os.Remove(tmpDst)
	if err := video.PhotoThumb(ctx, tmpName, tmpDst, coverMaxDim, 0, false); err != nil {
		if errors.Is(err, video.ErrBusy) {
			fail(http.StatusServiceUnavailable, "Hespera is busy with other images. Try again in a moment.")
			return
		}
		slog.Warn("book cover: scale failed", "book_id", id, "err", err)
		fail(http.StatusBadRequest, "That picture couldn't be made into a cover.")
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
	slog.Info("book cover chosen", "book_id", id, "from", how)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cover": fmt.Sprintf("/art/book/%d", id)})
}

// bookCoverReset drops a chosen cover: the file goes, the row is handed back
// to the cover job (thumb_path empty, cover_manual 0), and the job is queued, so
// an EPUB or comic gets its own cover back and a PDF its plain one.
func (h *Handler) bookCoverReset(ctx context.Context, w http.ResponseWriter, id, libID int64, dst string) {
	if _, err := h.db.ExecContext(ctx, "UPDATE books SET thumb_path='', cover_manual=0 WHERE id=?", id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Couldn't reset the cover."})
		return
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("book cover: remove failed", "book_id", id, "err", err)
	}
	h.enqueueBookThumbs(libID, bookscan.New(h.cfg, h.db))
	slog.Info("book cover reset", "book_id", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cover": ""})
}

// coverCrumbs climbs from the cover page to where Done goes: the shelf the
// books are listed on, then — when Done returns to one book's reader or page —
// that book.
func coverCrumbs(coll string, books []coverBook, back string) []crumb {
	trail := shelfCrumbs(coll, bcBooks)
	if len(books) == 1 && (strings.HasPrefix(back, "/book/reader") || strings.HasPrefix(back, "/books/view")) {
		trail = append(trail, crumb{Label: books[0].Title, Href: back})
	}
	return trail
}
