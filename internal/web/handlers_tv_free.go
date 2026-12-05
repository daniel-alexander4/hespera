package web

// TV → Free shows: MIT OpenCourseWare's course videos and the Prelinger
// Archives' public-domain films, both found through the Internet Archive's
// search of their own uploads. Each lands in the TV library as a local show
// (tvscan.KeepLocal): a course is a show of its lectures, and every
// Prelinger film joins one "Prelinger Archives" show ordered by year. Rules:
// internal/ocw/CLAUDE.md, internal/prelinger/CLAUDE.md.
//
// Nothing here contacts archive.org before the user opens the tab.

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
	"strconv"
	"strings"
	"time"

	"hespera/internal/iarchive"
	"hespera/internal/ocw"
	"hespera/internal/pathguard"
	"hespera/internal/prelinger"
	"hespera/internal/tvscan"
	"hespera/internal/video"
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
// archive.org. Handler fields, so no test makes a live request.
type ocwFetcher interface {
	Search(ctx context.Context, q string, n, page int) ([]ocw.Course, int, error)
	Lookup(ctx context.Context, id string) (ocw.Course, bool, error)
	Files(ctx context.Context, id string) ([]iarchive.File, error)
	Download(ctx context.Context, id, name string, w io.Writer, max int64) error
}

type prelingerFetcher interface {
	Search(ctx context.Context, q string, n, page int) ([]prelinger.Film, int, error)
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

// courseCard and filmCard are one result on the page.
type courseCard struct {
	ocw.Course
	InLibrary, Adding bool
}

type filmCard struct {
	prelinger.Film
	InLibrary, Downloading bool
	FileID                 int64
}

// freeShowsSource reads ?src=, MIT OpenCourseWare unless it names Prelinger.
func freeShowsSource(r *http.Request) string {
	if r.FormValue("src") == "prelinger" {
		return "prelinger"
	}
	return "ocw"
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
	libs, err := h.librariesOfType(ctx, "tv")
	if err != nil {
		httpError(w, 500, "internal server error", "load tv libraries failed", "handler", "tvFree", "err", err)
		return
	}
	src := freeShowsSource(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, {Label: "TV", Href: "/tv"}},
		"Title":      "Free shows",
		"Src":        src,
		"Q":          q,
		"Error":      r.URL.Query().Get("error"),
	}
	if len(libs) == 0 {
		data["NeedsSetup"] = true
		data["DefaultFolder"] = filepath.Join(h.cfg.MediaRoot, "TV")
		data["MediaRoot"] = h.cfg.MediaRoot
		h.render(w, "tv_free.html", data)
		return
	}
	lib := libs[0]
	data["Library"] = lib
	searching := len([]rune(q)) >= freeMinQuery
	data["Searching"] = searching
	if !searching {
		q = ""
	}
	page := pageParam(r)
	query := url.Values{"src": {src}, "q": {q}}
	data["Back"] = withPage("/tv/free?"+encodeNonEmpty(query), page)
	sctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	defer cancel()
	var total int
	if src == "ocw" {
		var courses []ocw.Course
		courses, total, err = h.ocwClient().Search(sctx, q, listPageSize, page)
		data["Courses"] = h.courseCards(lib, courses)
		data["ArchiveSearchURL"] = "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`uploader:"ocw-prod@mit.edu"`}}.Encode()
	} else {
		var films []prelinger.Film
		films, total, err = h.prelingerClient().Search(sctx, q, listPageSize, page)
		data["Films"] = h.filmCards(ctx, lib, films)
		data["ArchiveSearchURL"] = "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`collection:"prelinger"`}}.Encode()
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
		card := courseCard{Course: c, Adding: h.courseState(c.ID).Running}
		if dir, err := courseDir(lib, c); err == nil {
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

// courseDir is <library>/MIT OpenCourseWare/<Title> [<id>].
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

// filmDestination is <library>/Prelinger Archives/<Year> - <Title> [<id>].mp4.
func filmDestination(lib bookLibrary, f prelinger.Film) (string, error) {
	if !iarchive.ValidID(f.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dst := filepath.Join(lib.Root, prelinger.Folder, f.FileName())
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

// tvFreeSetup creates the TV library when there is none.
func (h *Handler) tvFreeSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	msg, err := h.ensureLibrary(r.Context(), "tv", "TV", r.FormValue("folder"))
	if err != nil {
		httpError(w, 500, "internal server error", "create tv library failed", "handler", "tvFreeSetup", "err", err)
		return
	}
	http.Redirect(w, r, tvFreeBack(r.FormValue("back"), msg), http.StatusSeeOther)
}

// lectureRow is one lecture on a course's page.
type lectureRow struct {
	N           int
	Title, Size string
	Captions    bool
	Present     bool
}

// tvFreeCourse is a course's page: its lectures, what they add up to, and
// the button that adds them.
func (h *Handler) tvFreeCourse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	libs, err := h.librariesOfType(ctx, "tv")
	if err != nil {
		httpError(w, 500, "internal server error", "load tv libraries failed", "handler", "tvFreeCourse", "err", err)
		return
	}
	if len(libs) == 0 {
		http.Redirect(w, r, "/tv/free", http.StatusSeeOther)
		return
	}
	lib := libs[0]
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	data := map[string]any{
		"Breadcrumb": []crumb{bcHome, {Label: "TV", Href: "/tv"}, {Label: "Free shows", Href: "/tv/free"}},
		"Title":      "Course",
		"Error":      r.URL.Query().Get("error"),
		"Library":    lib,
		"Back":       "/tv/free/course?id=" + url.QueryEscape(id),
	}
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	c, ok, err := h.ocwClient().Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("free shows: course lookup failed", "id", id, "err", err)
		data["LoadError"] = "The Internet Archive didn't answer. Try again in a moment."
		h.render(w, "tv_free_course.html", data)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	data["Course"] = c
	data["Title"] = c.Title
	dir, err := courseDir(lib, c)
	if err != nil {
		httpError(w, 500, "internal server error", "course folder escaped the library", "handler", "tvFreeCourse", "id", id, "err", err)
		return
	}
	state := h.courseState(c.ID)
	data["State"] = state
	if state.Running {
		data["Progress"] = courseProgressText(state)
	}
	if sid := h.localShowNamed(ctx, c.Title); sid != "" {
		data["SeriesHref"] = "/tv/series/" + url.PathEscape(sid)
	}
	files, err := h.ocwClient().Files(ctx, c.ID)
	if err != nil {
		slog.Warn("free shows: course files failed", "id", id, "err", err)
		data["LoadError"] = "The Internet Archive didn't answer. Try again in a moment."
		h.render(w, "tv_free_course.html", data)
		return
	}
	lectures, err := ocw.Lectures(files)
	if err != nil {
		data["LoadError"] = "This course can't be added: " + err.Error() + "."
		h.render(w, "tv_free_course.html", data)
		return
	}
	rows := make([]lectureRow, len(lectures))
	var total int64
	present, captioned := 0, 0
	for i, l := range lectures {
		rows[i] = lectureRow{N: i + 1, Title: l.Title, Size: humanBytes(l.File.Size), Captions: l.Captions.Name != ""}
		if _, err := os.Stat(filepath.Join(dir, l.FileName(i, len(lectures)))); err == nil {
			rows[i].Present = true
			present++
		}
		if rows[i].Captions {
			captioned++
		}
		total += l.File.Size
	}
	data["Lectures"] = rows
	data["TotalSize"] = humanBytes(total)
	data["Present"] = present
	data["Captioned"] = captioned
	data["Complete"] = present == len(lectures)
	h.render(w, "tv_free_course.html", data)
}

func courseProgressText(a courseAdd) string {
	return fmt.Sprintf("Adding lecture %d of %d…", min(a.Done+1, a.Total), a.Total)
}

// tvFreeCourseStatus answers the course page's poll while an add runs.
func (h *Handler) tvFreeCourseStatus(w http.ResponseWriter, r *http.Request) {
	a := h.courseState(r.URL.Query().Get("id"))
	res := map[string]any{"pending": a.Running}
	if a.Running {
		res["progress"] = courseProgressText(a)
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) tvFreeCourseAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.FormValue("id"))
	res, code := h.startCourseAdd(r.Context(), id)
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, tvFreeBack("/tv/free/course?id="+url.QueryEscape(id), res.Message), http.StatusSeeOther)
}

// startCourseAdd checks the course and starts adding its lectures in the
// background: a course is gigabytes, so the request answers at once and the
// course page shows the add's progress.
func (h *Handler) startCourseAdd(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	// Only a course MIT uploaded is downloaded: the id comes from the browser.
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	c, ok, err := h.ocwClient().Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("course add: lookup failed", "id", id, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, "That isn't an MIT OpenCourseWare course.")
	}
	libs, err := h.librariesOfType(ctx, "tv")
	if err != nil {
		slog.Error("course add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	if len(libs) == 0 {
		return fail(http.StatusConflict, "Set up a TV library first.")
	}
	lib := libs[0]
	files, err := h.ocwClient().Files(ctx, c.ID)
	if err != nil {
		slog.Warn("course add: files failed", "id", c.ID, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	lectures, err := ocw.Lectures(files)
	if err != nil {
		return fail(http.StatusUnprocessableEntity, "This course can't be added: "+err.Error()+".")
	}
	dir, err := courseDir(lib, c)
	if err != nil {
		slog.Error("course add: folder escaped the library", "id", c.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this course.")
	}
	if !h.claimFreeAdd(dir) {
		return fail(http.StatusConflict, "This course is already being added.")
	}
	h.setCourseState(c.ID, func(a *courseAdd) { *a = courseAdd{Running: true, Total: len(lectures)} })
	h.freeWG.Add(1)
	go func() {
		defer h.freeWG.Done()
		defer h.releaseFreeAdd(dir)
		// Bound to the server, not the request.
		actx, cancel := context.WithTimeout(h.bgCtx, courseAddTimeout)
		defer cancel()
		h.runCourseAdd(actx, lib, c, lectures, dir)
	}()
	return addResult{OK: true, State: "adding", Href: "/tv/free/course?id=" + url.QueryEscape(c.ID)}, http.StatusOK
}

// runCourseAdd downloads each lecture not already in dir, scans it and keeps
// it as an episode of the course's local show, so a lecture can be watched
// while the rest download. A lecture that fails is skipped and counted;
// pressing Add again fetches only what is missing (a lecture is in dir only
// once it is whole and checked).
func (h *Handler) runCourseAdd(ctx context.Context, lib bookLibrary, c ocw.Course, lectures []ocw.Lecture, dir string) {
	var lastErr error
	failed := 0
	defer func() {
		h.setCourseState(c.ID, func(a *courseAdd) {
			a.Running, a.Failed, a.Err = false, failed, ""
			if lastErr != nil {
				a.Err = fmt.Sprintf("%d of %d lectures couldn't be added: %v", failed, len(lectures), lastErr)
			}
		})
		slog.Info("course add", "id", c.ID, "lectures", len(lectures), "failed", failed, "err", lastErr)
	}()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		failed, lastErr = len(lectures), err
		return
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		failed, lastErr = len(lectures), errors.New("the library folder leads outside your media folder")
		return
	}
	sweepStaleDownloads(dir)
	scanner := tvscan.New(h.cfg, h.db)
	src := h.ocwClient()
	for i, l := range lectures {
		if ctx.Err() != nil {
			failed, lastErr = failed+len(lectures)-i, ctx.Err()
			return
		}
		dst := filepath.Join(dir, l.FileName(i, len(lectures)))
		if err := h.addLecture(ctx, scanner, src, lib, c, l, dst); err != nil {
			slog.Warn("course add: lecture failed", "id", c.ID, "file", l.File.Name, "err", err)
			failed, lastErr = failed+1, err
		}
		h.setCourseState(c.ID, func(a *courseAdd) { a.Done = i + 1 })
	}
	// The library scan chain makes thumbnails and trickplay and reprobes a
	// failed probe; the lectures themselves are already listed.
	if _, err := h.EnqueueLibraryScan(ctx, lib.ID, "user"); err != nil {
		slog.Warn("course add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
}

// addLecture puts one lecture in place (unless it already is) and keeps it
// under the course's show.
func (h *Handler) addLecture(ctx context.Context, scanner *tvscan.Scanner, src archiveDownloader, lib bookLibrary, c ocw.Course, l ocw.Lecture, dst string) error {
	if !pathguard.WithinRoot(dst, lib.Root) {
		return errors.New("the lecture's file name leaves the library")
	}
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := downloadLecture(ctx, src, c.ID, l, dst); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	fileID, err := scanner.ScanFile(ctx, lib.ID, dst)
	if err != nil {
		return fmt.Errorf("saved but not scanned: %w", err)
	}
	if _, err := tvscan.KeepLocal(ctx, h.db, c.Title, []int64{fileID}); err != nil && !errors.Is(err, tvscan.ErrNothingToKeep) {
		return fmt.Errorf("saved but not added to the show: %w", err)
	}
	return nil
}

// downloadLecture downloads a lecture into a hidden folder beside dst,
// checks it against the archive's checksum, adds MIT's .srt captions when
// the video carries none of its own, and renames it into place. The hidden
// folder is removed whatever happens.
func downloadLecture(ctx context.Context, src archiveDownloader, courseID string, l ocw.Lecture, dst string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "lecture.mp4")
	if err := downloadChecked(ctx, src, courseID, l.File, part, ocw.MaxLectureBytes); err != nil {
		return err
	}
	final := part
	if l.Captions.Name != "" {
		// A lecture without its captions is still the lecture: a failed
		// caption only costs the captions.
		srt := filepath.Join(tmp, "captions.srt")
		captioned := filepath.Join(tmp, "captioned.mp4")
		err := downloadChecked(ctx, src, courseID, l.Captions, srt, ocw.MaxCaptionBytes)
		if err == nil {
			err = video.MuxCaptions(ctx, part, srt, "eng", captioned)
		}
		switch {
		case err == nil:
			final = captioned
		case errors.Is(err, video.ErrHasSubtitles):
		case ctx.Err() != nil:
			return ctx.Err()
		default:
			slog.Warn("course add: captions skipped", "id", courseID, "file", l.Captions.Name, "err", err)
		}
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(final, dst)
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
	res, code := h.addFilm(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, tvFreeBack(r.FormValue("back"), res.Message), http.StatusSeeOther)
}

// addFilm downloads one Prelinger film, scans it and keeps it in the
// Prelinger Archives show. A film is small enough for the request to wait.
func (h *Handler) addFilm(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	f, ok, err := h.prelingerClient().Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("film add: lookup failed", "id", id, "err", err)
		return fail(http.StatusBadGateway, "The Internet Archive didn't answer. Try again in a moment.")
	}
	if !ok {
		return fail(http.StatusNotFound, "That isn't one of the Prelinger Archives' public-domain films.")
	}
	libs, err := h.librariesOfType(ctx, "tv")
	if err != nil {
		slog.Error("film add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	if len(libs) == 0 {
		return fail(http.StatusConflict, "Set up a TV library first.")
	}
	lib := libs[0]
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
		err := h.downloadFilm(dctx, f, dst)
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
	if _, err := tvscan.KeepLocal(dctx, h.db, prelinger.ShowName, []int64{fileID}); err != nil && !errors.Is(err, tvscan.ErrNothingToKeep) {
		slog.Warn("film add: keep failed", "id", f.ID, "err", err)
		return fail(http.StatusInternalServerError, "The film was saved but couldn't be added to the show: "+err.Error())
	}
	if _, err := h.EnqueueLibraryScan(dctx, lib.ID, "user"); err != nil {
		slog.Warn("film add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
	slog.Info("film add", "id", f.ID, "outcome", state, "library_id", lib.ID, "tv_file_id", fileID)
	return addResult{OK: true, State: state, BookID: fileID, Href: "/tv/player?file=" + strconv.FormatInt(fileID, 10)}, http.StatusOK
}

// downloadFilm downloads f's playable copy into a hidden folder beside dst,
// checks it against the archive's checksum, and renames it into place.
func (h *Handler) downloadFilm(ctx context.Context, f prelinger.Film, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, dir); err != nil {
		return errors.New("the library folder leads outside your media folder")
	}
	sweepStaleDownloads(dir)
	src := h.prelingerClient()
	files, err := src.Files(ctx, f.ID)
	if err != nil {
		return err
	}
	file, err := prelinger.PickFile(f.ID, files)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "film.mp4")
	if err := downloadChecked(ctx, src, f.ID, file, part, prelinger.MaxFilmBytes); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(part, dst)
}
