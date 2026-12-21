package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hespera/internal/config"
	"hespera/internal/museums"
)

// fakeArt stands in for the two museums: no test makes a live request.
type fakeArt struct {
	mu       sync.Mutex
	works    []museums.Work
	searches []string // "<source>:<q>:<page>"
	queries  []museums.Query
	images   int
	previews int
	// previewWidth is the width the last Preview was asked for.
	previewWidth int
	picture      []byte
}

func (f *fakeArt) Search(ctx context.Context, source string, q museums.Query, page int) ([]museums.Work, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, source+":"+q.Text+":"+strconv.Itoa(page))
	f.queries = append(f.queries, q)
	var out []museums.Work
	for _, w := range f.works {
		if w.Source == source {
			out = append(out, w)
		}
	}
	return out, len(out), nil
}

func (f *fakeArt) Lookup(ctx context.Context, source, id string) (museums.Work, bool, error) {
	for _, w := range f.works {
		if w.Source == source && w.ID == id {
			return w, true, nil
		}
	}
	return museums.Work{}, false, nil
}

func (f *fakeArt) Image(ctx context.Context, w museums.Work, out io.Writer, max int64) error {
	f.mu.Lock()
	f.images++
	f.mu.Unlock()
	if int64(len(f.picture)) > max {
		return museums.ErrTooLarge
	}
	_, err := out.Write(f.picture)
	return err
}

func (f *fakeArt) Preview(ctx context.Context, imageID string, width int, out io.Writer, max int64) error {
	f.mu.Lock()
	f.previews++
	f.previewWidth = width
	f.mu.Unlock()
	if imageID == "00000000-0000-0000-0000-000000000000" {
		return errors.New("no such picture")
	}
	_, err := out.Write(f.picture)
	return err
}

// jpegBytes starts as a JPEG does (http.DetectContentType's signature).
var jpegBytes = append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), make([]byte, 600)...)

func newArtHandler(t *testing.T, withLibrary bool) (*Handler, *fakeArt) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	fake := &fakeArt{picture: jpegBytes, works: []museums.Work{
		{Source: museums.AIC, ID: "28560", Title: "The Bedroom", Artist: "Vincent van Gogh", Date: "1889", ImageID: "6644829f-f292-c5c4-a73c-0356a6fdbf0d"},
		{Source: museums.Met, ID: "10065", Title: "Repose", Artist: "John White Alexander", Date: "1895",
			ImageURL: "https://images.metmuseum.org/CRDImages/ad/original/DT1551.jpg", PreviewURL: "https://images.metmuseum.org/CRDImages/ad/web-large/DT1551.jpg"},
	}}
	h.artSrc = fake
	if withLibrary {
		if _, err := h.ensureOpenLibrary(context.Background(), "art", "home_media"); err != nil {
			t.Fatal(err)
		}
	}
	return h, fake
}

func TestMuseumArtSetupContactsNothingUntilPressed(t *testing.T) {
	h, fake := newArtHandler(t, false)
	code, body := getPage(t, h, "/photos/art?src=met")
	if code != http.StatusOK || !strings.Contains(body, `action="/photos/art/setup"`) || !strings.Contains(body, filepath.Join(openMediaDir, "Museum Art")) {
		t.Fatalf("setup page %d", code)
	}
	// The card pictures go through Hespera too: none before the press.
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/photos/art/preview/6644829f-f292-c5c4-a73c-0356a6fdbf0d", nil))
	if rec.Code != http.StatusNotFound || len(fake.searches) != 0 || fake.previews != 0 {
		t.Fatalf("before Set up: preview %d, %d searches, %d previews", rec.Code, len(fake.searches), fake.previews)
	}
	rec = postForm(t, h.Router(), "/photos/art/setup", map[string][]string{"src": {"met"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/photos/art?src=met" {
		t.Fatalf("setup = %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	lib, ok, err := h.findOpenLibrary(context.Background(), "art", "home_media")
	if err != nil || !ok || lib.Root != filepath.Join(h.cfg.MediaRoot, openMediaDir, "Museum Art") {
		t.Fatalf("museum art library = %+v %v %v", lib, ok, err)
	}
	if len(fake.searches) != 0 {
		t.Fatal("Set up searched a museum")
	}
}

func TestMuseumArtPageListsWorksWithTheirCredit(t *testing.T) {
	h, fake := newArtHandler(t, true)
	_, body := getPage(t, h, "/photos/art")
	for _, want := range []string{
		`data-free-card="aic-28560"`,
		`src="/photos/art/preview/6644829f-f292-c5c4-a73c-0356a6fdbf0d"`,
		"Vincent van Gogh. The Bedroom, 1889. The Art Institute of Chicago.",
		`action="/photos/art/add"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("AIC page lacks %s", want)
		}
	}
	if strings.Contains(body, "met-10065") {
		t.Error("the AIC tab lists a Met work")
	}
	_, body = getPage(t, h, "/photos/art?src=met&q=repose")
	for _, want := range []string{`data-free-card="met-10065"`, `src="https://images.metmuseum.org/CRDImages/ad/web-large/DT1551.jpg"`, `referrerpolicy="no-referrer"`,
		"John White Alexander. Repose, 1895. The Metropolitan Museum of Art."} {
		if !strings.Contains(body, want) {
			t.Errorf("Met page lacks %s", want)
		}
	}
	if got := strings.Join(fake.searches, " "); got != "aic::1 met:repose:1" {
		t.Fatalf("searches = %q", got)
	}
}

func TestMuseumArtAddSavesThePictureInOpenMedia(t *testing.T) {
	h, fake := newArtHandler(t, false)
	code, res := postJSONAdd(t, h, context.Background(), "/photos/art/add", "aic-28560")
	if code != http.StatusOK || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/photos/view?id=") {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Museum Art", "Art Institute of Chicago", "Vincent van Gogh - The Bedroom (1889) [aic-28560].jpg")
	if b, err := os.ReadFile(dst); err != nil || string(b) != string(jpegBytes) {
		t.Fatalf("picture not at %s: %v", dst, err)
	}
	waitForJobTerminal(t, h.db, "photo_scan")
	// Again: present, nothing downloaded.
	code, res = postJSONAdd(t, h, context.Background(), "/photos/art/add", "aic-28560")
	if code != http.StatusOK || res.State != "present" || fake.images != 1 {
		t.Fatalf("re-add = %d %+v, %d downloads", code, res, fake.images)
	}
	// The viewer climbs to Museum art and shows the museum's credit line.
	_, body := getPage(t, h, res.Href)
	for _, want := range []string{"Vincent van Gogh. The Bedroom, 1889. The Art Institute of Chicago.", `href="/free/art?tab=added"`, "Back to Museum art"} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer lacks %s", want)
		}
	}
	// And the page's card says it's in.
	_, body = getPage(t, h, "/photos/art")
	if !strings.Contains(body, `href="`+res.Href+`"`) {
		t.Error("the page doesn't link the added work")
	}
}

func TestMuseumArtAddRefusesWhatItShouldNotTake(t *testing.T) {
	h, fake := newArtHandler(t, true)
	for _, key := range []string{"aic-1", "met-99", "aic-../x", "flickr-5", ""} {
		if code, _ := postJSONAdd(t, h, context.Background(), "/photos/art/add", key); code != http.StatusNotFound {
			t.Errorf("add %q = %d, want 404", key, code)
		}
	}
	fake.picture = []byte("<html>not a picture</html>")
	if code, res := postJSONAdd(t, h, context.Background(), "/photos/art/add", "met-10065"); code != http.StatusBadGateway || res.OK {
		t.Fatalf("a non-JPEG answer: %d %+v", code, res)
	}
	dir := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Museum Art", "The Met")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		t.Errorf("a refused picture left %s", e.Name())
	}
}

// Free Resources's rule for photos: Museum art is listed on /free/art and never
// among the household's own photos, and the viewer's prev/next stay inside
// whichever the photo belongs to.
func TestMuseumArtIsNeverAmongTheHouseholdsPhotos(t *testing.T) {
	h, _ := newArtHandler(t, true)
	ctx := context.Background()
	art, _, _ := h.findOpenLibrary(ctx, "art", "home_media")
	own := filepath.Join(h.cfg.MediaRoot, "Photos")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := h.db.Exec("INSERT INTO libraries (name, type, root_path) VALUES ('Photos', 'home_media', ?)", own)
	if err != nil {
		t.Fatal(err)
	}
	ownID, _ := res.LastInsertId()
	ins := func(lib int64, path, taken string) int64 {
		r, err := h.db.Exec("INSERT INTO photos (library_id, abs_path, kind, container, taken_at, dir_rel) VALUES (?, ?, 'photo', 'jpg', ?, '.')", lib, path, taken)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	fam1 := ins(ownID, filepath.Join(own, "IMG_1.jpg"), "2019-07-04 12:00:00")
	painting := ins(art.ID, filepath.Join(art.Root, "Repose [met-10065].jpg"), "2026-12-09 10:00:00")
	fam2 := ins(ownID, filepath.Join(own, "IMG_2.jpg"), "2026-12-09 11:00:00")

	_, body := getPage(t, h, "/photos")
	if strings.Contains(body, "Repose") || !strings.Contains(body, "IMG_1") {
		t.Fatal("Home Media lists Museum art, or not the household's photos")
	}
	if strings.Contains(body, `<option value="2026"`) && !strings.Contains(body, "IMG_2") {
		t.Fatal("year filter")
	}
	_, body = getPage(t, h, "/free/art?tab=added")
	if !strings.Contains(body, "Repose") || strings.Contains(body, "IMG_1") {
		t.Fatal("/free/art lists the household's photos, or not the art")
	}
	_, body = getPage(t, h, "/free/art")
	if !strings.Contains(body, "Recently Added") || !strings.Contains(body, "Repose") {
		t.Fatal("/free/art's Recent tab lacks the art")
	}
	// fam2 is newest; with the painting between them by date, the household's
	// viewer must step fam2 → fam1, never through the painting.
	_, body = getPage(t, h, "/photos/view?id="+strconv.FormatInt(fam2, 10))
	if !strings.Contains(body, `data-next="/photos/view?id=`+strconv.FormatInt(fam1, 10)+`"`) {
		t.Fatalf("household viewer's next isn't IMG_1 (painting is %d)", painting)
	}
	_, body = getPage(t, h, "/photos/view?id="+strconv.FormatInt(painting, 10))
	if strings.Contains(body, `data-next="/photos/view`) || strings.Contains(body, `data-prev="/photos/view`) {
		t.Fatal("the painting's viewer steps into the household's photos")
	}
}

func TestMuseumArtPreviewServesOnlyAICPictures(t *testing.T) {
	h, fake := newArtHandler(t, true)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	rec := get("/photos/art/preview/6644829f-f292-c5c4-a73c-0356a6fdbf0d")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("preview = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, p := range []string{"/photos/art/preview/x", "/photos/art/preview/..%2F..%2Fetc", "/photos/art/preview/6644829F-F292-C5C4-A73C-0356A6FDBF0D"} {
		if rec := get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
	n := fake.previews
	fake.picture = []byte("<html>")
	if rec := get("/photos/art/preview/6644829f-f292-c5c4-a73c-0356a6fdbf0d"); rec.Code != http.StatusBadGateway {
		t.Fatalf("a non-picture answer = %d, want 502", rec.Code)
	}
	if fake.previews != n+1 {
		t.Fatal("preview not fetched")
	}
}

func TestMuseumArtAddAllCountsWhatIsLeftAndQueuesOneScan(t *testing.T) {
	h, fake := newArtHandler(t, true)
	fake.works = append(fake.works,
		museums.Work{Source: museums.AIC, ID: "27992", Title: "A Sunday on La Grande Jatte", Artist: "Georges Seurat", Date: "1884", ImageID: "2d484387-2509-5e8e-2c43-22f9981972eb"},
		museums.Work{Source: museums.AIC, ID: "111628", Title: "Nighthawks", Artist: "Edward Hopper", Date: "1942", ImageID: "831a05de-d3f6-f4fa-a460-23008dd58dda"},
	)
	_, body := getPage(t, h, "/photos/art")
	if !strings.Contains(body, "data-free-add-all") || !strings.Contains(body, "Add all 3") {
		t.Fatal("a page of three new works has no Add all 3")
	}
	_, body = getPage(t, h, "/photos/art?view=list")
	if !strings.Contains(body, "Add all 3") {
		t.Fatal("the list view has no Add all")
	}
	// The Met tab holds one work: nothing to add "all" of.
	if _, body = getPage(t, h, "/photos/art?src=met"); strings.Contains(body, "data-free-add-all") {
		t.Fatal("Add all for a single work")
	}

	// A scan already waiting for the library takes the new pictures too:
	// adding works queues no more of them.
	art, _, _ := h.findOpenLibrary(context.Background(), "art", "home_media")
	if _, err := h.db.Exec("INSERT INTO scan_jobs (library_id, job_type, status) VALUES (?, 'photo_scan', 'queued')", art.ID); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"aic-28560", "aic-27992"} {
		if code, res := postJSONAdd(t, h, context.Background(), "/photos/art/add", k); code != http.StatusOK || !res.OK {
			t.Fatalf("add %s = %d %+v", k, code, res)
		}
	}
	var scans int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='photo_scan' AND library_id=?", art.ID).Scan(&scans)
	if scans != 1 {
		t.Fatalf("%d photo scans for two adds behind a waiting one, want 1", scans)
	}
	// One left: no Add all.
	if _, body = getPage(t, h, "/photos/art"); strings.Contains(body, "data-free-add-all") {
		t.Fatal("Add all offered for the one work left")
	}
	// A scan that has already run (or is running) may have walked past the
	// new file, so it doesn't stand in for one: the last add queues its own.
	if _, err := h.db.Exec("UPDATE scan_jobs SET status='done' WHERE job_type='photo_scan' AND library_id=?", art.ID); err != nil {
		t.Fatal(err)
	}
	if code, res := postJSONAdd(t, h, context.Background(), "/photos/art/add", "aic-111628"); code != http.StatusOK || !res.OK {
		t.Fatalf("add = %d %+v", code, res)
	}
	_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='photo_scan' AND library_id=?", art.ID).Scan(&scans)
	if scans != 2 {
		t.Fatalf("%d photo scans after an add with none waiting, want 2", scans)
	}
}

// A picture narrower than a preview: the card asks for its own width, which
// the preview route passes on (the museum refuses to enlarge one).
func TestMuseumArtNarrowPictureCardAsksForItsOwnWidth(t *testing.T) {
	h, fake := newArtHandler(t, true)
	fake.works = []museums.Work{
		{Source: museums.AIC, ID: "11144", Title: "Narrow", Artist: "A", ImageID: "516d9e71-6e59-1e6d-2db0-f29f3b40dd6c", Width: 398},
		{Source: museums.AIC, ID: "28", Title: "Wide", Artist: "B", ImageID: "72cc9b54-7549-dda8-9720-51c36e67ba3b", Width: 3000},
	}
	_, body := getPage(t, h, "/photos/art")
	if !strings.Contains(body, `src="/photos/art/preview/516d9e71-6e59-1e6d-2db0-f29f3b40dd6c?w=398"`) ||
		!strings.Contains(body, `src="/photos/art/preview/72cc9b54-7549-dda8-9720-51c36e67ba3b"`) {
		t.Fatal("card picture URLs don't carry a narrow picture's width (and only its)")
	}
	if code, _ := getPage(t, h, "/photos/art/preview/516d9e71-6e59-1e6d-2db0-f29f3b40dd6c?w=398"); code != http.StatusOK || fake.previewWidth != 398 {
		t.Fatalf("preview = %d, asked the museum for width %d, want 398", code, fake.previewWidth)
	}
}

func TestMuseumArtMoreOptionsReachTheMuseumAndStayOnThePage(t *testing.T) {
	h, fake := newArtHandler(t, true)
	_, body := getPage(t, h, "/photos/art?q=water+lilies&in=title&type=paintings&from=1900&to=1880&order=oldest&view=list")
	want := museums.Query{Text: "water lilies", In: "title", Type: "paintings", From: 1880, To: 1900, Order: "oldest"}
	if got := fake.queries[len(fake.queries)-1]; got != want {
		t.Fatalf("searched %+v, want %+v", got, want)
	}
	for _, s := range []string{
		`<details class="art-more" open>`,
		`<option value="title" selected>Title</option>`,
		`<option value="paintings" selected>Paintings</option>`,
		`name="from" class="input art-year" min="-8000" max="2100" step="1" placeholder="year" value="1880"`,
		`<option value="oldest" selected>Oldest first</option>`,
		"“water lilies” · in the title · Paintings · made 1880 to 1900 · oldest first",
		// Each Add comes back to the same search.
		`name="back" value="/photos/art?from=1880&amp;in=title&amp;order=oldest&amp;q=water&#43;lilies&amp;to=1900&amp;type=paintings"`,
	} {
		if !strings.Contains(body, s) {
			t.Errorf("page lacks %s", s)
		}
	}

	// Filters alone are a search; a word under freeMinQuery isn't sent; the
	// Met has no order, and its tab says so instead of offering one.
	_, body = getPage(t, h, "/photos/art?src=met&q=a&type=prints&to=-500&order=newest")
	want = museums.Query{Type: "prints", To: -500}
	if got := fake.queries[len(fake.queries)-1]; got != want {
		t.Fatalf("Met searched %+v, want %+v", got, want)
	}
	if strings.Contains(body, `name="order"`) || !strings.Contains(body, "Prints · made by 500 BCE") || !strings.Contains(body, `href="/photos/art?src=met">Clear`) {
		t.Fatal("Met tab: an order offered, or the label/Clear wrong")
	}

	// Browsing: nothing chosen, the panel closed, garbage ignored.
	_, body = getPage(t, h, "/photos/art?in=museum&type=spoons&from=soon")
	if got := fake.queries[len(fake.queries)-1]; got != (museums.Query{}) {
		t.Fatalf("garbage searched %+v, want browsing", got)
	}
	if !strings.Contains(body, `<details class="art-more">`) {
		t.Fatal("the panel is open with nothing chosen")
	}
}
