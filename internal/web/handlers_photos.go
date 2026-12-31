package web

import (
	"context"
	"fmt"
	"html/template"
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

// Photos browse + viewer. Unlike the other verticals there is no matching —
// every scanned file shows. The page is server-tabbed (?tab=all|date|folders|
// videos): each tab is one paginated grid over the same photos query with a
// different shape, so the subtab bar is plain links (remote-friendly: Enter
// navigates) rather than the client-side panel toggles the media homes use.
// Filters (year, folder, order) ride the query string through the tabs, the
// grid-pager fragments, and into the viewer's prev/next context.

type photoCard struct {
	ID       int64
	Kind     string // photo | video
	Name     string // filename, tooltip/caption use
	TakenAt  string
	HasThumb bool
	Header   string // month label, set on group transitions (By Date tab)
}

type photoFolder struct {
	Dir     string
	Count   int
	CoverID int64 // a representative photo id for the folder card art
}

// photoFilters is the query-string state shared by every photos surface.
type photoFilters struct {
	Tab   string // all | date | folders | videos
	Year  string // "" = all years, else "2019"
	Dir   string // "" = everywhere, else a dir_rel exactly
	Order string // desc (newest first, default) | asc
	// Coll is the Free Resources collection the photos are read from: "" = the
	// user's own libraries (every Photos page), "art" = Museum art. Never
	// from the query string: the viewer takes it from the photo's own
	// library, so prev/next never cross from one into the other.
	Coll string
	// Lib is one library inside Coll (a Home Media library tab), 0 = all of
	// them. Read from ?library=; where keeps the collection condition, so an
	// id outside Coll lists nothing.
	Lib int64
}

func parsePhotoFilters(r *http.Request) photoFilters {
	q := r.URL.Query()
	f := photoFilters{
		Tab:   q.Get("tab"),
		Year:  strings.TrimSpace(q.Get("year")),
		Dir:   strings.TrimSpace(q.Get("dir")),
		Order: q.Get("order"),
	}
	if n, err := strconv.ParseInt(q.Get("library"), 10, 64); err == nil && n > 0 {
		f.Lib = n
	}
	switch f.Tab {
	case "date", "folders", "videos":
	default:
		f.Tab = "all"
	}
	if _, err := strconv.Atoi(f.Year); err != nil {
		f.Year = ""
	}
	if f.Order != "asc" {
		f.Order = "desc"
	}
	return f
}

// where builds the SQL predicate + args for the filter state. kindOnly narrows
// to one kind ("" = both).
func (f photoFilters) where(kindOnly string) (string, []any) {
	// Free Resources's rule: a collection's photos are listed on its own page
	// only, and the user's own never on it (internal/web/CLAUDE.md).
	conds := []string{"library_id IN (SELECT id FROM libraries WHERE collection = ?)"}
	args := []any{f.Coll}
	if f.Lib != 0 {
		conds = append(conds, "library_id=?")
		args = append(args, f.Lib)
	}
	if kindOnly != "" {
		conds = append(conds, "kind=?")
		args = append(args, kindOnly)
	}
	if f.Year != "" {
		conds = append(conds, "substr(taken_at,1,4)=?")
		args = append(args, f.Year)
	}
	if f.Dir != "" {
		conds = append(conds, "dir_rel=?")
		args = append(args, f.Dir)
	}
	return strings.Join(conds, " AND "), args
}

func (f photoFilters) orderClause() string {
	if f.Order == "asc" {
		return "ORDER BY taken_at ASC, id ASC"
	}
	return "ORDER BY taken_at DESC, id DESC"
}

// query renders the filter state back to a query string (no page), used by the
// pager links, the tab links, and the viewer context.
func (f photoFilters) query(tab string) string {
	v := url.Values{}
	if tab == "" {
		tab = f.Tab
	}
	if tab != "all" {
		v.Set("tab", tab)
	}
	if f.Year != "" {
		v.Set("year", f.Year)
	}
	if f.Dir != "" {
		v.Set("dir", f.Dir)
	}
	if f.Order != "desc" {
		v.Set("order", f.Order)
	}
	if f.Lib != 0 {
		v.Set("library", strconv.FormatInt(f.Lib, 10))
	}
	return v.Encode()
}

// CtxQuery is the template-facing render of the current filter state — the
// viewer-context params a grid card appends to its /photos/view href. Typed
// template.URL: it is server-built from url.Values (safe by construction), and
// the plain-string form gets percent-escaped as ONE query value by the
// contextual autoescaper, mangling the params.
func (f photoFilters) CtxQuery() template.URL { return template.URL(f.query("")) }

func (h *Handler) photosHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/photos" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	f := parsePhotoFilters(r)
	ctx := r.Context()
	// A library tab keeps the page's tab and order; its year and folder
	// belong to the library being left.
	libs := h.ownLibrariesOf(ctx, "home_media")
	f.Lib = chosenLibrary(r, libs)
	libTabs := libraryTabs(libs, f.Lib, true, func(id int64) string {
		t := photoFilters{Tab: f.Tab, Order: f.Order, Lib: id}
		if q := t.query(""); q != "" {
			return "/photos?" + q
		}
		return "/photos"
	})

	data := map[string]any{
		"Breadcrumb":  []crumb{bcHome},
		"Title":       "Home Media",
		"LibraryTabs": libTabs,
		"Filters":     f,
		// template.URL for the same reason as CtxQuery — see there.
		"TabQ": map[string]template.URL{
			"all": template.URL(f.query("all")), "date": template.URL(f.query("date")),
			"folders": template.URL(f.query("folders")), "videos": template.URL(f.query("videos")),
		},
	}

	switch f.Tab {
	case "folders":
		folders, nav, err := h.loadPhotoFolders(ctx, f, pageParam(r))
		if err != nil {
			httpError(w, 500, "internal server error", "load photo folders failed", "handler", "photosHome", "err", err)
			return
		}
		data["Folders"] = folders
		data["Page"] = nav
	default:
		kindOnly := ""
		if f.Tab == "videos" {
			kindOnly = "video"
		}
		cards, nav, err := h.loadPhotoCards(ctx, f, kindOnly, pageParam(r))
		if err != nil {
			httpError(w, 500, "internal server error", "load photos failed", "handler", "photosHome", "err", err)
			return
		}
		if r.URL.Query().Get("grid") == "1" {
			h.renderFragment(w, "photos_home.html", "photo-cards", map[string]any{"Cards": cards, "Filters": f})
			return
		}
		data["Cards"] = cards
		data["Page"] = nav
	}

	var total int
	_ = h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM photos WHERE library_id IN (SELECT id FROM libraries WHERE collection = '')").Scan(&total)
	data["LibraryEmpty"] = total == 0

	if f.Tab != "videos" {
		data["Blocked"] = h.blockedHEIC(ctx, f)
	}
	years, err := h.loadPhotoYears(ctx, f.Lib)
	if err == nil {
		data["Years"] = years
	}
	data["Deleted"] = r.URL.Query().Get("deleted")
	h.render(w, "photos_home.html", data)
}

// heicBlock is why HEIC pictures can't be shown: the installed ffmpeg is too
// old for them, or there is none (FFmpeg "").
type heicBlock struct {
	Count  int
	FFmpeg string
}

// blockedHEIC counts the filter's libraries' HEIC pictures that failed under
// an ffmpeg that can't open HEIC; nil when there are none. The version is the
// one the thumbnail job recorded, so a page view runs no ffmpeg.
func (h *Handler) blockedHEIC(ctx context.Context, f photoFilters) *heicBlock {
	cond, args := photoFilters{Coll: f.Coll, Lib: f.Lib}.where("photo")
	rows, err := h.db.QueryContext(ctx, `SELECT library_id, COUNT(*) FROM photos
WHERE container IN ('heic','heif') AND thumb_path='unavailable' AND `+cond+` GROUP BY library_id`, args...)
	if err != nil {
		slog.Warn("count unavailable heic", "err", err)
		return nil
	}
	failed := map[int64]int{}
	for rows.Next() {
		var lib int64
		var n int
		if rows.Scan(&lib, &n) == nil {
			failed[lib] = n
		}
	}
	rows.Close()
	var out *heicBlock
	for lib, n := range failed {
		if v, blocked := photoscan.HEICBlockedBy(ctx, h.db, lib); blocked {
			if out == nil {
				out = &heicBlock{}
			}
			out.Count += n
			out.FFmpeg = v
		}
	}
	return out
}

// loadPhotoCards returns one page of photo cards under the filters. On the By
// Date tab each month transition gets a header label the grid renders as a
// full-width divider.
func (h *Handler) loadPhotoCards(ctx context.Context, f photoFilters, kindOnly string, page int) ([]photoCard, pageNav, error) {
	return h.loadPhotoCardsAt(ctx, f, kindOnly, page, listPageSize, "/photos")
}

// loadPhotoCardsAt is loadPhotoCards paged at size under base (an Free Resources
// collection's own page, /free/<key>).
func (h *Handler) loadPhotoCardsAt(ctx context.Context, f photoFilters, kindOnly string, page, size int, base string) ([]photoCard, pageNav, error) {
	cond, args := f.where(kindOnly)
	var total int
	if err := h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM photos WHERE "+cond, args...).Scan(&total); err != nil {
		return nil, pageNav{}, err
	}
	nav, offset := paginateBy(page, total, size, base)
	nav.Query = template.URL(f.query(""))

	rows, err := h.db.QueryContext(ctx,
		"SELECT id, kind, abs_path, taken_at, thumb_path FROM photos WHERE "+cond+" "+f.orderClause()+" LIMIT ? OFFSET ?",
		append(args, size, offset)...)
	if err != nil {
		return nil, pageNav{}, err
	}
	defer rows.Close()

	withHeaders := f.Tab == "date"
	lastHeader := ""
	out := make([]photoCard, 0, size)
	for rows.Next() {
		var c photoCard
		var absPath, thumb string
		if err := rows.Scan(&c.ID, &c.Kind, &absPath, &c.TakenAt, &thumb); err != nil {
			return nil, pageNav{}, err
		}
		_, c.Name = museums.KeyInName(strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath)))
		c.HasThumb = thumb != "" && thumb != "unavailable"
		if withHeaders {
			if hdr := monthLabel(c.TakenAt); hdr != lastHeader {
				c.Header = hdr
				lastHeader = hdr
			}
		}
		out = append(out, c)
	}
	return out, nav, rows.Err()
}

// monthLabel renders "July 2019" from a stored taken_at, or "Undated".
func monthLabel(takenAt string) string {
	t, err := time.Parse("2006-01-02 15:04:05", takenAt)
	if err != nil {
		return "Undated"
	}
	return t.Format("January 2006")
}

func (h *Handler) loadPhotoFolders(ctx context.Context, f photoFilters, page int) ([]photoFolder, pageNav, error) {
	cond, args := f.where("")
	var total int
	if err := h.db.QueryRowContext(ctx,
		"SELECT COUNT(DISTINCT dir_rel) FROM photos WHERE "+cond, args...).Scan(&total); err != nil {
		return nil, pageNav{}, err
	}
	nav, offset := paginate(page, total, "/photos")
	nav.Query = template.URL(f.query(""))
	rows, err := h.db.QueryContext(ctx, `
SELECT dir_rel, COUNT(*), MIN(id) FROM photos WHERE `+cond+`
GROUP BY dir_rel ORDER BY dir_rel LIMIT ? OFFSET ?`, append(args, listPageSize, offset)...)
	if err != nil {
		return nil, pageNav{}, err
	}
	defer rows.Close()
	var out []photoFolder
	for rows.Next() {
		var pf photoFolder
		if err := rows.Scan(&pf.Dir, &pf.Count, &pf.CoverID); err != nil {
			return nil, pageNav{}, err
		}
		out = append(out, pf)
	}
	return out, nav, rows.Err()
}

func (h *Handler) loadPhotoYears(ctx context.Context, lib int64) ([]string, error) {
	cond, args := photoFilters{Lib: lib}.where("")
	rows, err := h.db.QueryContext(ctx,
		"SELECT DISTINCT substr(taken_at,1,4) FROM photos WHERE taken_at<>'' AND "+cond+" ORDER BY 1 DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var y string
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}

// photoView renders the full-screen viewer for one photo (or a clip's play
// card), with prev/next resolved server-side under the SAME filter + order
// context the grid used — the viewer is stateless; ←/→ are plain navigations.
func (h *Handler) photoView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	f := parsePhotoFilters(r)

	var kind, absPath, takenAt, container, dirRel, coll, thumb string
	var libID int64
	err = h.db.QueryRowContext(r.Context(), `
SELECT p.kind, p.abs_path, p.taken_at, p.container, p.dir_rel, l.collection, p.thumb_path, p.library_id
FROM photos p JOIN libraries l ON l.id = p.library_id WHERE p.id=?`, id,
	).Scan(&kind, &absPath, &takenAt, &container, &dirRel, &coll, &thumb, &libID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f.Coll = coll

	prevID, nextID := h.photoNeighbors(r.Context(), f, id, takenAt)
	ctxQ := f.query("")
	viewHref := func(pid int64) string {
		if pid == 0 {
			return ""
		}
		u := "/photos/view?id=" + strconv.FormatInt(pid, 10)
		if ctxQ != "" {
			u += "&" + ctxQ
		}
		return u
	}
	backQ := ctxQ
	if backQ != "" {
		backQ = "?" + backQ
	}

	when := ""
	if t, terr := time.Parse("2006-01-02 15:04:05", takenAt); terr == nil {
		when = t.Format("Monday, January 2, 2006 · 3:04 PM")
	}
	name := filepath.Base(absPath)
	// The breadcrumb and the Back button both go to the list the photo is in.
	up := photoShelf(coll, f)
	crumbs := photoCrumbs(coll, f)
	backHref, backLabel := up.Href, "Back to "+up.Label
	caption := ""
	if _, ok := freeCollectionByKey(coll); ok {
		// A museum's work shows the credit line the museum asks for.
		key, rest := museums.KeyInName(strings.TrimSuffix(name, filepath.Ext(name)))
		name, caption = rest, h.artCaption(r.Context(), key)
		when = ""
	}
	var blocked *heicBlock
	if thumb == "unavailable" && (container == "heic" || container == "heif") {
		if v, ok := photoscan.HEICBlockedBy(r.Context(), h.db, libID); ok {
			blocked = &heicBlock{Count: 1, FFmpeg: v}
		}
	}
	h.render(w, "photo_view.html", map[string]any{
		"Blocked":     blocked,
		"Breadcrumb":  crumbs,
		"Title":       name,
		"ID":          id,
		"IsVideo":     kind == "video",
		"Displayable": browserDisplayable(container),
		// The clip Play link carries the filter context into the player so
		// |< / >| step within the list the user was browsing (template.URL —
		// same autoescaper reason as CtxQuery).
		"Ctx":       template.URL(ctxQ),
		"Name":      name,
		"Caption":   caption,
		"When":      when,
		"Dir":       dirRel,
		"PrevHref":  viewHref(prevID),
		"NextHref":  viewHref(nextID),
		"BackHref":  backHref,
		"BackLabel": backLabel,
		"Deleted":   r.URL.Query().Get("deleted"),
		"Error":     r.URL.Query().Get("error"),
	})
}

// photoNeighbors resolves the previous/next photo ids around (takenAt, id)
// under the filter context's kind/year/dir and order. Tuple comparison keeps
// ties on taken_at stable.
func (h *Handler) photoNeighbors(ctx context.Context, f photoFilters, id int64, takenAt string) (prevID, nextID int64) {
	kindOnly := ""
	if f.Tab == "videos" {
		kindOnly = "video"
	}
	cond, args := f.where(kindOnly)
	// "next" = the row after in display order; "prev" = before. Display order
	// is desc by default, so next = smaller (taken_at, id) tuple.
	after, before := "<", ">"
	afterOrd, beforeOrd := "DESC", "ASC"
	if f.Order == "asc" {
		after, before = ">", "<"
		afterOrd, beforeOrd = "ASC", "DESC"
	}
	q := func(cmp, ord string) int64 {
		var out int64
		_ = h.db.QueryRowContext(ctx,
			fmt.Sprintf("SELECT id FROM photos WHERE %s AND (taken_at, id) %s (?, ?) ORDER BY taken_at %s, id %s LIMIT 1",
				cond, cmp, ord, ord),
			append(append([]any{}, args...), takenAt, id)...).Scan(&out)
		return out
	}
	return q(before, beforeOrd), q(after, afterOrd)
}

// browserDisplayable — photoscan.BrowserDisplayable owns the format set (the
// thumb job's eager rendition pass keys off the same list; photoMIMEs below
// must cover exactly these).
func browserDisplayable(container string) bool { return photoscan.BrowserDisplayable(container) }

var photoMIMEs = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png",
	"gif": "image/gif", "webp": "image/webp", "avif": "image/avif",
	"bmp": "image/bmp",
}

// photoArt serves a photo's generated grid thumbnail. 404 when none exists
// (pending or unavailable) — the template renders its own placeholder card.
func (h *Handler) photoArt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id, err := pathID(r, "/art/photo/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var thumb string
	if err := h.db.QueryRowContext(r.Context(), "SELECT thumb_path FROM photos WHERE id=?", id).Scan(&thumb); err != nil {
		http.NotFound(w, r)
		return
	}
	h.serveGeneratedThumb(w, r, thumb)
}

// serveGeneratedThumb serves a DB-stored generated-thumbnail path (photo grid
// thumbs, TV episode thumbs). 404 for the pending ”/'unavailable' states —
// the templates render their own placeholder. Containment before serving the
// stored path: the same defense-in-depth guard tvArt/personArt apply (a
// corrupted row must not read outside the data dir).
func (h *Handler) serveGeneratedThumb(w http.ResponseWriter, r *http.Request, thumb string) {
	h.serveGeneratedThumbCC(w, r, thumb, "private, max-age=86400")
}

// serveGeneratedThumbCC is serveGeneratedThumb with its Cache-Control.
func (h *Handler) serveGeneratedThumbCC(w http.ResponseWriter, r *http.Request, thumb, cacheControl string) {
	if thumb == "" || thumb == "unavailable" {
		http.NotFound(w, r)
		return
	}
	clean, err := pathguard.ResolveExistingUnderRoot(h.cfg.DataDir, thumb)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", cacheControl)
	http.ServeFile(w, r, clean)
}

// photoFull serves the viewer's full-size image: the original file for
// browser-displayable formats, else a cached 2048px webp rendition generated
// on first view (gated ffmpeg). Videos never hit this (they play).
func (h *Handler) photoFull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id, err := pathID(r, "/photos/full/")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var absPath, container string
	var orientation int
	if err := h.db.QueryRowContext(r.Context(),
		"SELECT abs_path, container, orientation FROM photos WHERE id=? AND kind='photo'", id,
	).Scan(&absPath, &container, &orientation); err != nil {
		http.NotFound(w, r)
		return
	}
	clean, err := h.resolveMediaPath(absPath)
	if err != nil {
		http.Error(w, "file path is outside media root", 500)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if browserDisplayable(container) {
		f, err := os.Open(clean)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			httpError(w, 500, "internal server error", "stat photo failed", "handler", "photoFull", "err", err)
			return
		}
		if mt, ok := photoMIMEs[container]; ok {
			w.Header().Set("Content-Type", mt)
		}
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, filepath.Base(clean), st.ModTime(), f)
		return
	}
	rendition, err := photoscan.EnsureRendition(r.Context(), h.cfg.DataDir, id, clean, orientation)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "rendition failed", "photo rendition", "handler", "photoFull", "id", id, "err", err)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, rendition)
}

// photoShelf is the list a photo or clip is opened from, the page its
// breadcrumb, Back button and the remote's Back all go to: Home Media with
// the grid's own tab and filters, or an Free Resources collection's Added tab.
func photoShelf(coll string, f photoFilters) crumb {
	if col, ok := freeCollectionByKey(coll); ok {
		return crumb{Label: col.Name, Href: col.Home() + "?tab=added"}
	}
	c := bcPhotos
	if q := f.query(""); q != "" {
		c.Href += "?" + q
	}
	return c
}

// photoCrumbs is the whole trail up to photoShelf.
func photoCrumbs(coll string, f photoFilters) []crumb {
	trail := shelfCrumbs(coll, bcPhotos)
	trail[len(trail)-1] = photoShelf(coll, f)
	return itemTrail(trail)
}
