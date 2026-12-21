package web

// TV → Free shows: college courses (MIT OpenCourseWare, found through the
// Internet Archive's search of MIT's own uploads, and the fixed lists of
// Open Yale Courses, Harvard CS50 and Stanford Engineering Everywhere) and the
// two sets of single films searched on the archive: the Prelinger Archives'
// public-domain films and the public-domain Soundies. Each lands in the TV
// library as a local show (tvscan.KeepLocal): a course is a show of its
// lectures (handlers_tv_courses.go), and every film joins its set's one show
// ("Prelinger Archives", "Soundies") ordered by year. Rules:
// internal/ocw/CLAUDE.md, internal/opencourses/CLAUDE.md,
// internal/prelinger/CLAUDE.md, internal/soundies/CLAUDE.md.
//
// Nothing here contacts anyone before the user opens the tab, and the fixed
// lists' pages contact no one at all.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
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

	"hespera/internal/iarchive"
	"hespera/internal/ocw"
	"hespera/internal/opencourses"
	"hespera/internal/pathguard"
	"hespera/internal/prelinger"
	"hespera/internal/soundies"
	"hespera/internal/tvscan"
)

const (
	// freeShowsSearchTimeout bounds the search made while a page renders, and
	// an add's check that the item is one of the source's own.
	freeShowsSearchTimeout = 10 * time.Second
	// courseAddTimeout bounds one course add, which runs in the background.
	// A typical course is 35 lectures and 3.8 GB (about five minutes at the
	// 12.7 MB/s measured from archive.org); the largest measured is 11 GB.
	courseAddTimeout = 12 * time.Hour
	// filmAddTimeout bounds one film add (60–120 MB).
	filmAddTimeout = 30 * time.Minute
)

// ocwFetcher and prelingerFetcher are the seams between the handlers and
// archive.org. Handler fields, so no test makes a live request. A film set's
// fetcher is a prelingerFetcher whatever the set: soundies.Film is
// prelinger.Film.
type ocwFetcher interface {
	Search(ctx context.Context, q, sort string, n, page int) ([]ocw.Course, int, error)
	Lookup(ctx context.Context, id string) (ocw.Course, bool, error)
	Files(ctx context.Context, id string) ([]iarchive.File, error)
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

type prelingerFetcher interface {
	Search(ctx context.Context, q, sort string, n, page int) ([]prelinger.Film, int, error)
	Lookup(ctx context.Context, id string) (prelinger.Film, bool, error)
	Files(ctx context.Context, id string) ([]iarchive.File, error)
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

func (h *Handler) ocwClient() ocwFetcher {
	if h.ocwSrc != nil {
		return h.ocwSrc
	}
	return ocw.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

func (h *Handler) prelingerClient() prelingerFetcher {
	if h.prelingerSrc != nil {
		return h.prelingerSrc
	}
	return prelinger.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

func (h *Handler) soundiesClient() prelingerFetcher {
	if h.soundiesSrc != nil {
		return h.soundiesSrc
	}
	return soundies.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// filmSet is one source of single films that each join one local show:
// Prelinger's, and the Soundies. Its key is the ?src= value and the Open
// Media collection both.
type filmSet struct {
	Key string
	// Heading is the list's title; NotOne the refusal of an item outside the
	// set's filter.
	Heading, NotOne string
	fetch           prelingerFetcher
	pick            func(id string, files []iarchive.File) (iarchive.File, error)
	// ShowName is the show every film joins; CoverID the archive item whose
	// picture is its poster.
	ShowName, CoverID string
	MaxBytes          int64
	// archiveAnd narrows "More on the Internet Archive" to a collection;
	// without one, the set's whole filter joins the query.
	archiveAnd, filter string
}

// ArchiveSearchURL is the archive's own search for q within the set.
func (s filmSet) ArchiveSearchURL(q string) string {
	v := url.Values{"query": {q}, "and[]": {s.archiveAnd}}
	if s.archiveAnd == "" {
		v = url.Values{"query": {strings.TrimSpace(q + " " + s.filter)}}
	}
	return "https://" + iarchive.Host + "/search?" + v.Encode()
}

// filmSetFor is the film set src names, ok=false for a course source.
func (h *Handler) filmSetFor(src string) (filmSet, bool) {
	switch src {
	case "prelinger":
		return filmSet{
			Key: "prelinger", Heading: "Prelinger Archives",
			NotOne:   "That isn't one of the Prelinger Archives' public-domain films.",
			fetch:    h.prelingerClient(),
			pick:     prelinger.PickFile,
			ShowName: prelinger.ShowName, CoverID: prelinger.CollectionID,
			MaxBytes: prelinger.MaxFilmBytes, archiveAnd: `collection:"prelinger"`,
		}, true
	case "soundies":
		return filmSet{
			Key: "soundies", Heading: "Soundies",
			NotOne:   "That isn't one of the public-domain Soundies.",
			fetch:    h.soundiesClient(),
			pick:     func(_ string, files []iarchive.File) (iarchive.File, error) { return soundies.PickFile(files) },
			ShowName: soundies.ShowName, CoverID: soundies.CoverID,
			MaxBytes: soundies.MaxFilmBytes, filter: soundies.Filter,
		}, true
	}
	return filmSet{}, false
}

// courseAdd is one course add's progress.
type courseAdd struct {
	Running             bool
	Done, Total, Failed int
	Err                 string
}

func (h *Handler) courseState(id string) courseAdd {
	h.courseMu.Lock()
	defer h.courseMu.Unlock()
	if a := h.courseAdds[id]; a != nil {
		return *a
	}
	return courseAdd{}
}

func (h *Handler) setCourseState(id string, update func(*courseAdd)) {
	h.courseMu.Lock()
	defer h.courseMu.Unlock()
	if h.courseAdds == nil {
		h.courseAdds = map[string]*courseAdd{}
	}
	a := h.courseAdds[id]
	if a == nil {
		a = &courseAdd{}
		h.courseAdds[id] = a
	}
	update(a)
}

// courseCard, catalogCard and filmCard are one result on the page.
type courseCard struct {
	ocw.Course
	Href              string
	InLibrary, Adding bool
}

type catalogCard struct {
	opencourses.Course
	Href              string
	InLibrary, Adding bool
}

// courseSourceTab is one entry in the College courses source row.
type courseSourceTab struct{ Key, Name string }

// courseSourceTabs is the row: MIT first, then the fixed lists.
func courseSourceTabs() []courseSourceTab {
	out := []courseSourceTab{{"ocw", "MIT OpenCourseWare"}}
	for _, s := range opencourses.Sources {
		out = append(out, courseSourceTab{s.Key, s.Name})
	}
	return out
}

type filmCard struct {
	prelinger.Film
	// Src is the film set, which the Add posts back.
	Src                    string
	InLibrary, Downloading bool
	FileID                 int64
	// Back is the page an Add returns to without JavaScript.
	Back string
}

// DownloadsText is the course's or film's download count for the list, ""
// when the archive gave none.
func (c courseCard) DownloadsText() string { return freeShowCount(c.Downloads) }
func (f filmCard) DownloadsText() string   { return freeShowCount(f.Downloads) }

// freeShowCount is n with its thousands separated by commas, "" for 0.
func freeShowCount(n int64) string {
	if n <= 0 {
		return ""
	}
	d := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range d {
		if i > 0 && (len(d)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// The list view's columns (free_list.go). The archive's searches keep their
// own order, most watched first, until a heading is picked; the archive then
// sorts the whole result, not one page of it. A fixed list sorts by title.
var (
	ocwCols = []listCol{
		{Label: "Course", Key: "title"},
		{Label: "Year", Key: "year", Num: true, Desc: true},
		{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
		{},
	}
	prelingerCols = []listCol{
		{Label: "Title", Key: "title"},
		{Label: "Year", Key: "year", Num: true, Desc: true},
		{Label: "Length", Num: true},
		{Label: "Downloads", Key: "downloads", Num: true, Desc: true},
		{},
	}
	catalogCourseCols = []listCol{
		{Label: "Course", Key: "title"},
		{Label: "Lecturer", Key: "lecturer"},
		{Label: "Lectures", Key: "lectures", Num: true, Desc: true},
		{Label: "Size", Key: "size", Num: true, Desc: true},
		{},
	}
)

func sortCatalogCards(cards []catalogCard, key string, desc bool) {
	slices.SortStableFunc(cards, func(a, b catalogCard) int {
		switch key {
		case "title":
			return cmpText(a.Title, b.Title, desc)
		case "lecturer":
			return cmpText(a.Lecturer, b.Lecturer, desc)
		case "lectures":
			return cmpNum(len(a.Lectures), len(b.Lectures), desc)
		case "size":
			return cmpNum(a.Size(), b.Size(), desc)
		}
		return 0
	})
}

// freeShowsSource reads ?src=: a film set (Prelinger, Soundies), or one of
// the course sources (MIT OpenCourseWare when it names none).
func freeShowsSource(r *http.Request) string {
	switch src := r.FormValue("src"); src {
	case "prelinger", "soundies":
		return src
	}
	return courseSource(r)
}

func (h *Handler) tvFree(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/tv/free" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	src := freeShowsSource(r)
	key := tvFreeCollection(src)
	lib, hasLib, err := h.findOpenLibrary(ctx, key, "tv")
	if err != nil {
		httpError(w, 500, "internal server error", "load free shows library failed", "handler", "tvFree", "err", err)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, bcFree},
		"Title":      "Free shows",
		"Src":        src,
		"Q":          q,
		"Error":      r.URL.Query().Get("error"),
		// The Free Resources tab: every course source is College courses.
		"FreeTab": key,
		"SaveTo":  openSaveTo(key, "tv"),
	}
	set, isFilm := h.filmSetFor(src)
	if !isFilm {
		data["CourseSources"] = courseSourceTabs()
	}
	if !hasLib {
		data["NeedsSetup"] = true
		h.render(w, "tv_free.html", data)
		return
	}
	if s, ok := opencourses.SourceByKey(src); ok {
		// A fixed list: every course, from the binary.
		fl := newFreeList(w, r, catalogCourseCols, "title")
		cards := h.catalogCards(lib, s)
		sortCatalogCards(cards, fl.Sort, fl.Desc)
		data["FreeList"] = fl
		data["Catalog"] = s
		data["CatalogCourses"] = cards
		data["Back"] = "/tv/free?src=" + src
		h.render(w, "tv_free.html", data)
		return
	}
	searching := len([]rune(q)) >= freeMinQuery
	data["Searching"] = searching
	if !searching {
		q = ""
	}
	cols := ocwCols
	if isFilm {
		cols = prelingerCols
	}
	fl := newFreeList(w, r, cols, "")
	data["FreeList"] = fl
	order := iarchive.SortParam(fl.Sort, fl.Desc)
	page := pageParam(r)
	query := fl.carry(r, url.Values{"src": {src}, "q": {q}})
	back := withPage("/tv/free?"+encodeNonEmpty(query), page)
	data["Back"] = back
	sctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	defer cancel()
	var total int
	if src == "ocw" {
		var courses []ocw.Course
		courses, total, err = h.ocwClient().Search(sctx, q, order, listPageSize, page)
		data["Courses"] = h.courseCards(lib, courses)
		data["ArchiveSearchURL"] = "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`uploader:"ocw-prod@mit.edu"`}}.Encode()
	} else {
		var films []prelinger.Film
		films, total, err = set.fetch.Search(sctx, q, order, listPageSize, page)
		cards := h.filmCards(ctx, lib, films)
		for i := range cards {
			cards[i].Back, cards[i].Src = back, src
		}
		data["Films"] = cards
		data["FilmHeading"] = set.Heading
		data["ArchiveSearchURL"] = set.ArchiveSearchURL(q)
	}
	if err != nil {
		slog.Warn("free shows search failed", "src", src, "err", err)
		data["SearchError"] = "The Internet Archive didn't answer. Try again in a moment."
	}
	data["Pager"] = archivePager(page, total, "/tv/free", query)
	h.render(w, "tv_free.html", data)
}

// encodeNonEmpty encodes v without its empty values.
func encodeNonEmpty(v url.Values) string {
	out := url.Values{}
	for k, vals := range v {
		if len(vals) > 0 && vals[0] != "" {
			out[k] = vals
		}
	}
	return out.Encode()
}

func (h *Handler) courseCards(lib bookLibrary, courses []ocw.Course) []courseCard {
	out := make([]courseCard, 0, len(courses))
	for _, c := range courses {
		card := courseCard{Course: c, Href: courseHref("ocw", c.ID), Adding: h.courseState(courseStateKey("ocw", c.ID)).Running}
		if dir, err := courseDir(lib, c); err == nil {
			if _, err := os.Stat(dir); err == nil {
				card.InLibrary = true
			}
		}
		out = append(out, card)
	}
	return out
}

func (h *Handler) catalogCards(lib bookLibrary, s opencourses.Source) []catalogCard {
	out := make([]catalogCard, 0, len(s.Courses))
	for _, c := range s.Courses {
		card := catalogCard{Course: c, Href: courseHref(s.Key, c.Key), Adding: h.courseState(courseStateKey(s.Key, c.Key)).Running}
		if dir, err := catalogCourseDir(lib, s, c); err == nil {
			if _, err := os.Stat(dir); err == nil {
				card.InLibrary = true
			}
		}
		out = append(out, card)
	}
	return out
}

func (h *Handler) filmCards(ctx context.Context, lib bookLibrary, films []prelinger.Film) []filmCard {
	out := make([]filmCard, 0, len(films))
	for _, f := range films {
		card := filmCard{Film: f}
		if dst, err := filmDestination(lib, f); err == nil {
			if _, err := os.Stat(dst); err == nil {
				card.InLibrary = true
				card.FileID = h.tvFileIDAt(ctx, lib.ID, dst)
			} else {
				card.Downloading = h.freeAddBusy(dst)
			}
		}
		out = append(out, card)
	}
	return out
}

// courseDir is <College courses library>/MIT OpenCourseWare/<Title> [<id>].
func courseDir(lib bookLibrary, c ocw.Course) (string, error) {
	if !iarchive.ValidID(c.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dir := filepath.Join(lib.Root, ocw.Folder, c.FolderName())
	if !pathguard.WithinRoot(dir, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dir, nil
}

// filmDestination is <film set's library>/<Year> - <Title> [<id>].mp4.
func filmDestination(lib bookLibrary, f prelinger.Film) (string, error) {
	if !iarchive.ValidID(f.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dst := filepath.Join(lib.Root, f.FileName())
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

// tvFileIDAt is the tv_series_files row for a file already in lib, 0 if not
// scanned yet. abs_path is stored symlink-resolved, so the lookup resolves too.
func (h *Handler) tvFileIDAt(ctx context.Context, libID int64, path string) int64 {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0
	}
	var id int64
	_ = h.db.QueryRowContext(ctx, "SELECT id FROM tv_series_files WHERE library_id=? AND abs_path=?", libID, resolved).Scan(&id)
	return id
}

// localShowNamed is the local show a free add keeps its files under, "" when
// there is none yet.
func (h *Handler) localShowNamed(ctx context.Context, name string) string {
	var id string
	_ = h.db.QueryRowContext(ctx, `SELECT series_id FROM tv_series_identities
WHERE provider=? AND status='matched' AND lower(guessed_title)=lower(?) LIMIT 1`, tvscan.LocalProvider, name).Scan(&id)
	return id
}

// tvFreeBack is the tab's page (or a course's), with msg as its error line.
// back is accepted only when it is the tab's own page.
func tvFreeBack(back, msg string) string {
	if (back != "/tv/free" && !strings.HasPrefix(back, "/tv/free?") && !strings.HasPrefix(back, "/tv/free/course?")) || strings.ContainsAny(back, "\\\r\n") {
		back = "/tv/free"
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

// tvFreeCollection is the Free Resources collection a Free shows source adds to:
// a film set's own, or College courses for every course source.
func tvFreeCollection(src string) string {
	switch src {
	case "prelinger", "soundies":
		return src
	}
	return "ocw"
}

// tvFreeSetup makes the source's Free Resources library: the press that lets the
// tab reach archive.org.
func (h *Handler) tvFreeSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg := ""
	if _, err := h.ensureOpenLibrary(r.Context(), tvFreeCollection(r.FormValue("src")), "tv"); err != nil {
		slog.Warn("free shows setup", "err", err)
		msg = "Couldn't make the library: " + err.Error()
	}
	http.Redirect(w, r, tvFreeBack(r.FormValue("back"), msg), http.StatusSeeOther)
}

// downloadChecked writes one of item id's files to path and refuses it
// unless its length and SHA-1 are the archive's (each checked when the file
// list gives it; a video pick always has both).
func downloadChecked(ctx context.Context, src archiveDownloader, id string, f iarchive.File, path string, max int64) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	sum := sha1.New()
	cw := &countingWriter{w: io.MultiWriter(out, sum)}
	err = src.Download(ctx, id, f.Name, cw, max)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, iarchive.ErrTooLarge) {
		return fmt.Errorf("%s is larger than %d MB", f.Name, max>>20)
	}
	if err != nil {
		return err
	}
	if (f.Size > 0 && cw.n != f.Size) || (f.SHA1 != "" && hex.EncodeToString(sum.Sum(nil)) != f.SHA1) {
		return fmt.Errorf("%s doesn't match the Internet Archive's copy", f.Name)
	}
	return nil
}

func (h *Handler) tvFreeFilmAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// No src is Prelinger's: the form had none before Soundies.
	src := r.FormValue("src")
	if src == "" {
		src = "prelinger"
	}
	res, code := addResult{Message: "That isn't one of the film collections."}, http.StatusNotFound
	if set, ok := h.filmSetFor(src); ok {
		res, code = h.addFilm(r.Context(), set, strings.TrimSpace(r.FormValue("id")))
	}
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, tvFreeBack(r.FormValue("back"), res.Message), http.StatusSeeOther)
}

// addFilm downloads one of a film set's films, scans it and keeps it in the
// set's show. A film is small enough for the request to wait.
func (h *Handler) addFilm(ctx context.Context, set filmSet, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	f, ok, err := set.fetch.Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("film add: lookup failed", "id", id, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, set.NotOne)
	}
	lib, err := h.ensureOpenLibrary(ctx, set.Key, "tv")
	if err != nil {
		slog.Error("film add: library", "set", set.Key, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't make the library: "+err.Error())
	}
	dst, err := filmDestination(lib, f)
	if err != nil {
		slog.Error("film add: destination escaped the library", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this film.")
	}
	// Bound to the server, not the request: leaving the page mustn't throw a
	// half-downloaded film away.
	dctx, cancelAdd := context.WithTimeout(h.bgCtx, filmAddTimeout)
	defer cancelAdd()
	state := "present"
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if !h.claimFreeAdd(dst) {
			return fail(http.StatusConflict, "This film is already being added.")
		}
		err := h.downloadFilm(dctx, set, f, dst)
		h.releaseFreeAdd(dst)
		if err != nil {
			slog.Warn("film add", "id", f.ID, "outcome", "failed", "err", err)
			return fail(http.StatusBadGateway, "Couldn't add this film: "+err.Error())
		}
		state = "added"
	} else if err != nil {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	fileID, err := tvscan.New(h.cfg, h.db).ScanFile(dctx, lib.ID, dst)
	if err != nil {
		slog.Warn("film add: scan failed", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "The film was saved but couldn't be added to the library: "+err.Error())
	}
	if _, err := tvscan.KeepLocal(dctx, h.db, set.ShowName, []int64{fileID}); err != nil && !errors.Is(err, tvscan.ErrNothingToKeep) {
		slog.Warn("film add: keep failed", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "The film was saved but couldn't be added to the show: "+err.Error())
	}
	// Every film joins one show, so its poster is the set's picture.
	h.saveLocalPoster(dctx, h.localShowNamed(dctx, set.ShowName), set.CoverID)
	if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
		slog.Warn("film add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	slog.Info("film add", "set", set.Key, "id", f.ID, "outcome", state, "library_id", lib.ID, "tv_file_id", fileID)
	return addResult{OK: true, State: state, BookID: fileID, Href: "/tv/player?file=" + strconv.FormatInt(fileID, 10)}, http.StatusOK
}

// downloadFilm downloads f's playable copy into a hidden folder beside dst,
// checks it against the archive's checksum, and renames it into place.
func (h *Handler) downloadFilm(ctx context.Context, set filmSet, f prelinger.Film, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	src := set.fetch
	files, err := src.Files(ctx, f.ID)
	if err != nil {
		return err
	}
	file, err := set.pick(f.ID, files)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "film.mp4")
	if err := downloadChecked(ctx, src, f.ID, file, part, set.MaxBytes); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}
