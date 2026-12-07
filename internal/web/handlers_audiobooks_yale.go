package web

// Audiobooks → Free audiobooks → Open Yale lectures: the 42 Open Yale
// courses the Internet Archive holds only as MP3 lectures, from the fixed
// list in internal/opencourses (every file pinned by size and SHA-1). The
// page renders from the binary and contacts no one. Add downloads a course's
// lectures (1–2 GB) in the background and joins them into one m4b with a
// chapter per lecture, like a LibriVox book. Rules:
// internal/opencourses/CLAUDE.md.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
	"hespera/internal/opencourses"
	"hespera/internal/pathguard"
	"hespera/internal/safego"
	"hespera/internal/video"
)

// yaleAudioPage is the source's page.
const yaleAudioPage = "/audiobooks/free?src=yale"

// audiobookSourceTab is one entry in Free audiobooks' source row.
type audiobookSourceTab struct{ Key, Name, Href string }

var audiobookSourceTabs = []audiobookSourceTab{
	{"librivox", "LibriVox", "/audiobooks/free"},
	{"yale", "Open Yale lectures", yaleAudioPage},
}

// freeAudiobookSource reads Free audiobooks' ?src=: "yale", else LibriVox.
func freeAudiobookSource(r *http.Request) string {
	if r.URL.Query().Get("src") == "yale" {
		return "yale"
	}
	return "librivox"
}

// yaleAudioStateKey keys an Open Yale course add's progress in courseAdds,
// apart from TV's course adds.
func yaleAudioStateKey(id string) string { return "yale-audio:" + id }

// yaleAudioCard is one course on the page; Back is the page the Add
// returns to.
type yaleAudioCard struct {
	opencourses.AudioCourse
	InLibrary, Adding   bool
	AudiobookID         int64
	Progress, Err, Back string
}

// yaleAudioCols is the Open Yale list, sorted in Go over every course; by
// title until a heading says otherwise.
var yaleAudioCols = []listCol{
	{Label: "Course", Key: "title"},
	{Label: "Lecturer", Key: "lecturer"},
	{Label: "Lectures", Num: true},
	{Label: "Length", Key: "length", Num: true},
	{Label: "Size", Key: "size", Num: true, Desc: true},
	{},
}

func sortYaleAudio(cards []yaleAudioCard, key string, desc bool) {
	slices.SortStableFunc(cards, func(a, b yaleAudioCard) int {
		switch key {
		case "title":
			return cmpText(a.Title, b.Title, desc)
		case "lecturer":
			return cmpText(a.Lecturer, b.Lecturer, desc)
		case "length":
			return cmpNum(a.Seconds, b.Seconds, desc)
		case "size":
			return cmpNum(a.Size(), b.Size(), desc)
		}
		return 0
	})
}

func (h *Handler) yaleAudioCards(ctx context.Context, lib bookLibrary, back string) []yaleAudioCard {
	out := make([]yaleAudioCard, 0, len(opencourses.YaleAudio))
	for _, c := range opencourses.YaleAudio {
		card := yaleAudioCard{AudioCourse: c, Back: back}
		state := h.courseState(yaleAudioStateKey(c.ID))
		if dst, err := yaleAudioDestination(lib, c); err == nil {
			if _, err := os.Stat(dst); err == nil {
				card.InLibrary = true
				card.AudiobookID = h.audiobookIDAt(ctx, lib.ID, dst)
			}
		}
		switch {
		case card.InLibrary:
		case state.Running:
			card.Adding, card.Progress = true, yaleAudioProgressText(state)
		default:
			card.Err = state.Err
		}
		out = append(out, card)
	}
	return out
}

// yaleAudioDestination is <library>/Open Yale Courses/<Course> [<id>].m4b.
func yaleAudioDestination(lib bookLibrary, c opencourses.AudioCourse) (string, error) {
	if !iarchive.ValidID(c.ID) {
		return "", errors.New("not an Internet Archive identifier")
	}
	dst := filepath.Join(lib.Root, opencourses.AudioFolder, gutenberg.SafeName(c.Title, c.ID)+" ["+c.ID+"].m4b")
	if !pathguard.WithinRoot(dst, lib.Root) {
		return "", errors.New("destination escapes the library")
	}
	return dst, nil
}

func yaleAudioProgressText(a courseAdd) string {
	if a.Done >= a.Total {
		return "Joining the lectures into one book…"
	}
	return fmt.Sprintf("Downloading lecture %d of %d…", a.Done+1, a.Total)
}

// audiobooksFreeYaleStatus answers the page's poll while an add runs.
func (h *Handler) audiobooksFreeYaleStatus(w http.ResponseWriter, r *http.Request) {
	a := h.courseState(yaleAudioStateKey(r.URL.Query().Get("id")))
	res := map[string]any{"pending": a.Running}
	if a.Running {
		res["progress"] = yaleAudioProgressText(a)
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) audiobooksFreeYaleAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	res, code := h.startYaleAudioAdd(r.Context(), strings.TrimSpace(r.FormValue("id")))
	if requestWantsJSON(r) {
		writeJSON(w, code, res)
		return
	}
	http.Redirect(w, r, librivoxBack(r, res.Message), http.StatusSeeOther)
}

// yaleJoinMargin is room kept free beyond the add's own need.
const yaleJoinMargin = 256 << 20

// startYaleAudioAdd checks the course and starts adding it in the
// background: a course is 1–2 GB, so the request answers at once and the page
// shows the add's progress.
func (h *Handler) startYaleAudioAdd(ctx context.Context, id string) (addResult, int) {
	fail := func(code int, msg string) (addResult, int) { return addResult{Message: msg}, code }
	libs, err := h.librariesOfType(ctx, "audiobooks")
	if err != nil {
		slog.Error("yale audio add: load libraries failed", "err", err)
		return fail(http.StatusInternalServerError, "Couldn't read your libraries.")
	}
	if len(libs) == 0 {
		return fail(http.StatusConflict, "Set up an Audiobooks library first.")
	}
	lib := libs[0]
	// Only a course the list names is downloaded: the id comes from the
	// browser.
	c, ok := opencourses.AudioByID(id)
	if !ok {
		return fail(http.StatusNotFound, "That isn't one of the Open Yale courses this tab lists.")
	}
	dst, err := yaleAudioDestination(lib, c)
	if err != nil {
		slog.Error("yale audio add: destination escaped the library", "id", c.ID, "err", err)
		return fail(http.StatusInternalServerError, "Couldn't work out where to save this course.")
	}
	if _, err := os.Stat(dst); err == nil {
		abID, err := h.scanFreeAudiobook(ctx, lib, dst)
		if err != nil {
			return fail(http.StatusInternalServerError, "The course is saved but couldn't be added to the library: "+err.Error())
		}
		return addResult{OK: true, State: "present", BookID: abID, Href: audiobookHref(abID)}, http.StatusOK
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(http.StatusInternalServerError, "Couldn't check your library: "+err.Error())
	}
	// The lectures and the joined book sit side by side until the join ends.
	need := uint64(2*c.Size()) + yaleJoinMargin
	free := h.diskFreeSrc
	if free == nil {
		free = diskFree
	}
	if have, ok := free(lib.Root); ok && have < need {
		return fail(http.StatusInsufficientStorage, fmt.Sprintf("Not enough free space: this course needs about %s free while it is put together, and the library's disk has %s.",
			humanBytes(int64(need)), humanBytes(int64(have))))
	}
	if !h.claimFreeAdd(dst) {
		return fail(http.StatusConflict, "This course is already being added.")
	}
	key := yaleAudioStateKey(c.ID)
	h.setCourseState(key, func(a *courseAdd) { *a = courseAdd{Running: true, Total: len(c.Lectures)} })
	h.freeWG.Add(1)
	safego.Go("yale audio add", func() {
		defer h.freeWG.Done()
		defer h.releaseFreeAdd(dst)
		// Bound to the server, not the request.
		actx, cancel := context.WithTimeout(h.bgCtx, courseAddTimeout)
		defer cancel()
		h.runYaleAudioAdd(actx, lib, c, dst)
	})
	return addResult{OK: true, State: "adding", Href: yaleAudioPage}, http.StatusOK
}

// runYaleAudioAdd downloads every lecture, checked against the list, joins
// them into one book and lists it. Any failure fails the course: a book with
// a lecture missing would read as whole.
func (h *Handler) runYaleAudioAdd(ctx context.Context, lib bookLibrary, c opencourses.AudioCourse, dst string) {
	key := yaleAudioStateKey(c.ID)
	var err error
	var abID int64
	defer func() {
		h.setCourseState(key, func(a *courseAdd) {
			a.Running, a.Err = false, ""
			if err != nil {
				a.Err = "Couldn't add " + c.Title + ": " + err.Error()
			}
		})
		slog.Info("yale audio add", "id", c.ID, "lectures", len(c.Lectures), "audiobook_id", abID, "err", err)
	}()
	book := archiveBook{
		ID: c.ID, Ext: ".mp3", MaxPart: opencourses.MaxAudioLectureBytes, MaxCover: opencourses.MaxAudioCoverBytes,
		Tags: video.BookTags{Title: c.Title, Author: c.Author()},
	}
	for _, l := range c.Lectures {
		book.Parts = append(book.Parts, iarchive.File{Name: l.File, Size: l.Size, SHA1: l.SHA1})
		book.Tags.PartTitles = append(book.Tags.PartTitles, l.Title)
	}
	if c.Cover.Name != "" {
		book.Cover = iarchive.File{Name: c.Cover.Name, Size: c.Cover.Size, SHA1: c.Cover.SHA1}
	}
	err = h.joinArchiveBook(ctx, h.yaleArchive(), book, dst, func(done int) {
		h.setCourseState(key, func(a *courseAdd) { a.Done = done })
	})
	if err != nil {
		return
	}
	abID, err = h.scanFreeAudiobook(ctx, lib, dst)
}
