package web

// Audiobooks → Free audiobooks: LibriVox's public domain recordings, found
// through the Internet Archive's search of LibriVox's own uploads. Add
// downloads a book's m4b part(s) from archive.org, joins them into one file
// with every chapter, the title, the author and the cover written in, and
// scans it into the Audiobooks library. Rules: internal/librivox/CLAUDE.md.
//
// Nothing here contacts archive.org before the user opens the tab.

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
	"strconv"
	"strings"
	"time"

	"hespera/internal/audiobookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
	"hespera/internal/librivox"
	"hespera/internal/pathguard"
	"hespera/internal/video"
)

const (
	// librivoxSearchTimeout bounds the search made while the page renders, and
	// Add's check that the book is LibriVox's.
	librivoxSearchTimeout = 10 * time.Second
	// librivoxAddTimeout bounds one add (download, join, scan), which outlives
	// the request that started it. A book runs to 600 MB.
	librivoxAddTimeout = 2 * time.Hour
)

// librivoxFetcher is the seam between the handlers and archive.org. A Handler
// field so no test makes a live request.
type librivoxFetcher interface {
	Search(ctx context.Context, q, order string, n, page int) ([]librivox.Book, int, error)
	Lookup(ctx context.Context, id string) (librivox.Book, bool, error)
	Files(ctx context.Context, id string) ([]iarchive.File, error)
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

func (h *Handler) librivoxClient() librivoxFetcher {
	if h.librivoxSrc != nil {
		return h.librivoxSrc
	}
	return librivox.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// librivoxCard is one book on the page; Back is the page the Add returns to.
type librivoxCard struct {
	ID, Title, Author, Stats, Cover string
	Language, Length, Year, Back    string
	Downloads                       int64
	InLibrary, Downloading          bool
	AudiobookID                     int64
}

// librivoxCols is LibriVox's list. The order is the archive's search, so it
// covers every match, not just the rows on screen; only the archive's sort
// fields sort. With no ?sort= the list is today's order, most downloaded
// first, and the Downloads heading says so.
var librivoxCols = []listCol{
	{Label: "Title", Key: "title"},
	{Label: "Author", Key: "creator"},
	{Label: "Language"},
	{Label: "Length", Num: true},
	{Label: "Year", Key: "year", Num: true, Desc: true},
	{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
	{},
}

// audiobookFreeOrder is the order a page's own links carry (pager, Add's back):
// sort and dir when the request named a column, nothing for the default.
func audiobookFreeOrder(r *http.Request, fl freeList) url.Values {
	v := url.Values{}
	if s := r.URL.Query().Get("sort"); s != "" && s == fl.Sort {
		dir := "asc"
		if fl.Desc {
			dir = "desc"
		}
		v.Set("sort", s)
		v.Set("dir", dir)
	}
	return v
}

func (h *Handler) audiobooksFree(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/audiobooks/free" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	libs, err := h.librariesOfType(ctx, "audiobooks")
	if err != nil {
		httpError(w, 500, "internal server error", "load audiobooks libraries failed", "handler", "audiobooksFree", "err", err)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	src := freeAudiobookSource(r)
	var fl freeList
	if src == "yale" {
		fl = newFreeList(w, r, yaleAudioCols, "title")
	} else {
		fl = newFreeList(w, r, librivoxCols, "downloads")
	}
	order := audiobookFreeOrder(r, fl)
	back := r.URL.Path
	if src == "yale" {
		order.Set("src", "yale")
	} else if q != "" {
		order.Set("q", q)
	}
	if len(order) > 0 {
		back += "?" + order.Encode()
	}
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Free audiobooks",
		"Q":          q,
		"Error":      r.URL.Query().Get("error"),
		"Back":       back,
		"Src":        src,
		"Sources":    audiobookSourceTabs,
		"FreeList":   fl,
	}
	if len(libs) == 0 {
		data["NeedsSetup"] = true
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "Audiobooks")
		data["MediaRoot"] = h.cfg.MediaRoot
		h.render(w, "audiobooks_free.html", data)
		return
	}
	lib := libs[0]
	data["Library"] = lib
	if src == "yale" {
		// A fixed list: every course, from the binary, with no request.
		cards := h.yaleAudioCards(ctx, lib, back)
		sortYaleAudio(cards, fl.Sort, fl.Desc)
		data["YaleCourses"] = cards
		h.render(w, "audiobooks_free.html", data)
		return
	}
	searching := len([]rune(q)) >= freeMinQuery
	data["Searching"] = searching
	if !searching {
		q = ""
	}
	page := pageParam(r)
	sctx, cancel := context.WithTimeout(ctx, librivoxSearchTimeout)
	books, total, err := h.librivoxClient().Search(sctx, q, iarchive.SortParam(fl.Sort, fl.Desc), listPageSize, page)
	cancel()
	if err != nil {
		slog.Warn("librivox search failed", "err", err)
		data["SearchError"] = "The Internet Archive didn't answer. Try again in a moment."
	}
	back = withPage(back, page)
	data["Cards"] = h.librivoxCards(ctx, lib, books, back)
	pq := audiobookFreeOrder(r, fl)
	pq.Set("q", q)
	data["Pager"] = archivePager(page, total, r.URL.Path, pq)
	data["Back"] = back
	data["ArchiveSearchURL"] = "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`collection:"librivoxaudio"`}}.Encode()
	h.render(w, "audiobooks_free.html", data)
}

func (h *Handler) librivoxCards(ctx context.Context, lib bookLibrary, books []librivox.Book, back string) []librivoxCard {
	out := make([]librivoxCard, 0, len(books))
	for _, b := range books {
		var stats []string
		for _, s := range []string{b.RuntimeText(), b.LanguageName()} {
			if s != "" {
				stats = append(stats, s)
			}
		}
		c := librivoxCard{
			ID: b.ID, Title: b.Title, Author: b.Author, Stats: strings.Join(stats, " · "), Cover: b.Cover(),
			Language: b.LanguageText(), Length: b.RuntimeText(), Year: b.Year, Downloads: b.Downloads, Back: back,
		}
		if dst, err := librivoxDestination(lib, b); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.AudiobookID = h.audiobookIDAt(ctx, lib.ID, dst)
			} else {
				c.Downloading = h.freeAddBusy(dst)
			}
		}
		out = append(out, c)
	}
	return out
}

// librivoxDestination is <library>/LibriVox/<Author> - <Title> [<id>].m4b.
// The identifier keeps two recordings of one book (LibriVox often has
// several) from landing on the same file.
func librivoxDestination(lib bookLibrary, b librivox.Book) (string, error) {
	if !iarchive.ValidID(b.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	name := b.Title
	if b.Author != "" {
		name = b.Author + " - " + b.Title
	}
	dst := filepath.Join(lib.Root, librivox.Folder, gutenberg.SafeName(name, b.ID)+" ["+b.ID+"].m4b")
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// audiobookIDAt is the audiobooks row for a file already in lib, 0 if not
// scanned yet. abs_path is stored symlink-resolved, so the lookup resolves
// too.
func (h *Handler) audiobookIDAt(ctx context.Context, libID int64, path string) int64 {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	var id int64
	_ = h.db.QueryRowContext(ctx, "SELECT id FROM audiobooks WHERE library_id=? AND abs_path=?", libID, resolved).Scan(&id)
	return id
}

// librivoxBack accepts back only when it is the tab's own page.
func librivoxBack(r *http.Request, msg string) string {
	back := r.FormValue("back")
	if (back != "/audiobooks/free" && !strings.HasPrefix(back, "/audiobooks/free?")) || strings.ContainsAny(back, "\\\r\n") {
		back = "/audiobooks/free"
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

// audiobooksFreeSetup creates the Audiobooks library when there is none.
func (h *Handler) audiobooksFreeSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg, err := h.ensureLibrary(r.Context(), "audiobooks", "Audiobooks", r.FormValue("folder"))
	if err != nil {
		httpError(w, 500, "internal server error", "create audiobooks library failed", "handler", "audiobooksFreeSetup", "err", err)
		return
	}
	http.Redirect(w, r, librivoxBack(r, msg), http.StatusSeeOther)
}

func (h *Handler) audiobooksFreeAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addLibrivox(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, librivoxBack(r, res.Message), http.StatusSeeOther)
}

func (h *Handler) addLibrivox(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	libs, err := h.librariesOfType(ctx, "audiobooks")
	if err != nil {
		slog.Error("librivox add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	if len(libs) == 0 {
		return fail(http.StatusConflict, "Set up an Audiobooks library first.")
	}
	lib := libs[0]
	// Only a book the LibriVox search returns is downloaded: the id comes from
	// the browser, and archive.org holds far more than LibriVox's uploads.
	lctx, cancel := context.WithTimeout(ctx, librivoxSearchTimeout)
	b, ok, err := h.librivoxClient().Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("librivox add: lookup failed", "id", id, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, "That isn't a LibriVox recording.")
	}
	dst, err := librivoxDestination(lib, b)
	if err != nil {
		slog.Error("librivox add: destination escaped the library", "id", b.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this book.")
	}
	// The download, join and scan are bound to the server, not the request:
	// leaving the page mustn't throw a half-downloaded book away.
	dctx, cancelAdd := context.WithTimeout(h.bgCtx, librivoxAddTimeout)
	defer cancelAdd()
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimFreeAdd(dst) {
			return fail(http.StatusConflict, "This book is already being added.")
		}
		err := h.downloadLibrivox(dctx, b, dst)
		h.releaseFreeAdd(dst)
		if err != nil {
			slog.Warn("librivox add", "id", b.ID, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this book: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	abID, err := h.scanFreeAudiobook(dctx, lib, dst)
	if err != nil {
		slog.Warn("librivox add: scan failed", "id", b.ID, "err", err)
		return fail(http.StatusInternalServerError, "The book was saved but couldn't be added to the library: "+err.Error())
	}
	slog.Info("librivox add", "id", b.ID, "outcome", state, "library_id", lib.ID, "audiobook_id", abID)
	return addResult{OK: true, State: state, BookID: abID, Href: audiobookHref(abID)}, http.StatusOK
}

// scanFreeAudiobook lists a free audiobook's file in lib and enqueues the
// library scan chain, which makes the cover thumbnail (and reprobes, if this
// scan's probe failed); the new file itself is listed before it returns.
func (h *Handler) scanFreeAudiobook(ctx context.Context, lib bookLibrary, dst string) (int64, error) {
	abID, err := audiobookscan.New(h.cfg, h.db).ScanFile(ctx, lib.ID, dst)
	if err != nil {
		return 0, err
	}
	if _, err := h.EnqueueLibraryScan(ctx, lib.ID, "user"); err != nil {
		slog.Warn("free audiobook add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	return abID, nil
}

func audiobookHref(id int64) string { return "/audiobook/player?file=" + strconv.FormatInt(id, 10) }

// downloadLibrivox downloads b's m4b part(s) and cover and joins them into
// one tagged m4b at dst (joinArchiveBook).
func (h *Handler) downloadLibrivox(ctx context.Context, b librivox.Book, dst string) error {
	src := h.librivoxClient()
	files, err := src.Files(ctx, b.ID)
	if err != nil {
		return err
	}
	parts, err := librivox.Parts(files)
	if err != nil {
		return err
	}
	book := archiveBook{
		ID: b.ID, Parts: parts, Ext: ".m4b", MaxPart: librivox.MaxPartBytes, MaxCover: librivox.MaxCoverBytes,
		Tags: video.BookTags{Title: b.Title, Author: b.Author},
	}
	if name := librivox.CoverFile(files); name != "" {
		book.Cover = iarchive.File{Name: name}
	}
	return h.joinArchiveBook(ctx, src, book, dst, nil)
}

// archiveBook is a book made of an archive item's files: its parts in order
// and an optional cover (Name "" for none), each checked against whatever
// size and SHA-1 it carries, and what to write into the joined file.
type archiveBook struct {
	ID                string
	Parts             []iarchive.File
	Ext               string // a part's extension in the download folder
	MaxPart, MaxCover int64
	Cover             iarchive.File
	Tags              video.BookTags
}

// joinArchiveBook downloads b's parts and cover into a hidden folder beside
// dst, joins them into one tagged m4b, and renames it into place; progress,
// when set, hears how many parts are down after each one. The hidden folder
// — every part with it — is removed whatever happens (the scanner skips dot
// folders, and a crash's leftover is swept by the next add into the same
// folder). Used by LibriVox and Open Yale's audio courses.
func (h *Handler) joinArchiveBook(ctx context.Context, src archiveDownloader, b archiveBook, dst string, progress func(done int)) error {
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

	paths := make([]string, len(b.Parts))
	for i, p := range b.Parts {
		paths[i] = filepath.Join(tmp, fmt.Sprintf("part%02d%s", i+1, b.Ext))
		// Checked against the archive's size and SHA-1, like every other
		// archive.org download: a truncated or altered part is refused here
		// rather than joined into the book.
		if err := downloadChecked(ctx, src, b.ID, p, paths[i], b.MaxPart); err != nil {
			return err
		}
		if progress != nil {
			progress(i + 1)
		}
	}
	tags := b.Tags
	if b.Cover.Name != "" {
		cover := filepath.Join(tmp, "cover.jpg")
		// A book without its cover is still the book: a failed cover only
		// costs the picture.
		if err := downloadChecked(ctx, src, b.ID, b.Cover, cover, b.MaxCover); err != nil || !fileIsJPEG(cover) {
			slog.Warn("free audiobook add: cover skipped", "id", b.ID, "file", b.Cover.Name, "err", err)
		} else {
			tags.Cover = cover
		}
	}
	joined := filepath.Join(tmp, "book.m4b")
	if err := video.JoinAudiobook(ctx, paths, tags, joined); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(joined, dst)
}

// fileIsJPEG checks the JPEG signature.
func fileIsJPEG(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 3)
	if _, err := io.ReadFull(f, magic); err != nil {
		return false
	}
	return bytes.Equal(magic, []byte{0xFF, 0xD8, 0xFF})
}
