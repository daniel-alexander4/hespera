package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/thumbgc"
	"hespera/internal/tmdb"
)

// posterPNG and posterJPEG sniff as their types; nothing reads further.
var (
	posterPNG  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR a test poster")
	posterJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00 a test poster")
)

// fakeCovers is archive.org's item pictures: bodies by item id, err for
// every request when set.
type fakeCovers struct {
	mu     sync.Mutex
	bodies map[string][]byte
	err    error
	ids    []string
}

func (f *fakeCovers) Cover(ctx context.Context, id string, w io.Writer, max int64) error {
	f.mu.Lock()
	f.ids = append(f.ids, id)
	body, ok := f.bodies[id]
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the Internet Archive has no such file")
	}
	_, werr := w.Write(body)
	return werr
}

// asked is every item id a picture was asked for, in order.
func (f *fakeCovers) asked() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.ids, ",")
}

// posterPath is a show's stored poster path, "" for none.
func posterPath(t *testing.T, h *Handler, seriesID string) string {
	t.Helper()
	var p string
	_ = h.db.QueryRow(`SELECT art_path FROM tv_series_art WHERE art_type='series_poster' AND tmdb_series_id=?`, seriesID).Scan(&p)
	return p
}

func getArt(t *testing.T, h *Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// A course added from Free shows keeps the archive item's picture as its
// show's poster: stored under thumbs/tv, served for the local id, kept by the
// orphan sweep, and never fetched again.
func TestCourseAddSavesTheItemsPictureAsThePoster(t *testing.T) {
	h, o, _, _ := newFreeShowsHandler(t, true)
	threeLectures(t, o)
	covers := h.freeArtSrc.(*fakeCovers)
	covers.bodies[course1806] = posterPNG
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
		t.Fatalf("add %d %+v", code, res)
	}
	if a := waitCourse(t, h, courseStateKey("ocw", course1806)); a.Err != "" || a.Done != 3 {
		t.Fatalf("add ended %+v", a)
	}
	sid := h.localShowNamed(context.Background(), "MIT 18.06 Linear Algebra, Spring 2005")
	thumbs := filepath.Join(h.cfg.DataDir, "thumbs", "tv")
	p := posterPath(t, h, sid)
	if p != filepath.Join(thumbs, sid+"_poster.png") {
		t.Fatalf("poster path %q", p)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != string(posterPNG) {
		t.Fatalf("poster file: %v", err)
	}
	if covers.asked() != course1806 {
		t.Fatalf("pictures asked for: %q", covers.asked())
	}
	for _, path := range []string{"/art/tv/poster/" + sid, "/art/tv/season/" + sid + "/1"} {
		rec := getArt(t, h, path)
		if rec.Code != 200 || rec.Body.String() != string(posterPNG) || rec.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("%s: %d %q %q", path, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Location"))
		}
	}
	// The TV match's sweep, with no grace, keeps the poster and takes an
	// orphan beside it.
	orphan := filepath.Join(thumbs, "show_999_poster.jpg")
	if err := os.WriteFile(orphan, posterJPEG, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := thumbgc.Sweep(context.Background(), h.db, thumbs, 0, tmdb.TVThumbRefs...); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("the sweep didn't run: the orphan survived")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the sweep took the poster: %v", err)
	}
	// Adding again asks for nothing and leaves the poster as it was.
	covers.bodies[course1806] = posterJPEG
	if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
		t.Fatalf("re-add %d %+v", code, res)
	}
	waitCourse(t, h, courseStateKey("ocw", course1806))
	if covers.asked() != course1806 || posterPath(t, h, sid) != p {
		t.Fatalf("re-add asked %q, poster %q", covers.asked(), posterPath(t, h, sid))
	}
	if b, _ := os.ReadFile(p); string(b) != string(posterPNG) {
		t.Fatal("re-add rewrote the poster")
	}
}

// A picture that fails, or isn't an image, costs only the poster; and a poster
// already in place (here a user's) is never fetched over.
func TestCoursePosterFailureStillAddsTheCourse(t *testing.T) {
	for name, set := range map[string]func(*fakeCovers){
		"error":     func(f *fakeCovers) { f.err = errors.New("the Internet Archive answered 503") },
		"not image": func(f *fakeCovers) { f.bodies[course1806] = []byte("<html>not a picture</html>") },
	} {
		t.Run(name, func(t *testing.T) {
			h, o, _, _ := newFreeShowsHandler(t, true)
			threeLectures(t, o)
			covers := h.freeArtSrc.(*fakeCovers)
			set(covers)
			if code, res := postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}}); code != 200 || !res.OK {
				t.Fatalf("add %d %+v", code, res)
			}
			if a := waitCourse(t, h, courseStateKey("ocw", course1806)); a.Err != "" || a.Done != 3 || a.Failed != 0 {
				t.Fatalf("add ended %+v", a)
			}
			sid := h.localShowNamed(context.Background(), "MIT 18.06 Linear Algebra, Spring 2005")
			if len(episodes(t, h, sid)) != 3 {
				t.Fatal("the course didn't land")
			}
			if p := posterPath(t, h, sid); p != "" {
				t.Fatalf("a poster was stored: %q", p)
			}
			if left, _ := filepath.Glob(filepath.Join(h.cfg.DataDir, "thumbs", "tv", "*")); len(left) != 0 {
				t.Fatalf("files left in thumbs/tv: %v", left)
			}
			if rec := getArt(t, h, "/art/tv/poster/"+sid); rec.Code != http.StatusFound || !strings.HasSuffix(rec.Header().Get("Location"), tvPosterPlaceholder) {
				t.Fatalf("poster without art: %d %q", rec.Code, rec.Header().Get("Location"))
			}
			// The user puts up a poster; a later add finds it and asks for nothing.
			mine := filepath.Join(h.cfg.DataDir, "thumbs", "tv", "mine.jpg")
			if _, err := recordLocalPoster(context.Background(), h.db, sid, mine); err != nil {
				t.Fatal(err)
			}
			covers.err, covers.bodies[course1806] = nil, posterPNG
			n := covers.asked()
			postFreeShows(t, h, "/tv/free/course/add", url.Values{"id": {course1806}})
			waitCourse(t, h, courseStateKey("ocw", course1806))
			if covers.asked() != n || posterPath(t, h, sid) != mine {
				t.Fatalf("asked %q, poster %q", covers.asked(), posterPath(t, h, sid))
			}
		})
	}
}

// Every Prelinger film joins one show, whose poster is the collection's own
// picture, fetched once.
func TestFilmAddGivesThePrelingerShowTheCollectionsPicture(t *testing.T) {
	h, _, p, _ := newFreeShowsHandler(t, true)
	for _, f := range p.films {
		p.put(f.ID, iarchive.File{Name: f.ID + ".mp4", Format: "h.264", Source: "derivative"}, clip(t, f.ID))
	}
	covers := h.freeArtSrc.(*fakeCovers)
	covers.bodies["prelinger"] = posterJPEG
	for _, id := range []string{"HealthYo1953", "Doctorin1946"} {
		if code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {id}}); code != 200 || !res.OK {
			t.Fatalf("add %s %d %+v", id, code, res)
		}
	}
	sid := h.localShowNamed(context.Background(), "Prelinger Archives")
	if covers.asked() != "prelinger" {
		t.Fatalf("pictures asked for: %q", covers.asked())
	}
	if rec := getArt(t, h, "/art/tv/poster/"+sid); rec.Code != 200 || rec.Body.String() != string(posterJPEG) {
		t.Fatalf("poster %d", rec.Code)
	}
}

// The stored path is only ever filled, never replaced.
func TestRecordLocalPosterNeverReplacesAStoredPoster(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if ok, err := recordLocalPoster(ctx, db, "local-1", "/a.png"); err != nil || !ok {
		t.Fatalf("first record %v %v", ok, err)
	}
	if ok, err := recordLocalPoster(ctx, db, "local-1", "/b.png"); err != nil || ok {
		t.Fatalf("second record %v %v", ok, err)
	}
	var p string
	if err := db.QueryRow(`SELECT art_path FROM tv_series_art WHERE tmdb_series_id='local-1'`).Scan(&p); err != nil || p != "/a.png" {
		t.Fatalf("stored %q %v", p, err)
	}
	// An empty row is filled.
	if _, err := db.Exec(`UPDATE tv_series_art SET art_path='' WHERE tmdb_series_id='local-1'`); err != nil {
		t.Fatal(err)
	}
	if ok, err := recordLocalPoster(ctx, db, "local-1", "/c.png"); err != nil || !ok {
		t.Fatalf("fill %v %v", ok, err)
	}
}
