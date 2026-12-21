package web

// Free Resources → Museum art: public-domain works from the Art Institute of
// Chicago and The Metropolitan Museum of Art (internal/museums), searched on
// the museums' own APIs. Add downloads one screen-sized picture of the work
// into the Museum art library — a Home Media library under Free Resources, so it
// is listed on /free/art and never among the household's photos — and keeps
// the credit line the museum asks for (art_works), which the photo viewer
// shows. Rules: internal/museums/CLAUDE.md.
//
// Nothing reaches either museum before Set up.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hespera/internal/museums"
	"hespera/internal/pathguard"
	"hespera/internal/photoscan"
)

const (
	// artAddTimeout bounds one add: the pictures measured 0.07–3.6 MB.
	artAddTimeout = 10 * time.Minute
	// metSearchTimeout bounds a page of The Met: one search, then one request
	// per work, which took a median 3.8–5.1 s each (2026-12-09).
	metSearchTimeout = 60 * time.Second
	// artPreviewTimeout bounds one card picture fetched for the page.
	artPreviewTimeout = 20 * time.Second
)

// artFetcher is the seam between the handlers and the museums: a Handler
// field, so no test makes a live request.
type artFetcher interface {
	Search(ctx context.Context, source string, q museums.Query, page int) ([]museums.Work, int, error)
	Lookup(ctx context.Context, source, id string) (museums.Work, bool, error)
	Image(ctx context.Context, w museums.Work, out io.Writer, max int64) error
	Preview(ctx context.Context, imageID string, width int, out io.Writer, max int64) error
}

func (h *Handler) artClient() artFetcher {
	if h.artSrc != nil {
		return h.artSrc
	}
	h.artOnce.Do(func() {
		h.artDefault = museums.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
	})
	return h.artDefault
}

// artSourceTab is one entry in Museum art's source row.
type artSourceTab struct{ Key, Name string }

var artSourceTabs = []artSourceTab{{museums.AIC, "Art Institute of Chicago"}, {museums.Met, "The Met"}}

// artSource reads ?src=: The Met, or the Art Institute of Chicago.
func artSource(r *http.Request) string {
	if r.FormValue("src") == museums.Met {
		return museums.Met
	}
	return museums.AIC
}

// artCard is one work on the page.
type artCard struct {
	museums.Work
	// Picture is the card's image: AIC's through Hespera (the browser can't
	// load it), the Met's own web-large copy.
	Picture   string
	Hotlinked bool
	InLibrary bool
	PhotoID   int64
	Busy      bool
	Back      string
}

var artCols = []listCol{{Label: "Title"}, {Label: "Artist"}, {Label: "Date"}, {}}

func (h *Handler) photosArt(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/photos/art" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	src := artSource(r)
	lib, hasLib, err := h.findOpenLibrary(ctx, "art", "home_media")
	if err != nil {
		httpError(w, 500, "internal server error", "load museum art library failed", "handler", "photosArt", "err", err)
		return
	}
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Museum art",
		"Error":      r.URL.Query().Get("error"),
		"Src":        src,
		"ArtSources": artSourceTabs,
		"FreeTab":    "art",
		"SaveTo":     openSaveTo("art", "home_media"),
	}
	if !hasLib {
		data["NeedsSetup"] = true
		h.render(w, "photos_art.html", data)
		return
	}
	aq := artQuery(r)
	if src == museums.Met {
		aq.Order = "" // The Met's search has no order
	}
	searching := !aq.Browsing()
	data["Q"], data["Searching"], data["Query"] = aq.Text, searching, aq
	data["ArtTypes"], data["MinYear"], data["MaxYear"] = museums.Types, museums.MinYear, museums.MaxYear
	// The panel is open whenever one of its choices is in use.
	data["MoreOpen"] = aq.Filtered()
	data["QueryLabel"] = artQueryLabel(aq)
	fl := newFreeList(w, r, artCols, "")
	data["FreeList"] = fl
	page := pageParam(r)
	query := artQueryValues(aq)
	if src == museums.Met {
		query.Set("src", src)
	}
	back := withPage("/photos/art?"+encodeNonEmpty(query), page)
	timeout, size := freeShowsSearchTimeout, museums.AICPageSize
	if src == museums.Met {
		timeout, size = metSearchTimeout, museums.MetPageSize
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	works, total, err := h.artClient().Search(sctx, src, aq, page)
	if err != nil {
		slog.Warn("museum art search failed", "source", src, "err", err)
		data["SearchError"] = "The museum didn't answer. Try again in a moment."
	}
	cards := make([]artCard, 0, len(works))
	for _, wk := range works {
		c := artCard{Work: wk, Back: back}
		if src == museums.AIC {
			c.Picture = "/photos/art/preview/" + wk.ImageID
			if museums.AICWidth(museums.AICPreviewWidth, wk.Width) < museums.AICPreviewWidth {
				// Narrower than a preview: the museum sends only its own width.
				c.Picture += "?w=" + strconv.Itoa(wk.Width)
			}
		} else {
			c.Picture, c.Hotlinked = wk.PreviewURL, true
		}
		if dst, err := artDestination(lib, wk); err == nil {
			if _, err := os.Stat(dst); err == nil {
				c.InLibrary = true
				c.PhotoID = h.photoIDAt(ctx, lib.ID, dst)
			} else {
				c.Busy = h.freeAddBusy(dst)
			}
		}
		cards = append(cards, c)
	}
	data["Works"] = cards
	// Add all: every work on this page not yet added, posted one at a time by
	// book_catalog.js's [data-free-add-all] (the Free books button).
	addable := 0
	for _, c := range cards {
		if !c.InLibrary && !c.Busy {
			addable++
		}
	}
	if addable >= 2 {
		data["AddAll"] = addable
	}
	for k, v := range query {
		if len(v) == 0 || v[0] == "" {
			delete(query, k)
		}
	}
	nav, _ := paginateBy(page, total, size, "/photos/art")
	nav.Query = template.URL(query.Encode())
	data["Pager"] = nav
	h.render(w, "photos_art.html", data)
}

// artDestination is <Museum art library>/<museum>/<Artist - Title (Date)> [<key>].jpg.
func artDestination(lib bookLibrary, wk museums.Work) (string, error) {
	if _, _, ok := museums.ParseKey(wk.Key()); !ok {
		return "", errors.New("not a museum work")
	}
	dst := filepath.Join(lib.Root, wk.Folder(), wk.FileName())
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// photoIDAt is the photos row for a file already in lib, 0 if not scanned yet.
func (h *Handler) photoIDAt(ctx context.Context, libID int64, path string) int64 {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	var id int64
	_ = h.db.QueryRowContext(ctx, "SELECT id FROM photos WHERE library_id=? AND abs_path=?", libID, resolved).Scan(&id)
	return id
}

// photosArtBack is the page an Add or Set up returns to: back when it is the
// Museum art page, with msg as its error line.
func photosArtBack(back, msg string) string {
	if back != "/photos/art" && !strings.HasPrefix(back, "/photos/art?") || strings.ContainsAny(back, "\\\r\n") {
		back = "/photos/art"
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

// photosArtSetup makes the Museum art library: the press that lets the page
// reach the museums.
func (h *Handler) photosArtSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg := ""
	if _, err := h.ensureOpenLibrary(r.Context(), "art", "home_media"); err != nil {
		slog.Warn("museum art setup", "err", err)
		msg = "Couldn't make the library: " + err.Error()
	}
	back := "/photos/art"
	if artSource(r) == museums.Met {
		back += "?src=met"
	}
	http.Redirect(w, r, photosArtBack(back, msg), http.StatusSeeOther)
}

func (h *Handler) photosArtAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.addArt(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, photosArtBack(r.FormValue("back"), res.Message), http.StatusSeeOther)
}

// addArt downloads one work's picture into the Museum art library, records
// its credit line and scans it.
func (h *Handler) addArt(ctx context.Context, key string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	source, id, ok := museums.ParseKey(key)
	if !ok {
		return fail(http.StatusNotFound, "That isn't a museum work.")
	}
	// Only a public-domain work with a picture is ever downloaded, as the
	// museum itself answers it: the id comes from the browser.
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout*3)
	wk, ok, err := h.artClient().Lookup(lctx, source, id)
	cancel()
	if err != nil {
		slog.Warn("museum art add: lookup failed", "key", key, "err", err)
		return fail(http.StatusBadGateway, "The museum didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, "That isn't a public-domain work with a picture.")
	}
	lib, err := h.ensureOpenLibrary(ctx, "art", "home_media")
	if err != nil {
		slog.Error("museum art add: museum art library", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't make the Museum art library: "+err.Error())
	}
	dst, err := artDestination(lib, wk)
	if err != nil {
		slog.Error("museum art add: destination escaped the library", "key", key, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this picture.")
	}
	// Bound to the server, not the request: leaving the page mustn't throw a
	// half-downloaded picture away.
	dctx, cancelAdd := context.WithTimeout(h.bgCtx, artAddTimeout)
	defer cancelAdd()
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimFreeAdd(dst) {
			return fail(http.StatusConflict, "This picture is already being added.")
		}
		err := h.downloadArt(dctx, wk, dst)
		h.releaseFreeAdd(dst)
		if err != nil {
			slog.Warn("museum art add", "key", key, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this picture: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	if _, err := h.db.ExecContext(dctx, `
INSERT INTO art_works (source, source_id, title, artist, date) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(source, source_id) DO UPDATE SET title=excluded.title, artist=excluded.artist, date=excluded.date`,
		wk.Source, wk.ID, wk.Title, wk.Artist, wk.Date); err != nil {
		slog.Warn("museum art add: credit line", "key", key, "err", err)
	}
	photoID, err := photoscan.New(h.cfg, h.db).ScanFile(dctx, lib.ID, dst)
	if err != nil {
		slog.Warn("museum art add: scan failed", "key", key, "err", err)
		return fail(http.StatusInternalServerError, "The picture was saved but couldn't be added to the library: "+err.Error())
	}
	// The library scan finds the row already current and chains the
	// thumbnail job, which makes the card picture. One already waiting will
	// see this picture too, so Add all queues one scan, not one per work.
	if !h.photoScanQueued(dctx, lib.ID) {
		if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
			slog.Warn("museum art add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
		}
	}
	slog.Info("museum art add", "key", key, "outcome", state, "library_id", lib.ID, "photo_id", photoID)
	return addResult{OK: true, State: state, Href: "/photos/view?id=" + strconv.FormatInt(photoID, 10)}, http.StatusOK
}

// downloadArt downloads the work's picture into a hidden folder beside dst,
// checks it is a JPEG and renames it into place.
func (h *Handler) downloadArt(ctx context.Context, wk museums.Work, dst string) error {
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
	part := filepath.Join(tmp, "picture.jpg")
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	err = h.artClient().Image(ctx, wk, f, museums.MaxImageBytes)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if !isJPEGFile(part) {
		return errors.New("the museum sent something that isn't a JPEG picture")
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}

// isJPEGFile reports whether the file at path starts as a JPEG does. Both
// museums serve JPEG: AIC's IIIF default.jpg and the Met's CRDImages.
func isJPEGFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return http.DetectContentType(head[:n]) == "image/jpeg"
}

// photosArtPreview serves an AIC work's card picture, fetched from AIC's
// image server with the header it asks for. Only an AIC IIIF id (a UUID) is
// taken, and only once Museum art is set up, so nothing reaches the museum
// before the press.
func (h *Handler) photosArtPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	imageID := strings.TrimPrefix(r.URL.Path, "/photos/art/preview/")
	if !museums.ValidImageID(imageID) {
		http.NotFound(w, r)
		return
	}
	if _, ok, err := h.findOpenLibrary(r.Context(), "art", "home_media"); err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), artPreviewTimeout)
	defer cancel()
	var buf bytes.Buffer
	// ?w= is the picture's own width when it is narrower than a preview;
	// Preview never asks for more than AICPreviewWidth whatever it says.
	width, _ := strconv.Atoi(r.URL.Query().Get("w"))
	if err := h.artClient().Preview(ctx, imageID, width, &buf, museums.MaxPreviewBytes); err != nil {
		slog.Debug("museum art preview failed", "image_id", imageID, "err", err)
		http.Error(w, "the museum didn't send the picture", http.StatusBadGateway)
		return
	}
	if http.DetectContentType(buf.Bytes()) != "image/jpeg" {
		http.Error(w, "the museum didn't send a picture", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=604800")
	_, _ = w.Write(buf.Bytes())
}

// artCaption is the credit line art_works holds for a downloaded work's key
// ("aic-28560"), "" when there is none.
func (h *Handler) artCaption(ctx context.Context, key string) string {
	source, id, ok := museums.ParseKey(key)
	if !ok {
		return ""
	}
	var title, artist, date string
	err := h.db.QueryRowContext(ctx, "SELECT title, artist, date FROM art_works WHERE source=? AND source_id=?", source, id).Scan(&title, &artist, &date)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return ""
	}
	return museums.Caption(title, artist, date, museums.Work{Source: source}.Museum())
}

// photoScanQueued says whether a photo scan of the library is waiting to run
// (not one already running: it may have walked past the new file).
func (h *Handler) photoScanQueued(ctx context.Context, libID int64) bool {
	var n int
	err := h.db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE job_type='photo_scan' AND library_id=? AND status='queued' AND cancel_requested=0)",
		libID).Scan(&n)
	return err == nil && n == 1
}

// artQuery reads a Museum art search from the URL: q (the words, used from
// freeMinQuery characters), in, type, from, to, order — each kept only when it
// is one of the choices (museums.Query.Clean).
func artQuery(r *http.Request) museums.Query {
	v := r.URL.Query()
	year := func(k string) int {
		n, err := strconv.Atoi(strings.TrimSpace(v.Get(k)))
		if err != nil {
			return 0
		}
		return n
	}
	q := museums.Query{
		Text: strings.TrimSpace(v.Get("q")), In: v.Get("in"), Type: v.Get("type"),
		From: year("from"), To: year("to"), Order: v.Get("order"),
	}
	if len([]rune(q.Text)) < freeMinQuery {
		q.Text = ""
	}
	return q.Clean()
}

// artQueryValues is a search back as URL parameters, for the pager and each
// Add's way back; empty ones are left out.
func artQueryValues(q museums.Query) url.Values {
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	year := func(y int) string {
		if y == 0 {
			return ""
		}
		return strconv.Itoa(y)
	}
	set("q", q.Text)
	set("in", q.In)
	set("type", q.Type)
	set("from", year(q.From))
	set("to", year(q.To))
	set("order", q.Order)
	return v
}

// artQueryLabel says what a search asked for: the words, then each choice
// ("“monet” · artist · Paintings · 1880 to 1900 · oldest first").
func artQueryLabel(q museums.Query) string {
	var parts []string
	if q.Text != "" {
		parts = append(parts, "“"+q.Text+"”")
	}
	switch q.In {
	case "artist":
		parts = append(parts, "in the artist")
	case "title":
		parts = append(parts, "in the title")
	}
	if t, ok := museums.TypeByKey(q.Type); ok {
		parts = append(parts, t.Label)
	}
	year := func(y int) string {
		if y < 0 {
			return strconv.Itoa(-y) + " BCE"
		}
		return strconv.Itoa(y)
	}
	switch {
	case q.From != 0 && q.To != 0:
		parts = append(parts, "made "+year(q.From)+" to "+year(q.To))
	case q.From != 0:
		parts = append(parts, "made "+year(q.From)+" or later")
	case q.To != 0:
		parts = append(parts, "made by "+year(q.To))
	}
	switch q.Order {
	case "oldest":
		parts = append(parts, "oldest first")
	case "newest":
		parts = append(parts, "newest first")
	}
	return strings.Join(parts, " · ")
}
