package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/opencourses"
	"hespera/internal/video"
)

// fakeCourseFiles stands in for cdn.cs50.net and see.stanford.edu.
type fakeCourseFiles struct {
	mu      sync.Mutex
	bodies  map[string][]byte
	fetched []string
}

func (f *fakeCourseFiles) Fetch(ctx context.Context, rawURL string, w io.Writer, max int64) error {
	f.mu.Lock()
	f.fetched = append(f.fetched, rawURL)
	body, ok := f.bodies[rawURL]
	f.mu.Unlock()
	if !ok {
		return errors.New("no such file")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeCourseFiles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fetched)
}

func newCourseFakes(h *Handler) (*fakeCourseFiles, *fakeArchive) {
	files := &fakeCourseFiles{bodies: map[string][]byte{}}
	yale := &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{}}
	h.courseFileSrc, h.yaleSrc = files, yale
	return files, yale
}

// withCourseLists replaces the fixed lists for one test.
func withCourseLists(t *testing.T, sources []opencourses.Source) {
	t.Helper()
	old := opencourses.Sources
	opencourses.Sources = sources
	t.Cleanup(func() { opencourses.Sources = old })
}

// The three fixed lists render from the binary: every course's card, the
// source row, and each course's page, with nothing fetched from anywhere.
func TestCollegeCoursesListsRenderWithoutContactingAnyone(t *testing.T) {
	h, o, p, _ := newFreeShowsHandler(t, true)
	files, yale := newCourseFakes(h)
	for _, s := range opencourses.Sources {
		code, body := getPage(t, h, "/tv/free?src="+s.Key)
		if code != 200 {
			t.Fatalf("%s: %d", s.Key, code)
		}
		if !strings.Contains(body, `aria-label="Course source"`) || !strings.Contains(body, `<a class="subtab active" href="/tv/free?src=`+s.Key+`"`) {
			t.Errorf("%s: the source row is missing or doesn't mark it", s.Key)
		}
		if !strings.Contains(body, `<a class="subtab active" href="/tv/free?src=ocw"`) {
			t.Errorf("%s: College courses isn't the active Free Resources tab", s.Key)
		}
		if strings.Contains(body, `class="free-search"`) {
			t.Errorf("%s: a fixed list shows a search box", s.Key)
		}
		for _, c := range s.Courses {
			if !strings.Contains(body, `href="`+html.EscapeString(courseHref(s.Key, c.Key))+`"`) {
				t.Errorf("%s: no card for %s", s.Key, c.Key)
			}
		}
		c := s.Courses[0]
		code, body = getPage(t, h, courseHref(s.Key, c.Key))
		if code != 200 || !strings.Contains(body, strconv.Itoa(len(c.Lectures))+" lectures") || !strings.Contains(body, `name="src" value="`+s.Key+`"`) {
			t.Fatalf("%s/%s page %d: %s", s.Key, c.Key, code, body)
		}
		if strings.Contains(body, "captions for") != (s.Key == "cs50") {
			t.Errorf("%s/%s: captions line wrong", s.Key, c.Key)
		}
		if !strings.Contains(body, html.EscapeString(c.Title)) || !strings.Contains(body, s.Name) {
			t.Errorf("%s/%s: title or source missing", s.Key, c.Key)
		}
	}
	if len(o.searches)+len(p.searches)+files.count()+yale.downloadCount() != 0 {
		t.Fatal("a fixed list's page contacted someone")
	}
	// MIT's tab carries the same row and still searches the archive.
	if _, body := getPage(t, h, "/tv/free?src=ocw"); !strings.Contains(body, `<a class="subtab active" href="/tv/free?src=ocw"`) || !strings.Contains(body, `href="/tv/free?src=cs50"`) || len(o.searches) != 1 {
		t.Fatal("MIT's tab lost its search or the source row")
	}
	// Prelinger is its own Free Resources tab, without the course row.
	if _, body := getPage(t, h, "/tv/free?src=prelinger"); strings.Contains(body, `aria-label="Course source"`) {
		t.Fatal("the films tab shows the course row")
	}
}

func sha1Of(b []byte) string {
	s := sha1.Sum(b)
	return hex.EncodeToString(s[:])
}

func TestCatalogCourseAddLandsEachSourcesLectures(t *testing.T) {
	h, _, _, root := newFreeShowsHandler(t, true)
	files, yale := newCourseFakes(h)
	h.freeArtSrc.(*fakeCovers).bodies["TestYaleItem"] = posterPNG
	l0, l1 := clip(t, "cs50-0"), clip(t, "cs50-1")
	y1, y3 := clip(t, "yale-1"), clip(t, "yale-3")
	const cdn = "https://" + opencourses.CS50Host + "/test/lectures/"
	files.bodies[cdn+"0/lecture0-720p.mp4"] = l0
	files.bodies[cdn+"0/lang/en/lecture0.srt"] = []byte("1\n00:00:00,200 --> 00:00:01,500\nThis is CS50.\n")
	files.bodies[cdn+"1/lecture1-720p.mp4"] = l1
	yale.bodies["TestYaleItem/a.mp4"] = y1
	yale.bodies["TestYaleItem/c.mp4"] = y3
	withCourseLists(t, []opencourses.Source{
		{Key: "yale", Name: "Open Yale Courses", Folder: "Open Yale Courses", Licence: "CC", Site: "https://oyc.yale.edu/", Courses: []opencourses.Course{{
			Key: "y-1", Title: "Yale TEST 1: Testing", Page: "https://oyc.yale.edu/x", ArchiveID: "TestYaleItem",
			Lectures: []opencourses.Lecture{
				{N: 1, Title: "One", File: "a.mp4", Size: int64(len(y1)), SHA1: sha1Of(y1)},
				// Lecture 2 isn't on the archive: lecture 3 keeps its number.
				{N: 3, Title: "Three", File: "c.mp4", Size: int64(len(y3)), SHA1: sha1Of(y3)},
			},
		}}},
		{Key: "cs50", Name: "Harvard CS50", Folder: "Harvard CS50", Licence: "CC", Site: "https://cs50.harvard.edu/", Courses: []opencourses.Course{{
			Key: "t", Title: "CS50's Test Course", Page: "https://cs50.harvard.edu/t/",
			Lectures: []opencourses.Lecture{
				{N: 1, Title: "Week 0: Scratch", URL: cdn + "0/lecture0-720p.mp4", Captions: cdn + "0/lang/en/lecture0.srt", Size: int64(len(l0))},
				{N: 2, Title: "Week 1: C", URL: cdn + "1/lecture1-720p.mp4", Size: int64(len(l1))},
			},
		}}},
	})

	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"src": {"cs50"}, "id": {"t"}}); code != 200 || !res.OK || res.Href != courseHref("cs50", "t") {
		t.Fatalf("cs50 add %d %+v", code, res)
	}
	if a := waitCourse(t, h, courseStateKey("cs50", "t")); a.Err != "" || a.Done != 2 {
		t.Fatalf("cs50 add ended %+v", a)
	}
	sid := h.localShowNamed(context.Background(), "CS50's Test Course")
	if got := strings.Join(episodes(t, h, sid), " | "); got != "01 - Week 0 Scratch.mp4@1 | 02 - Week 1 C.mp4@2" && got != "01 - Week 0: Scratch.mp4@1 | 02 - Week 1: C.mp4@2" {
		t.Fatalf("cs50 episodes %q", got)
	}
	dir := filepath.Join(root, "College Courses", "Harvard CS50", "CS50's Test Course")
	names, _ := filepath.Glob(filepath.Join(dir, "*.mp4"))
	if len(names) != 2 {
		t.Fatalf("cs50 folder holds %v", names)
	}
	pr, err := video.Probe(context.Background(), names[0])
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
		t.Fatalf("CS50's captions didn't ride in: %d subtitle tracks", subs)
	}
	if b, _ := os.ReadFile(names[1]); string(b) != string(l1) {
		t.Fatal("lecture 2 isn't CS50's bytes")
	}
	if _, body := getPage(t, h, "/tv/free/course/status?src=cs50&id=t"); !strings.Contains(body, `"pending":false`) {
		t.Fatalf("status %s", body)
	}

	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"src": {"yale"}, "id": {"y-1"}}); code != 200 || !res.OK {
		t.Fatalf("yale add %d %+v", code, res)
	}
	if a := waitCourse(t, h, courseStateKey("yale", "y-1")); a.Err != "" || a.Done != 2 {
		t.Fatalf("yale add ended %+v", a)
	}
	ydir := filepath.Join(root, "College Courses", "Open Yale Courses", "Yale TEST 1 Testing")
	if _, err := os.Stat(ydir); err != nil {
		ydir = filepath.Join(root, "College Courses", "Open Yale Courses", "Yale TEST 1: Testing")
	}
	for name, want := range map[string][]byte{"01 - One.mp4": y1, "03 - Three.mp4": y3} {
		if b, err := os.ReadFile(filepath.Join(ydir, name)); err != nil || string(b) != string(want) {
			t.Fatalf("yale %s: %v", name, err)
		}
	}
	if yale.downloadCount() != 2 {
		t.Fatalf("yale downloads %v", yale.downloads)
	}
	// Yale's course is an archive item, so its show gets the item's picture;
	// CS50's isn't, so its show stays on the placeholder and nothing is asked.
	if got := posterPath(t, h, h.localShowNamed(context.Background(), "Yale TEST 1: Testing")); got == "" {
		t.Fatal("the Yale course's show has no poster")
	}
	if got := posterPath(t, h, sid); got != "" {
		t.Fatalf("the CS50 course's show has a poster %q", got)
	}
	if got := h.freeArtSrc.(*fakeCovers).asked(); got != "TestYaleItem" {
		t.Fatalf("pictures asked for: %q", got)
	}
}

// A Yale lecture is held to the SHA-1 the list pinned, whatever the archive
// now serves; a key from another list, or none of them, fetches nothing.
func TestCatalogCourseAddRefusesWhatTheListDoesntName(t *testing.T) {
	h, _, _, _ := newFreeShowsHandler(t, true)
	files, yale := newCourseFakes(h)
	good := clip(t, "pinned")
	served := append([]byte{}, good...)
	served[len(served)-1] ^= 0xff
	yale.bodies["TestYaleItem/a.mp4"] = served
	withCourseLists(t, []opencourses.Source{
		{Key: "yale", Name: "Open Yale Courses", Folder: "Open Yale Courses", Courses: []opencourses.Course{{
			Key: "y-1", Title: "Yale TEST 1: Testing", ArchiveID: "TestYaleItem",
			Lectures: []opencourses.Lecture{{N: 1, Title: "One", File: "a.mp4", Size: int64(len(good)), SHA1: sha1Of(good)}},
		}}},
		{Key: "cs50", Name: "Harvard CS50", Folder: "Harvard CS50", Courses: []opencourses.Course{{
			Key: "t", Title: "CS50's Test Course",
			Lectures: []opencourses.Lecture{{N: 1, Title: "Week 0", URL: "https://" + opencourses.CS50Host + "/t.mp4", Size: 1}},
		}}},
	})
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"src": {"yale"}, "id": {"y-1"}}); code != 200 || !res.OK {
		t.Fatalf("add %d %+v", code, res)
	}
	if a := waitCourse(t, h, courseStateKey("yale", "y-1")); a.Failed != 1 || !strings.Contains(a.Err, "doesn't match") {
		t.Fatalf("a lecture off its pin ended %+v", a)
	}
	n := yale.downloadCount()
	for _, form := range []url.Values{
		{"src": {"yale"}, "id": {"t"}},
		{"src": {"cs50"}, "id": {"y-1"}},
		{"src": {"cs50"}, "id": {"nope"}},
	} {
		if code, res := postFreeShows(t, h, "/tv/free/course/add", form); code != http.StatusNotFound || res.OK {
			t.Errorf("%v answered %d %+v", form, code, res)
		}
		if code, _ := getPage(t, h, "/tv/free/course?"+form.Encode()); code != http.StatusNotFound {
			t.Errorf("page %v answered %d", form, code)
		}
	}
	if yale.downloadCount() != n || files.count() != 0 {
		t.Fatal("a course no list names was fetched")
	}
}
