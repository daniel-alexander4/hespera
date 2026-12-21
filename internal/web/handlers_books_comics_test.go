package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/comics"
	"hespera/internal/incoming"
)

func testJPEG() []byte {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
	return buf.Bytes()
}

// testCBZ is a comic: its pages, then whatever else is named.
func testCBZ(names ...string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, _ := zw.Create(n)
		if strings.HasSuffix(n, ".jpg") {
			_, _ = w.Write(testJPEG())
		} else {
			_, _ = w.Write([]byte("text"))
		}
	}
	_ = zw.Close()
	return buf.Bytes()
}

// testCBR is a one-page RAR4 "store" archive (the layout bookscan's tests
// build in full; this is the non-solid case only).
func testCBR() []byte {
	var out bytes.Buffer
	out.Write([]byte("Rar!\x1a\x07\x00"))
	block := func(body []byte) {
		var crc [2]byte
		binary.LittleEndian.PutUint16(crc[:], uint16(crc32.ChecksumIEEE(body)))
		out.Write(crc[:])
		out.Write(body)
	}
	block([]byte{0x73, 0, 0, 13, 0, 0, 0, 0, 0, 0, 0})
	name, data := "page1.jpg", testJPEG()
	h := make([]byte, 30+len(name))
	h[0] = 0x74
	binary.LittleEndian.PutUint16(h[1:], 0x8000)
	binary.LittleEndian.PutUint16(h[3:], uint16(32+len(name)))
	binary.LittleEndian.PutUint32(h[5:], uint32(len(data)))
	binary.LittleEndian.PutUint32(h[9:], uint32(len(data)))
	h[13] = 3
	binary.LittleEndian.PutUint32(h[14:], crc32.ChecksumIEEE(data))
	binary.LittleEndian.PutUint32(h[18:], 0x5A210000)
	h[22], h[23] = 29, 0x30
	binary.LittleEndian.PutUint16(h[24:], uint16(len(name)))
	binary.LittleEndian.PutUint32(h[26:], 0o100644)
	copy(h[30:], name)
	block(h)
	out.Write(data)
	block([]byte{0x7b, 0, 0x40, 7, 0})
	return out.Bytes()
}

func testEpisodeList() []byte {
	return []byte(`[
	 {"name":"ep01_Potion-of-Flight","total_pages":3,"translated_languages":["en","fr"]},
	 {"name":"ep02_Rainbow-potions","total_pages":2,"translated_languages":["en"]},
	 {"name":"ep03_The-secret-ingredients","total_pages":2,"translated_languages":["fr"]}
	]`)
}

// fakeComics stands in for peppercarrot.com and archive.org, counting every
// call so a test can prove nothing was contacted.
type fakeComics struct {
	mu        sync.Mutex
	lists     int
	episodes  []int
	searches  []string
	items     []comics.ArchiveItem
	searchErr error
	cbzErr    error
	cbz       []byte // nil → a two-page CBZ
}

func (f *fakeComics) EpisodeList(ctx context.Context, w io.Writer) error {
	f.mu.Lock()
	f.lists++
	f.mu.Unlock()
	_, err := w.Write(testEpisodeList())
	return err
}

func (f *fakeComics) EpisodeCBZ(ctx context.Context, e comics.Episode, w io.Writer) error {
	f.mu.Lock()
	f.episodes = append(f.episodes, e.Number)
	f.mu.Unlock()
	if f.cbzErr != nil {
		return f.cbzErr
	}
	body := f.cbz
	if body == nil {
		body = testCBZ("000.jpg", "001.jpg", "ComicInfo.xml")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeComics) ArchiveSearch(ctx context.Context, q string, limit int) ([]comics.ArchiveItem, error) {
	f.mu.Lock()
	f.searches = append(f.searches, q)
	f.mu.Unlock()
	return f.items, f.searchErr
}

func (f *fakeComics) calls() (int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists, len(f.episodes), len(f.searches)
}

func newComicsHandler(t *testing.T) (*Handler, *fakeComics) {
	t.Helper()
	h, _ := newTestHandler(t)
	fake := &fakeComics{}
	h.comicsSrc = fake
	t.Cleanup(func() { h.Shutdown() })
	return h, fake
}

// readyComicsHandler loads the episode list. It returns where the Comics
// library will be (Free Resources/Comics): the first add makes it.
func readyComicsHandler(t *testing.T) (*Handler, *fakeComics, string) {
	t.Helper()
	h, fake := newComicsHandler(t)
	root := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Comics")
	if _, err := h.episodes.Replace(testEpisodeList()); err != nil {
		t.Fatal(err)
	}
	return h, fake, root
}

func getComics(t *testing.T, h *Handler, rawQuery string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.booksComics(rec, httptest.NewRequest(http.MethodGet, "/books/comics?"+rawQuery, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/comics?%s = %d: %s", rawQuery, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestComicsSetupContactsNothingUntilPressed(t *testing.T) {
	h, fake := newComicsHandler(t)
	body := getComics(t, h, "q=potion")
	if !strings.Contains(body, `<p id="setup">setup saveto:Free Resources/Comics</p>`) {
		t.Fatalf("first visit should be the setup screen: %s", body)
	}
	if l, e, s := fake.calls(); l+e+s != 0 {
		t.Fatalf("a page view contacted a source: lists=%d episodes=%d searches=%d", l, e, s)
	}
	rec := httptest.NewRecorder()
	h.booksComicsSetup(rec, httptest.NewRequest(http.MethodPost, "/books/comics/setup", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/books/comics" {
		t.Fatalf("setup = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	h.booksComicsSetup(rec, httptest.NewRequest(http.MethodPost, "/books/comics/setup", nil))
	if l, _, _ := fake.calls(); l != 1 {
		t.Fatalf("setup fetched the episode list %d times", l)
	}
	if !h.episodes.Ready() {
		t.Fatal("episode list not saved")
	}
	var libs int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM libraries").Scan(&libs)
	if libs != 0 {
		t.Fatalf("Set up made %d libraries, want none (the first add makes it)", libs)
	}
	body = getComics(t, h, "")
	if strings.Contains(body, `id="setup"`) {
		t.Fatalf("still on setup after Set up: %s", body)
	}
	// English episodes only: ep03 is French-only.
	if !strings.Contains(body, `data-id="1">Potion of Flight|3|add`) || !strings.Contains(body, `data-id="2">`) || strings.Contains(body, `data-id="3"`) {
		t.Fatalf("cards: %s", body)
	}
	if !strings.Contains(body, `id="addall"`) {
		t.Fatal("browsing the series should offer Add all")
	}
	if _, _, s := fake.calls(); s != 0 {
		t.Fatal("browsing without a query searched the Internet Archive")
	}
}

func TestComicsSetupFailureSaysWhy(t *testing.T) {
	h, _ := newComicsHandler(t)
	h.comicsSrc = &failingList{}
	rec := httptest.NewRecorder()
	h.booksComicsSetup(rec, httptest.NewRequest(http.MethodPost, "/books/comics/setup", nil))
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/books/comics?error=") || !strings.Contains(loc, "episode+list") {
		t.Fatalf("failed setup = %s", loc)
	}
}

type failingList struct{ fakeComics }

func (*failingList) EpisodeList(context.Context, io.Writer) error { return errors.New("offline") }

func TestComicsSearchAllFourSources(t *testing.T) {
	h, fake, _ := readyComicsHandler(t)
	fake.items = []comics.ArchiveItem{
		{ID: "TheSpirit1940", Title: "The Spirit", Creator: "Will Eisner", Year: "1940"},
		{ID: "../../etc", Title: "hostile id"},
	}
	body := getComics(t, h, "q=flight")
	if _, _, s := fake.calls(); s != 1 || fake.searches[0] != "flight" {
		t.Fatalf("archive searches: %v", fake.searches)
	}
	if !strings.Contains(body, `<a class="ia" href="https://archive.org/details/TheSpirit1940">The Spirit|Will Eisner|1940</a>`) {
		t.Fatalf("archive row: %s", body)
	}
	if strings.Contains(body, "hostile id") {
		t.Fatal("an item whose identifier isn't one was linked")
	}
	if !strings.Contains(body, `<form id="dcm" action="`+comics.DCMSearchAction+`"><input name="terms" value="flight">`) {
		t.Fatalf("DCM form: %s", body)
	}
	if !strings.Contains(body, `<a id="cbp" href="https://www.google.com/search?q=site%3Acomicbookplus.com`) {
		t.Fatalf("CBP link: %s", body)
	}
	if !strings.Contains(body, `data-id="1">Potion of Flight`) || strings.Contains(body, `data-id="2"`) {
		t.Fatalf("Pepper&Carrot matches: %s", body)
	}
	if strings.Contains(body, `id="addall"`) {
		t.Fatal("Add all is for browsing the series, not a search")
	}
	// The series name matches every episode — still a search, so no Add all.
	if body := getComics(t, h, "q=Pepper"); !strings.Contains(body, `data-id="2"`) || strings.Contains(body, `id="addall"`) {
		t.Fatalf("q=Pepper: %s", body)
	}
	// One letter isn't a search.
	_ = getComics(t, h, "q=p")
	if _, _, s := fake.calls(); s != 2 {
		t.Fatalf("a one-letter query searched: %d", s)
	}
}

func TestComicsArchiveFailureNeverFailsThePage(t *testing.T) {
	h, fake, _ := readyComicsHandler(t)
	fake.searchErr = errors.New("down")
	body := getComics(t, h, "q=spirit")
	if !strings.Contains(body, `<p id="ia-error">The Internet Archive didn&#39;t answer.</p>`) {
		t.Fatalf("archive error: %s", body)
	}
	if !strings.Contains(body, `id="dcm"`) {
		t.Fatal("the other sources should still be offered")
	}
}

func postComicsAdd(t *testing.T, h *Handler, id string) addResult {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/books/comics/add", strings.NewReader(url.Values{"id": {id}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.booksComicsAdd(rec, req)
	var res addResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("add %s: %d %s", id, rec.Code, rec.Body)
	}
	return res
}

func TestComicsAddPacksAnEpisodeIntoTheLibrary(t *testing.T) {
	h, fake, root := readyComicsHandler(t)
	res := postComicsAdd(t, h, "1")
	if !res.OK || res.State != "added" || res.BookID == 0 {
		t.Fatalf("add = %+v", res)
	}
	dst := filepath.Join(root, "Pepper&Carrot", "Episode 01 - Potion of Flight.cbz")
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
	var format string
	var pages int
	if err := h.db.QueryRow(`SELECT format, page_count FROM books WHERE id=?`, res.BookID).Scan(&format, &pages); err != nil {
		t.Fatal(err)
	}
	if format != "cbz" || pages != 2 {
		t.Fatalf("book row: format=%s pages=%d", format, pages)
	}
	// Again: already there, nothing fetched.
	if res := postComicsAdd(t, h, "1"); !res.OK || res.State != "present" {
		t.Fatalf("re-add = %+v", res)
	}
	if _, e, _ := fake.calls(); e != 1 {
		t.Fatalf("episode fetched %d times", e)
	}
	if body := getComics(t, h, ""); !strings.Contains(body, `data-id="1">Potion of Flight|3|read`) {
		t.Fatalf("card after add: %s", body)
	}
	entries, _ := os.ReadDir(filepath.Dir(dst))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temp left behind: %s", e.Name())
		}
	}
}

func TestComicsAddRefusals(t *testing.T) {
	h, fake, root := readyComicsHandler(t)
	for _, id := range []string{"", "x", "-1", "3", "99"} {
		if res := postComicsAdd(t, h, id); res.OK {
			t.Fatalf("add %q succeeded", id)
		}
	}
	fake.cbz = []byte("<html>a page that isn't a comic</html>")
	if res := postComicsAdd(t, h, "1"); res.OK {
		t.Fatalf("an episode that didn't pack into a zip was added: %+v", res)
	}
	fake.cbz = nil
	fake.cbzErr = errors.New("page 2 missing")
	if res := postComicsAdd(t, h, "2"); res.OK || !strings.Contains(res.Message, "page 2 missing") {
		t.Fatalf("failed fetch = %+v", res)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "Pepper&Carrot"))
	if len(entries) != 0 {
		t.Fatalf("a failed add left %d files", len(entries))
	}
}

func uploadComic(t *testing.T, h *Handler, filename string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("back", "/books/comics?q=x")
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(body)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/comics/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.booksComicsUpload(rec, req)
	return rec
}

// The bytes decide the type: a RAR named .zip is filed as .cbr, a zip named
// .rar as .cbz.
func TestComicsUploadFilesByContent(t *testing.T) {
	h, _, root := readyComicsHandler(t)
	cases := []struct {
		name string
		body []byte
		want string
	}{
		{"Spirit 01.cbz", testCBZ("p1.jpg"), "Spirit 01.cbz"},
		{"Spirit 02.zip", testCBR(), "Spirit 02.cbr"},
		{"Spirit 03.rar", testCBZ("p1.jpg"), "Spirit 03.cbz"},
		{"Spirit 04.pdf", testPDF("comic"), "Spirit 04.pdf"},
	}
	for _, c := range cases {
		rec := uploadComic(t, h, c.name, c.body)
		want := "/book/reader?id=" // a PDF goes to its cover first
		if strings.HasSuffix(c.want, ".pdf") {
			want = "/books/cover?"
		}
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, want) {
			t.Fatalf("%s: %d %s", c.name, rec.Code, loc)
		}
		if _, err := os.Stat(filepath.Join(root, c.want)); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}

func TestComicsUploadRefusals(t *testing.T) {
	h, _, root := readyComicsHandler(t)
	for name, body := range map[string][]byte{
		"pageless.cbz": testCBZ("readme.txt"),
		"evil.cbz":     []byte("<script>alert(1)</script>"),
	} {
		rec := uploadComic(t, h, name, body)
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/books/comics?q=x&error=") {
			t.Fatalf("%s: %d %s", name, rec.Code, loc)
		}
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatalf("a refused upload left %d files", len(entries))
	}
	// Sheet music takes PDFs only.
	rec := uploadPDF(t, h, "comic.cbz", testCBZ("p1.jpg"), "")
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "error=") {
		t.Fatalf("sheet music took a comic: %s", loc)
	}
}

// --- Downloads folder ----------------------------------------------------------------

func loopbackReq(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = "127.0.0.1:50000"
	return req
}

func TestImportDownloadMovesAFinishedFileIn(t *testing.T) {
	h, _, root := readyComicsHandler(t)
	dl := t.TempDir()
	src := filepath.Join(dl, "Action Comics 001.cbr")
	if err := os.WriteFile(src, testCBR(), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := h.importDownload(context.Background(), "comics", src)
	if err != nil || id == 0 {
		t.Fatalf("import = %d %v", id, err)
	}
	if _, err := os.Stat(filepath.Join(root, "Action Comics 001.cbr")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the download should be gone from Downloads once it is in the library")
	}
	// A file the tab can't take stays where the browser put it.
	bad := filepath.Join(dl, "score.pdf")
	_ = os.WriteFile(bad, []byte("not a pdf"), 0o644)
	if _, err := h.importDownload(context.Background(), "sheet", bad); err == nil {
		t.Fatal("imported a non-PDF as sheet music")
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal("a refused download must stay in Downloads")
	}
	// Too big to be a comic: refused from its size, before any copy.
	huge := filepath.Join(dl, "huge.cbz")
	if f, err := os.Create(huge); err == nil {
		_ = f.Truncate(maxComicBytes + 1) // sparse
		f.Close()
	}
	if _, err := h.importDownload(context.Background(), "comics", huge); err == nil || err.Error() != "larger than 500 MB" {
		t.Fatalf("oversize download = %v", err)
	}
	// Never through a link.
	link := filepath.Join(dl, "link.cbz")
	_ = os.Symlink(filepath.Join(root, "Action Comics 001.cbr"), link)
	if _, err := h.importDownload(context.Background(), "comics", link); err == nil {
		t.Fatal("followed a symlink in Downloads")
	}
}

func TestIncomingArmIsLocalAndSameOrigin(t *testing.T) {
	h, _, _ := readyComicsHandler(t)
	dl := t.TempDir()
	h.incoming = h.newIncoming(dl)
	arm := func(req *http.Request) (int, string) {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.booksIncomingArm(rec, req)
		return rec.Code, rec.Body.String()
	}
	form := func() io.Reader { return strings.NewReader("kind=comics") }
	if code, _ := arm(httptest.NewRequest(http.MethodPost, "/books/incoming/arm", form())); code != http.StatusForbidden {
		t.Fatalf("another device armed the watcher: %d", code)
	}
	req := loopbackReq(http.MethodPost, "/books/incoming/arm", form())
	req.Header.Set("Origin", "https://evil.example")
	if code, _ := arm(req); code != http.StatusForbidden {
		t.Fatalf("a cross-site page armed the watcher: %d", code)
	}
	if h.incoming.Armed("comics") {
		t.Fatal("armed after refusals")
	}
	req = loopbackReq(http.MethodPost, "/books/incoming/arm", form())
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	if code, body := arm(req); code != http.StatusOK || !strings.Contains(body, `"armed":true`) {
		t.Fatalf("local arm = %d %s", code, body)
	}
	if !h.incoming.Armed("comics") || h.incoming.Armed("sheet") {
		t.Fatal("armed the wrong tab")
	}
}

// The whole path: arm from the page, a download finishes in Downloads, the
// tray lists it with a link to the book.
func TestIncomingEndToEnd(t *testing.T) {
	h, _, root := readyComicsHandler(t)
	dl := t.TempDir()
	_ = os.WriteFile(filepath.Join(dl, "already-here.cbz"), testCBZ("p.jpg"), 0o644)
	h.incoming = h.newIncoming(dl)
	h.incoming.Poll = 20 * time.Millisecond

	// No tray for a browser on another machine.
	rec := httptest.NewRecorder()
	h.booksIncoming(rec, httptest.NewRequest(http.MethodGet, "/books/incoming?kind=comics", nil))
	if strings.Contains(rec.Body.String(), `id="incoming"`) {
		t.Fatal("another device got the tray")
	}

	rec = httptest.NewRecorder()
	h.booksIncomingArm(rec, loopbackReq(http.MethodPost, "/books/incoming/arm?kind=comics", nil))
	if !strings.Contains(rec.Body.String(), `"armed":true`) {
		t.Fatalf("arm: %s", rec.Body)
	}
	time.Sleep(60 * time.Millisecond) // the baseline listing
	_ = os.WriteFile(filepath.Join(dl, "Spirit.cbz.crdownload"), testCBZ("p.jpg"), 0o644)
	time.Sleep(80 * time.Millisecond)
	_ = os.Rename(filepath.Join(dl, "Spirit.cbz.crdownload"), filepath.Join(dl, "Spirit.cbz"))
	_ = os.WriteFile(filepath.Join(dl, "Broken.cbz"), []byte("<html>a login page</html>"), 0o644)

	deadline := time.Now().Add(5 * time.Second)
	for len(h.incoming.Recent("comics")) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	var spirit, broken *incoming.Result
	got := h.incoming.Recent("comics")
	for i := range got {
		switch got[i].Name {
		case "Spirit.cbz":
			spirit = &got[i]
		case "Broken.cbz":
			broken = &got[i]
		}
	}
	if len(got) != 2 || spirit == nil || spirit.BookID == 0 || broken == nil || broken.BookID != 0 || broken.Err == "" {
		t.Fatalf("recent = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dl, "Broken.cbz")); err != nil {
		t.Fatal("a download that failed to import must stay in Downloads")
	}
	if _, err := os.Stat(filepath.Join(root, "Spirit.cbz")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dl, "already-here.cbz")); err != nil {
		t.Fatal("a file that was in Downloads before the click was touched")
	}
	rec = httptest.NewRecorder()
	h.booksIncoming(rec, loopbackReq(http.MethodGet, "/books/incoming?kind=comics", nil))
	if body := rec.Body.String(); !strings.Contains(body, `data-armed="1"`) || !strings.Contains(body, `Spirit.cbz|/book/reader?id=`) ||
		!strings.Contains(body, `Broken.cbz||that file isn&#39;t a comic`) {
		t.Fatalf("tray: %s", body)
	}
	// The sheet tab's tray doesn't list a comic.
	rec = httptest.NewRecorder()
	h.booksIncoming(rec, loopbackReq(http.MethodGet, "/books/incoming?kind=sheet", nil))
	if strings.Contains(rec.Body.String(), "Spirit") {
		t.Fatal("sheet tray listed a comic")
	}
	rec = httptest.NewRecorder()
	h.booksIncoming(rec, loopbackReq(http.MethodGet, "/books/incoming?kind=nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown kind = %d", rec.Code)
	}
}

func TestComicsPageShowsTrayOnlyLocally(t *testing.T) {
	h, _, _ := readyComicsHandler(t)
	h.incoming = h.newIncoming(t.TempDir())
	if body := getComics(t, h, ""); strings.Contains(body, `id="incoming"`) {
		t.Fatal("tray shown to another device")
	}
	rec := httptest.NewRecorder()
	h.booksComics(rec, loopbackReq(http.MethodGet, "/books/comics", nil))
	if !strings.Contains(rec.Body.String(), `<section id="incoming" data-kind="comics">`) {
		t.Fatalf("local page: %s", rec.Body)
	}
	// No Downloads folder configured (every test Config): no tray at all.
	h.incoming = nil
	rec = httptest.NewRecorder()
	h.booksComics(rec, loopbackReq(http.MethodGet, "/books/comics", nil))
	if strings.Contains(rec.Body.String(), `id="incoming"`) {
		t.Fatal("tray without a Downloads folder")
	}
}

// receive's own cap — the one an upload meets, where no size is known first.
func TestIntakeReceiveIsCapped(t *testing.T) {
	dir := t.TempDir()
	k := intakeComics
	k.MaxBytes = 10
	if _, err := k.receive(strings.NewReader(strings.Repeat("x", 11)), dir, "big.cbz"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversize = %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("leftovers: %d", len(entries))
	}
}
