package web

// TV → Free shows → College courses: a course's page and its add, for every
// course source — MIT OpenCourseWare (searched on the Internet Archive) and
// the fixed lists of internal/opencourses (Open Yale Courses, Harvard CS50,
// Stanford Engineering Everywhere). Whatever the source, a course becomes a
// freeCourse: its lectures in order, each with a fetch that checks what it
// downloads, and the add lands them one by one as episodes of the course's
// local show. Rules: internal/ocw/CLAUDE.md, internal/opencourses/CLAUDE.md.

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
	"strings"

	"hespera/internal/iarchive"
	"hespera/internal/ocw"
	"hespera/internal/opencourses"
	"hespera/internal/pathguard"
	"hespera/internal/safego"
	"hespera/internal/tvscan"
	"hespera/internal/video"
)

// courseFileFetcher downloads CS50's and Stanford's lecture files. A Handler
// field, so no test makes a live request.
type courseFileFetcher interface {
	Fetch(ctx context.Context, rawURL string, w io.Writer, max int64) error
}

func (h *Handler) courseFileClient() courseFileFetcher {
	if h.courseFileSrc != nil {
		return h.courseFileSrc
	}
	return opencourses.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// yaleArchive downloads Open Yale's lectures from the Internet Archive.
func (h *Handler) yaleArchive() archiveDownloader {
	if h.yaleSrc != nil {
		return h.yaleSrc
	}
	return iarchive.NewClient("Hespera/" + h.version + " (+" + projectURL + ")")
}

// courseSource reads a course page's or add's ?src=: one of the course
// sources, MIT OpenCourseWare when it names none.
func courseSource(r *http.Request) string {
	src := r.FormValue("src")
	if _, ok := opencourses.SourceByKey(src); ok {
		return src
	}
	return "ocw"
}

// courseStateKey keys a course add's progress: the source and the course's
// id within it (an archive identifier could equal a list's key).
func courseStateKey(src, id string) string { return src + ":" + id }

// courseHref is a course's page.
func courseHref(src, id string) string {
	return "/tv/free/course?" + url.Values{"src": {src}, "id": {id}}.Encode()
}

// courseLecture is one lecture of a course, whatever its source.
type courseLecture struct {
	Title string
	// FileName is its name in the course folder.
	FileName string
	Size     int64
	// Label names its source file in logs.
	Label string
	// fetch writes the video to path and refuses it unless it is checked
	// whole; captions writes its .srt, nil when the source publishes none.
	fetch    func(ctx context.Context, path string) error
	captions func(ctx context.Context, path string) error
}

// freeCourse is a course the tab can show and add.
type freeCourse struct {
	Src, ID string
	// Title is the course's name and its local show's.
	Title string
	// Source and Licence say whose it is; Link is the course on its own site.
	Source, Licence, Link, LinkLabel string
	Dir                              string
	// CoverID is the archive item whose picture becomes the show's poster:
	// MIT's and Yale's courses; "" for CS50 and Stanford, which aren't on
	// the archive.
	CoverID string
	// ArchiveCopies marks an MIT course whose lectures are the archive's own
	// MP4 copies (MIT uploaded none), so the page can say they're low-res.
	ArchiveCopies bool
	Lectures      []courseLecture
}

// courseError is why a course can't be shown or added, with the status an
// add answers with.
type courseError struct {
	code int
	msg  string
}

func (e *courseError) Error() string { return e.msg }

const archiveDown = "The Internet Archive didn't answer. Try again in a moment."

// loadFreeCourse resolves course id of source src for library lib. A course
// from a fixed list resolves from the binary; an MIT course is looked up on
// the archive — only one MIT uploaded is ever accepted, since the id comes
// from the browser.
func (h *Handler) loadFreeCourse(ctx context.Context, lib bookLibrary, src, id string) (freeCourse, error) {
	if src == "ocw" {
		return h.loadOCWCourse(ctx, lib, id)
	}
	s, c, ok := opencourses.Find(src, id)
	if !ok {
		return freeCourse{}, &courseError{http.StatusNotFound, "That isn't one of the courses this tab lists."}
	}
	dir, err := catalogCourseDir(lib, s, c)
	if err != nil {
		return freeCourse{}, &courseError{http.StatusInternalServerError, "Couldn't work out where to save this course."}
	}
	fc := freeCourse{
		Src: src, ID: c.Key, Title: c.Title,
		Source: s.Name, Licence: s.Licence, Link: c.Page, LinkLabel: "on " + strings.TrimPrefix(strings.TrimSuffix(s.Site, "/"), "https://"),
		Dir: dir, CoverID: c.ArchiveID,
	}
	files, archive := h.courseFileClient(), h.yaleArchive()
	for _, l := range c.Lectures {
		cl := courseLecture{Title: l.Title, FileName: l.FileName(len(c.Lectures)), Size: l.Size, Label: l.Label()}
		if l.File != "" {
			item := c.ArchiveID
			f := iarchive.File{Name: l.File, Size: l.Size, SHA1: l.SHA1}
			cl.fetch = func(ctx context.Context, path string) error {
				return downloadChecked(ctx, archive, item, f, path, opencourses.MaxLectureBytes)
			}
		} else {
			cl.fetch = func(ctx context.Context, path string) error {
				return fetchCourseFile(ctx, files, l.URL, path, opencourses.MaxLectureBytes)
			}
		}
		if l.Captions != "" {
			cl.captions = func(ctx context.Context, path string) error {
				return fetchCourseFile(ctx, files, l.Captions, path, opencourses.MaxCaptionBytes)
			}
		}
		fc.Lectures = append(fc.Lectures, cl)
	}
	return fc, nil
}

func (h *Handler) loadOCWCourse(ctx context.Context, lib bookLibrary, id string) (freeCourse, error) {
	archive := h.ocwClient()
	lctx, cancel := context.WithTimeout(ctx, freeShowsSearchTimeout)
	c, ok, err := archive.Lookup(lctx, id)
	cancel()
	if err != nil {
		slog.Warn("free shows: course lookup failed", "id", id, "err", err)
		return freeCourse{}, &courseError{http.StatusBadGateway, archiveDown}
	}
	if !ok {
		return freeCourse{}, &courseError{http.StatusNotFound, "That isn't an MIT OpenCourseWare course."}
	}
	files, err := archive.Files(ctx, c.ID)
	if err != nil {
		slog.Warn("free shows: course files failed", "id", c.ID, "err", err)
		return freeCourse{}, &courseError{http.StatusBadGateway, archiveDown}
	}
	lectures, err := ocw.Lectures(files)
	if err != nil {
		return freeCourse{}, &courseError{http.StatusUnprocessableEntity, "This course can't be added: " + err.Error() + "."}
	}
	dir, err := courseDir(lib, c)
	if err != nil {
		slog.Error("free shows: course folder escaped the library", "id", c.ID, "err", err)
		return freeCourse{}, &courseError{http.StatusInternalServerError, "Couldn't work out where to save this course."}
	}
	fc := freeCourse{
		Src: "ocw", ID: c.ID, Title: c.Title,
		Source: "MIT OpenCourseWare", Licence: "Creative Commons BY-NC-SA", Link: c.DetailsURL(), LinkLabel: "on the Internet Archive",
		Dir: dir, CoverID: c.ID,
	}
	for i, l := range lectures {
		if l.File.Source != "original" {
			fc.ArchiveCopies = true
		}
		cl := courseLecture{Title: l.Title, FileName: l.FileName(i, len(lectures)), Size: l.File.Size, Label: l.File.Name}
		cl.fetch = func(ctx context.Context, path string) error {
			return downloadChecked(ctx, archive, c.ID, l.File, path, ocw.MaxLectureBytes)
		}
		if l.Captions.Name != "" {
			cl.captions = func(ctx context.Context, path string) error {
				return downloadChecked(ctx, archive, c.ID, l.Captions, path, ocw.MaxCaptionBytes)
			}
		}
		fc.Lectures = append(fc.Lectures, cl)
	}
	return fc, nil
}

// catalogCourseDir is <College courses library>/<source folder>/<course title>.
func catalogCourseDir(lib bookLibrary, s opencourses.Source, c opencourses.Course) (string, error) {
	dir := filepath.Join(lib.Root, s.Folder, c.FolderName())
	if !pathguard.WithinRoot(dir, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dir, nil
}

// fetchCourseFile writes the CS50 or Stanford file at rawURL to path.
func fetchCourseFile(ctx context.Context, src courseFileFetcher, rawURL, path string, max int64) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	err = src.Fetch(ctx, rawURL, out, max)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if errors.Is(err, opencourses.ErrTooLarge) {
		return fmt.Errorf("%s is larger than %d MB", rawURL[strings.LastIndex(rawURL, "/")+1:], max>>20)
	}
	return err
}

// lectureRow is one lecture on a course's page.
type lectureRow struct {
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
	lib, hasLib, err := h.findOpenLibrary(ctx, "ocw", "tv")
	if err != nil {
		httpError(w, 500, "internal server error", "load college courses library failed", "handler", "tvFreeCourse", "err", err)
		return
	}
	if !hasLib {
		http.Redirect(w, r, "/tv/free?src="+url.QueryEscape(courseSource(r)), http.StatusSeeOther)
		return
	}
	src, id := courseSource(r), strings.TrimSpace(r.URL.Query().Get("id"))
	data := map[string]any{
		"Breadcrumb": itemTrail([]crumb{bcHome, bcFree, {Label: "College courses", Href: "/tv/free?src=" + src}}),
		"Title":      "Course",
		"Src":        src,
		"Error":      r.URL.Query().Get("error"),
		"SaveTo":     openSaveTo("ocw", "tv"),
		"Back":       courseHref(src, id),
	}
	c, err := h.loadFreeCourse(ctx, lib, src, id)
	var ce *courseError
	switch {
	case errors.As(err, &ce) && ce.code == http.StatusNotFound:
		http.NotFound(w, r)
		return
	case errors.As(err, &ce) && ce.code == http.StatusInternalServerError:
		httpError(w, 500, "internal server error", "course folder escaped the library", "handler", "tvFreeCourse", "src", src, "id", id)
		return
	case err != nil:
		data["LoadError"] = err.Error()
		h.render(w, "tv_free_course.html", data)
		return
	}
	data["Course"] = c
	data["Title"] = c.Title
	state := h.courseState(courseStateKey(c.Src, c.ID))
	data["State"] = state
	if state.Running {
		data["Progress"] = courseProgressText(state)
	}
	if sid := h.localShowNamed(ctx, c.Title); sid != "" {
		data["SeriesHref"] = "/tv/series/" + url.PathEscape(sid)
	}
	rows := make([]lectureRow, len(c.Lectures))
	var total int64
	present, captioned := 0, 0
	for i, l := range c.Lectures {
		rows[i] = lectureRow{Title: l.Title, Size: humanBytes(l.Size), Captions: l.captions != nil}
		if _, err := os.Stat(filepath.Join(c.Dir, l.FileName)); err == nil {
			rows[i].Present = true
			present++
		}
		if rows[i].Captions {
			captioned++
		}
		total += l.Size
	}
	data["Lectures"] = rows
	data["TotalSize"] = humanBytes(total)
	data["Present"] = present
	data["Captioned"] = captioned
	data["Complete"] = present == len(c.Lectures)
	h.render(w, "tv_free_course.html", data)
}

func courseProgressText(a courseAdd) string {
	return fmt.Sprintf("Adding lecture %d of %d…", min(a.Done+1, a.Total), a.Total)
}

// tvFreeCourseStatus answers the course page's poll while an add runs.
func (h *Handler) tvFreeCourseStatus(w http.ResponseWriter, r *http.Request) {
	a := h.courseState(courseStateKey(courseSource(r), r.URL.Query().Get("id")))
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
	src, id := courseSource(r), strings.TrimSpace(r.FormValue("id"))
	res, code := h.startCourseAdd(r.Context(), src, id)
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, tvFreeBack(courseHref(src, id), res.Message), http.StatusSeeOther)
}

// startCourseAdd checks the course and starts adding its lectures in the
// background: a course is gigabytes, so the request answers at once and the
// course page shows the add's progress.
func (h *Handler) startCourseAdd(ctx context.Context, src, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	lib, err := h.ensureOpenLibrary(ctx, "ocw", "tv")
	if err != nil {
		slog.Error("course add: college courses library", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't make the College courses library: "+err.Error())
	}
	c, err := h.loadFreeCourse(ctx, lib, src, id)
	if err != nil {
		var ce *courseError
		if errors.As(err, &ce) {
			return fail(ce.code, ce.msg)
		}
		return fail(http.StatusInternalServerError, err.Error())
	}
	if !h.claimFreeAdd(c.Dir) {
		return fail(http.StatusConflict, "This course is already being added.")
	}
	key := courseStateKey(c.Src, c.ID)
	h.setCourseState(key, func(a *courseAdd) { *a = courseAdd{Running: true, Total: len(c.Lectures)} })
	h.freeWG.Add(1)
	safego.Go("course add", func() {
		defer h.freeWG.Done()
		defer h.releaseFreeAdd(c.Dir)
		// Bound to the server, not the request.
		actx, cancel := context.WithTimeout(h.bgCtx, courseAddTimeout)
		defer cancel()
		h.runCourseAdd(actx, lib, c)
	})
	return addResult{OK: true, State: "adding", Href: courseHref(c.Src, c.ID)}, http.StatusOK
}

// runCourseAdd downloads each lecture not already in the course folder,
// scans it and keeps it as an episode of the course's local show, so a
// lecture can be watched while the rest download. A lecture that fails is
// skipped and counted; pressing Add again fetches only what is missing (a
// lecture is in the folder only once it is whole and checked).
func (h *Handler) runCourseAdd(ctx context.Context, lib bookLibrary, c freeCourse) {
	key := courseStateKey(c.Src, c.ID)
	n := len(c.Lectures)
	var lastErr error
	failed := 0
	defer func() {
		h.setCourseState(key, func(a *courseAdd) {
			a.Running, a.Failed, a.Err = false, failed, ""
			if lastErr != nil {
				a.Err = fmt.Sprintf("%d of %d lectures couldn't be added: %v", failed, n, lastErr)
			}
		})
		slog.Info("course add", "src", c.Src, "id", c.ID, "lectures", n, "failed", failed, "err", lastErr)
	}()
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		failed, lastErr = n, err
		return
	}
	if _, err := pathguard.ResolveExistingUnderRoot(h.cfg.MediaRoot, c.Dir); err != nil {
		failed, lastErr = n, errors.New("the library folder leads outside your media folder")
		return
	}
	sweepStaleDownloads(c.Dir)
	scanner := tvscan.New(h.cfg, h.db)
	posterDone := false
	for i, l := range c.Lectures {
		if ctx.Err() != nil {
			failed, lastErr = failed+n-i, ctx.Err()
			return
		}
		if err := h.addLecture(ctx, scanner, lib, c, l); err != nil {
			slog.Warn("course add: lecture failed", "src", c.Src, "id", c.ID, "file", l.Label, "err", err)
			failed, lastErr = failed+1, err
		} else if !posterDone {
			// The first lecture in place made the show: give it its poster
			// now rather than after the last lecture, hours later.
			posterDone = true
			h.saveLocalPoster(ctx, h.localShowNamed(ctx, c.Title), c.CoverID)
		}
		h.setCourseState(key, func(a *courseAdd) { a.Done = i + 1 })
	}
	// The library scan chain makes thumbnails and trickplay and reprobes a
	// failed probe; the lectures themselves are already listed.
	if _, err := h.EnqueueLibraryScan(ctx, lib.ID, "user"); err != nil {
		slog.Warn("course add: library scan failed to enqueue", "library_id", lib.ID, "err", err)
	}
}

// addLecture puts one lecture in place (unless it already is) and keeps it
// under the course's show.
func (h *Handler) addLecture(ctx context.Context, scanner *tvscan.Scanner, lib bookLibrary, c freeCourse, l courseLecture) error {
	dst := filepath.Join(c.Dir, l.FileName)
	if !pathguard.WithinRoot(dst, lib.Root) {
		return errors.New("the lecture's file name leaves the library")
	}
	if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
		if err := downloadLecture(ctx, l, dst); err != nil {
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
// checked by its fetch, adds the source's .srt captions when the video
// carries none of its own, and renames it into place. The hidden folder is
// removed whatever happens.
func downloadLecture(ctx context.Context, l courseLecture, dst string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".hespera-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	part := filepath.Join(tmp, "lecture.mp4")
	if err := l.fetch(ctx, part); err != nil {
		return err
	}
	final := part
	if l.captions != nil {
		// A lecture without its captions is still the lecture: a failed
		// caption only costs the captions.
		srt := filepath.Join(tmp, "captions.srt")
		captioned := filepath.Join(tmp, "captioned.mp4")
		err := l.captions(ctx, srt)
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
			slog.Warn("course add: captions skipped", "file", l.Label, "err", err)
		}
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.Rename(final, dst)
}
