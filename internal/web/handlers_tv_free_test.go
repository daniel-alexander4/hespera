package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/iarchive"
	"hespera/internal/ocw"
	"hespera/internal/prelinger"
	"hespera/internal/video"
)

// fakeArchive stands in for archive.org: each item's file list and bytes.
type fakeArchive struct {
	mu        sync.Mutex
	files     map[string][]iarchive.File
	bodies    map[string][]byte // "<id>/<name>" → bytes
	searches  []string
	sorts     []string
	pages     []int
	total     int
	downloads []string
	started   chan struct{} // closed when the first download starts
	gate      chan struct{} // when set, downloads wait for it
}

func (f *fakeArchive) record(q, sort string, page int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, q)
	f.sorts = append(f.sorts, sort)
	f.pages = append(f.pages, page)
}

func (f *fakeArchive) Files(ctx context.Context, id string) ([]iarchive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[id], nil
}

func (f *fakeArchive) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	f.mu.Lock()
	f.downloads = append(f.downloads, id+"/"+name)
	started, gate := f.started, f.gate
	f.started = nil
	body, ok := f.bodies[id+"/"+name]
	f.mu.Unlock()
	if started != nil {
		close(started)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if !ok {
		return errors.New("the Internet Archive has no such file")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeArchive) downloadCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.downloads)
}

// put lists a file on an item, its size and checksum taken from body.
func (f *fakeArchive) put(id string, file iarchive.File, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sum := sha1.Sum(body)
	file.SHA1, file.Size = hex.EncodeToString(sum[:]), int64(len(body))
	f.files[id] = append(f.files[id], file)
	f.bodies[id+"/"+file.Name] = body
}

type fakeOCW struct {
	*fakeArchive
	courses []ocw.Course
}

func (f *fakeOCW) Search(ctx context.Context, q, sort string, n, page int) ([]ocw.Course, int, error) {
	f.record(q, sort, page)
	return f.courses, max(f.total, len(f.courses)), nil
}

func (f *fakeOCW) Lookup(ctx context.Context, id string) (ocw.Course, bool, error) {
	for _, c := range f.courses {
		if c.ID == id {
			return c, true, nil
		}
	}
	return ocw.Course{}, false, nil
}

type fakePrelinger struct {
	*fakeArchive
	films []prelinger.Film
}

func (f *fakePrelinger) Search(ctx context.Context, q, sort string, n, page int) ([]prelinger.Film, int, error) {
	f.record(q, sort, page)
	return f.films, max(f.total, len(f.films)), nil
}

func (f *fakePrelinger) Lookup(ctx context.Context, id string) (prelinger.Film, bool, error) {
	for _, c := range f.films {
		if c.ID == id {
			return c, true, nil
		}
	}
	return prelinger.Film{}, false, nil
}

// clip is a 2 s H.264/AAC MP4, different for each seed.
func clip(t *testing.T, seed string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "clip.mp4")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=96x64:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=duration=2", "-metadata", "comment="+seed,
		"-c:v", "libx264", "-c:a", "aac", out).CombinedOutput(); err != nil {
		t.Fatalf("clip: %v %s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const course1806 = "MIT18.06S05_MP4"

func newFreeShowsHandler(t *testing.T, withLibrary bool) (*Handler, *fakeOCW, *fakePrelinger, string) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	// An add queues a library scan that outlives it. Shutdown cancels it,
	// drops what is still queued and waits for the job worker, so the DB
	// (closed by an earlier-registered cleanup, which runs later) outlives it.
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	o := &fakeOCW{fakeArchive: &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{}},
		courses: []ocw.Course{{ID: course1806, Title: "MIT 18.06 Linear Algebra, Spring 2005", Year: "2005"}}}
	p := &fakePrelinger{fakeArchive: &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{}},
		films: []prelinger.Film{
			{ID: "HealthYo1953", Title: "Health: Your Posture", Year: "1953", Runtime: "10:20"},
			{ID: "Doctorin1946", Title: "Doctor in Industry", Year: "1946", Runtime: "18:47"},
		}}
	h.ocwSrc, h.prelingerSrc = o, p
	// No item has a picture unless a test gives it one; nothing goes live.
	h.freeArtSrc = &fakeCovers{bodies: map[string][]byte{}}
	// The Free Resources folder: courses land in its College Courses library,
	// Prelinger's films in Archive Films (Set up makes each).
	root := filepath.Join(h.cfg.MediaRoot, openMediaDir)
	if withLibrary {
		for _, key := range []string{"ocw", "prelinger"} {
			if _, err := h.ensureOpenLibrary(context.Background(), key, "tv"); err != nil {
				t.Fatal(err)
			}
		}
	}
	return h, o, p, root
}

// threeLectures lists 18.06's first lectures out of order, as the archive
// may: lecture 2 ships an .srt and has no captions of its own.
func threeLectures(t *testing.T, o *fakeOCW) {
	o.put(course1806, iarchive.File{Name: "10.mp4", Title: "10. The Four Fundamental Subspaces", Source: "original", Format: "MPEG4"}, clip(t, "10"))
	o.put(course1806, iarchive.File{Name: "01.mp4", Title: "1. The Geometry of Linear Equations", Source: "original", Format: "MPEG4"}, clip(t, "1"))
	o.put(course1806, iarchive.File{Name: "02.mp4", Title: "2. Elimination with Matrices", Source: "original", Format: "MPEG4"}, clip(t, "2"))
	o.put(course1806, iarchive.File{Name: "02.srt", Source: "original", Format: "SubRip"}, []byte("1\n00:00:00,200 --> 00:00:01,500\nElimination.\n"))
	o.put(course1806, iarchive.File{Name: "01.ogv", Source: "derivative", Format: "Ogg Video"}, []byte("not this one"))
}

// waitCourse waits for a course add to finish.
func waitCourse(t *testing.T, h *Handler, id string) courseAdd {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if a := h.courseState(id); !a.Running {
			return a
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the course add never finished")
	return courseAdd{}
}

// episodes is each kept file's name and episode in a show, in episode order.
func episodes(t *testing.T, h *Handler, seriesID string) []string {
	t.Helper()
	rows, err := h.db.Query(`SELECT f.abs_path, i.season_number, i.episode_numbers_csv FROM tv_series_identities i
JOIN tv_series_files f ON f.id = i.file_id WHERE i.series_id=? AND i.status='matched' ORDER BY i.season_number, CAST(i.episode_numbers_csv AS INTEGER)`, seriesID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path, ep string
		var season int
		if err := rows.Scan(&path, &season, &ep); err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.Base(path)+"@"+ep)
	}
	return out
}

func postFreeShows(t *testing.T, h *Handler, path string, form url.Values) (int, addResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	var res addResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("answer %q: %v", rec.Body.String(), err)
	}
	return rec.Code, res
}

func TestFreeShowsSetupCreatesTheLibraryAndContactsNothing(t *testing.T) {
	h, o, p, root := newFreeShowsHandler(t, false)
	code, body := getPage(t, h, "/tv/free")
	if code != 200 || !strings.Contains(body, `action="/tv/free/setup"`) || !strings.Contains(body, filepath.Join(openMediaDir, "College Courses")) {
		t.Fatalf("setup page %d: %s", code, body)
	}
	if len(o.searches)+len(p.searches) != 0 {
		t.Fatal("the setup page searched archive.org")
	}
	req := httptest.NewRequest(http.MethodPost, "/tv/free/setup", strings.NewReader(url.Values{"back": {"/tv/free?src=prelinger"}, "src": {"prelinger"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tv/free?src=prelinger" {
		t.Fatalf("setup answered %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	// Prelinger's Set up makes the Archive films library, and only it.
	lib, ok, err := h.findOpenLibrary(context.Background(), "prelinger", "tv")
	if err != nil || !ok || lib.Root != filepath.Join(root, "Archive Films") {
		t.Fatalf("archive films library %+v %v, %v", lib, ok, err)
	}
	if _, ok, _ := h.findOpenLibrary(context.Background(), "ocw", "tv"); ok {
		t.Fatal("Prelinger's Set up made the College courses library too")
	}
	if libs, _ := h.librariesOfType(context.Background(), "tv"); len(libs) != 0 {
		t.Fatalf("Set up made a library of the user's own: %+v", libs)
	}
	// And the TV page, which is the household's own, never links to it:
	// free shows are reached from Free Resources.
	if _, body := getPage(t, h, "/tv"); strings.Contains(body, `href="/tv/free`) {
		t.Fatal("the TV page links to Free shows")
	}
}

func TestFreeShowsSearchesEachSourceAndPages(t *testing.T) {
	h, o, p, _ := newFreeShowsHandler(t, true)
	code, body := getPage(t, h, "/tv/free")
	if code != 200 || !strings.Contains(body, `href="/tv/free/course?src=ocw&amp;id=MIT18.06S05_MP4"`) {
		t.Fatalf("courses page %d: %s", code, body)
	}
	if len(o.searches) != 1 || len(p.searches) != 0 {
		t.Fatalf("searches: ocw %v, prelinger %v", o.searches, p.searches)
	}
	p.total = 1876
	code, body = getPage(t, h, "/tv/free?src=prelinger&q=doctor&page=2")
	if code != 200 || !strings.Contains(body, `action="/tv/free/film/add"`) || !strings.Contains(body, "Doctor in Industry") {
		t.Fatalf("films page %d: %s", code, body)
	}
	if len(p.searches) != 1 || p.searches[0] != "doctor" || p.pages[0] != 2 {
		t.Fatalf("prelinger asked %v pages %v", p.searches, p.pages)
	}
	if !strings.Contains(body, `max="32" value="2"`) || !strings.Contains(body, `href="/tv/free?q=doctor&amp;src=prelinger&page=3"`) {
		t.Fatalf("pager wrong")
	}
	if !strings.Contains(body, `name="back" value="/tv/free?q=doctor&amp;src=prelinger&amp;page=2"`) {
		t.Fatal("an Add doesn't come back to the page it was made from")
	}
}

func TestCourseAddLandsEveryLectureInOrderAsOneShow(t *testing.T) {
	h, o, _, root := newFreeShowsHandler(t, true)
	threeLectures(t, o)
	code, body := getPage(t, h, "/tv/free/course?id="+course1806)
	if code != 200 || !strings.Contains(body, "3 lectures") || !strings.Contains(body, "captions for 1") || !strings.Contains(body, `action="/tv/free/course/add"`) {
		t.Fatalf("course page %d: %s", code, body)
	}
	if !strings.Contains(body, `<nav class="breadcrumb" aria-label="Breadcrumb" data-couch-climb>`) {
		t.Error("a course's Back doesn't climb to College courses off the TV")
	}
	if o.downloadCount() != 0 {
		t.Fatal("opening a course downloaded something")
	}
	code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}})
	if code != 200 || !res.OK || res.State != "adding" {
		t.Fatalf("add %d %+v", code, res)
	}
	if a := waitCourse(t, h, courseStateKey("ocw", course1806)); a.Err != "" || a.Done != 3 || a.Failed != 0 {
		t.Fatalf("add ended %+v", a)
	}
	dir := filepath.Join(root, "College Courses", "MIT OpenCourseWare", "MIT 18.06 Linear Algebra, Spring 2005 [MIT18.06S05_MP4]")
	sid := h.localShowNamed(context.Background(), "MIT 18.06 Linear Algebra, Spring 2005")
	if sid == "" {
		t.Fatal("no local show for the course")
	}
	got := strings.Join(episodes(t, h, sid), " | ")
	want := "01 - 1. The Geometry of Linear Equations.mp4@1 | 02 - 2. Elimination with Matrices.mp4@2 | 03 - 10. The Four Fundamental Subspaces.mp4@3"
	if got != want {
		t.Fatalf("episodes\n got %s\nwant %s", got, want)
	}
	// MIT's .srt rode in as a text track; the others were left as they came.
	pr, err := video.Probe(context.Background(), filepath.Join(dir, "02 - 2. Elimination with Matrices.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	subs := 0
	for _, s := range pr.Streams {
		if s.CodecType == "subtitle" {
			subs++
		}
	}
	if subs != 1 {
		t.Fatalf("lecture 2 has %d subtitle tracks", subs)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "01 - 1. The Geometry of Linear Equations.mp4")); string(b) != string(o.bodies[course1806+"/01.mp4"]) {
		t.Fatal("lecture 1 isn't the archive's bytes")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".hespera-dl-*")); len(left) != 0 {
		t.Fatalf("temps left behind: %v", left)
	}
	// The course page now leads to the show and offers no second add.
	_, body = getPage(t, h, "/tv/free/course?id="+course1806)
	if !strings.Contains(body, `href="/tv/series/`+sid+`"`) || strings.Contains(body, `action="/tv/free/course/add"`) {
		t.Fatalf("finished course page: %s", body)
	}
	if _, body := getPage(t, h, "/tv/free"); !strings.Contains(body, "In your library") {
		t.Fatal("the course card doesn't say it is in the library")
	}
	// Adding again downloads nothing.
	n := o.downloadCount()
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
		t.Fatalf("re-add %d %+v", code, res)
	}
	waitCourse(t, h, courseStateKey("ocw", course1806))
	if o.downloadCount() != n {
		t.Fatalf("re-add downloaded %d files", o.downloadCount()-n)
	}
	if got2 := strings.Join(episodes(t, h, sid), " | "); got2 != want {
		t.Fatalf("re-add changed the show: %s", got2)
	}
}

func TestCourseAddRefusesABadLectureAndTheRestStillLand(t *testing.T) {
	h, o, _, root := newFreeShowsHandler(t, true)
	threeLectures(t, o)
	good := o.bodies[course1806+"/02.mp4"]
	bad := append([]byte{}, good...)
	bad[len(bad)-1] ^= 0xff // the same length, not the archive's copy
	o.bodies[course1806+"/02.mp4"] = bad
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
		t.Fatalf("add %d %+v", code, res)
	}
	a := waitCourse(t, h, courseStateKey("ocw", course1806))
	if a.Failed != 1 || !strings.Contains(a.Err, "1 of 3 lectures") || !strings.Contains(a.Err, "doesn't match") {
		t.Fatalf("add ended %+v", a)
	}
	dir := filepath.Join(root, "College Courses", "MIT OpenCourseWare", "MIT 18.06 Linear Algebra, Spring 2005 [MIT18.06S05_MP4]")
	if _, err := os.Stat(filepath.Join(dir, "02 - 2. Elimination with Matrices.mp4")); err == nil {
		t.Fatal("a lecture that failed its checksum was kept")
	}
	if _, body := getPage(t, h, "/tv/free/course?id="+course1806); !strings.Contains(body, "1 of 3 lectures couldn") || !strings.Contains(body, "Add the rest") {
		t.Fatalf("course page after a failure: %s", body)
	}
	// Pressing Add again fetches only the missing lecture.
	o.bodies[course1806+"/02.mp4"] = good
	n := o.downloadCount()
	postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}})
	if a := waitCourse(t, h, courseStateKey("ocw", course1806)); a.Err != "" {
		t.Fatalf("second add %+v", a)
	}
	var fetched []string
	o.mu.Lock()
	fetched = append(fetched, o.downloads[n:]...)
	o.mu.Unlock()
	if strings.Join(fetched, " ") != course1806+"/02.mp4 "+course1806+"/02.srt" {
		t.Fatalf("second add fetched %v", fetched)
	}
	sid := h.localShowNamed(context.Background(), "MIT 18.06 Linear Algebra, Spring 2005")
	if got := len(episodes(t, h, sid)); got != 3 {
		t.Fatalf("show has %d episodes", got)
	}
}

func TestCourseAddRunsOnceAndReportsProgress(t *testing.T) {
	h, o, _, _ := newFreeShowsHandler(t, true)
	threeLectures(t, o)
	o.started, o.gate = make(chan struct{}), make(chan struct{})
	started := o.started
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
		t.Fatalf("add %d %+v", code, res)
	}
	<-started
	if code, _ := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != http.StatusConflict {
		t.Fatalf("a second add while one runs answered %d", code)
	}
	_, body := getPage(t, h, "/tv/free/course/status?id="+course1806)
	if !strings.Contains(body, `"pending":true`) || !strings.Contains(body, "Adding lecture 1 of 3") {
		t.Fatalf("status %s", body)
	}
	if _, body := getPage(t, h, "/tv/free/course?id="+course1806); !strings.Contains(body, `data-free-pending="/tv/free/course/status?src=ocw&amp;id=MIT18.06S05_MP4"`) {
		t.Fatal("the course page doesn't poll a running add")
	}
	close(o.gate)
	waitCourse(t, h, courseStateKey("ocw", course1806))
	if _, body := getPage(t, h, "/tv/free/course/status?id="+course1806); !strings.Contains(body, `"pending":false`) {
		t.Fatalf("status after %s", body)
	}
}

func TestCourseAddTakesOnlyMITsCourses(t *testing.T) {
	h, o, _, _ := newFreeShowsHandler(t, true)
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {"SomeoneElsesUpload"}}); code != http.StatusNotFound || res.OK {
		t.Fatalf("a non-MIT item answered %d %+v", code, res)
	}
	if code, _ := getPage(t, h, "/tv/free/course?id=SomeoneElsesUpload"); code != http.StatusNotFound {
		t.Fatalf("a non-MIT course page answered %d", code)
	}
	if o.downloadCount() != 0 {
		t.Fatal("downloaded from an item that isn't MIT's")
	}
}

func TestFilmAddJoinsOnePrelingerShowByYear(t *testing.T) {
	h, _, p, root := newFreeShowsHandler(t, true)
	for _, f := range p.films {
		p.put(f.ID, iarchive.File{Name: f.ID + ".mpeg", Format: "MPEG2", Source: "original"}, []byte("the MPEG-2 original"))
		p.put(f.ID, iarchive.File{Name: f.ID + ".mp4", Format: "h.264", Source: "derivative"}, clip(t, f.ID))
	}
	code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"HealthYo1953"}})
	if code != 200 || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/tv/player?file=") {
		t.Fatalf("add %d %+v", code, res)
	}
	if code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"Doctorin1946"}}); code != 200 || !res.OK {
		t.Fatalf("second add %d %+v", code, res)
	}
	sid := h.localShowNamed(context.Background(), "Prelinger Archives")
	got := strings.Join(episodes(t, h, sid), " | ")
	if got != "1946 - Doctor in Industry [Doctorin1946].mp4@1 | 1953 - Health Your Posture [HealthYo1953].mp4@2" {
		t.Fatalf("episodes %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Archive Films", "1946 - Doctor in Industry [Doctorin1946].mp4")); string(b) != string(p.bodies["Doctorin1946/Doctorin1946.mp4"]) {
		t.Fatal("the film isn't the archive's H.264 copy")
	}
	if _, body := getPage(t, h, "/tv/free?src=prelinger"); strings.Count(body, "Watch") < 2 || strings.Contains(body, `action="/tv/free/film/add"`) {
		t.Fatal("added films still offer Add")
	}
	if code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"Doctorin1946"}}); code != 200 || res.State != "present" {
		t.Fatalf("re-add %d %+v", code, res)
	}
}

func TestFilmAddRefusesABadDownloadAndAnyOtherItem(t *testing.T) {
	h, _, p, root := newFreeShowsHandler(t, true)
	p.put("Doctorin1946", iarchive.File{Name: "Doctorin1946.mp4", Format: "h.264", Source: "derivative"}, []byte("the archive's bytes"))
	p.bodies["Doctorin1946/Doctorin1946.mp4"] = []byte("someone elses bytes") // same length
	if code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"Doctorin1946"}}); code != http.StatusBadGateway || !strings.Contains(res.Message, "doesn't match") {
		t.Fatalf("bad download answered %d %+v", code, res)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "Archive Films")); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
	if code, _ := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"Other1950"}}); code != http.StatusNotFound {
		t.Fatalf("an item outside the filter answered %d", code)
	}
}

// A file the archive lists without a checksum is still held to its size.
func TestDownloadCheckedHoldsAFileWithoutAChecksumToItsSize(t *testing.T) {
	a := &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{"x/a.srt": []byte("four")}}
	path := filepath.Join(t.TempDir(), "a.srt")
	if err := downloadChecked(context.Background(), a, "x", iarchive.File{Name: "a.srt", Size: 4}, path, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := downloadChecked(context.Background(), a, "x", iarchive.File{Name: "a.srt", Size: 5}, path, 1<<20); err == nil {
		t.Fatal("a short file was accepted")
	}
}

// A course MIT uploaded only as RealMedia is added from the archive's MP4
// copies, and its page says they're low-res copies; a course with MIT's own
// MP4s says nothing of the kind.
func TestCoursePageSaysWhenLecturesAreTheArchivesCopies(t *testing.T) {
	const note = "own copies of its old videos"
	h, o, _, _ := newFreeShowsHandler(t, true)
	o.put(course1806, iarchive.File{Name: "lec01.rm", Title: "1. The Geometry of Linear Equations", Source: "original", Format: "Real Media"}, []byte("realmedia"))
	o.put(course1806, iarchive.File{Name: "lec01.mp4", Source: "derivative", Format: "h.264", Original: "lec01.rm"}, clip(t, "1"))
	code, body := getPage(t, h, "/tv/free/course?id="+course1806)
	if code != 200 || !strings.Contains(body, "1 lectures") {
		t.Fatalf("course page %d, lectures line missing", code)
	}
	if !strings.Contains(body, note) {
		t.Fatal("a course of archive copies doesn't say so")
	}

	h2, o2, _, _ := newFreeShowsHandler(t, true)
	threeLectures(t, o2)
	if _, body := getPage(t, h2, "/tv/free/course?id="+course1806); strings.Contains(body, note) || !strings.Contains(body, "3 lectures") {
		t.Fatal("a course of MIT's own MP4s says they're archive copies")
	}
}
