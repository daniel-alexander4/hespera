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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/iarchive"
	"hespera/internal/librivox"
)

// The tab is tested against its real template, like Textbooks.

// fakeLibrivox stands in for archive.org, counting every call.
type fakeLibrivox struct {
	mu        sync.Mutex
	books     []librivox.Book
	files     map[string][]iarchive.File
	bodies    map[string][]byte // file name → bytes
	searches  []string
	sorts     []string // the order each search asked for
	pages     []int
	total     int // the search's match count; 0 means len(books)
	lookups   []string
	downloads []string
	searchErr error
	started   chan struct{} // closed when the first download starts
	gate      chan struct{} // when set, downloads wait for it
}

func (f *fakeLibrivox) Search(ctx context.Context, q, order string, n, page int) ([]librivox.Book, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, q)
	f.sorts = append(f.sorts, order)
	f.pages = append(f.pages, page)
	total := f.total
	if total == 0 {
		total = len(f.books)
	}
	return f.books, total, f.searchErr
}

func (f *fakeLibrivox) Lookup(ctx context.Context, id string) (librivox.Book, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, id)
	for _, b := range f.books {
		if b.ID == id {
			return b, true, nil
		}
	}
	return librivox.Book{}, false, nil
}

func (f *fakeLibrivox) Files(ctx context.Context, id string) ([]iarchive.File, error) {
	return f.files[id], nil
}

func (f *fakeLibrivox) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	f.mu.Lock()
	f.downloads = append(f.downloads, name)
	started, gate := f.started, f.gate
	f.started = nil
	f.mu.Unlock()
	if started != nil {
		close(started)
	}
	if gate != nil {
		<-gate
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	body, ok := f.bodies[name]
	if !ok {
		return errors.New("the Internet Archive has no such file")
	}
	if int64(len(body)) > max {
		return iarchive.ErrTooLarge
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeLibrivox) downloadCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.downloads)
}

func newLibrivoxHandler(t *testing.T, withLibrary bool) (*Handler, *fakeLibrivox, string) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	// An add queues a library scan that outlives the request; Shutdown
	// cancels it and waits for the job worker before the DB closes.
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	fake := &fakeLibrivox{books: []librivox.Book{
		{ID: "art_of_war_librivox", Title: "The Art of War", Author: "Sun Tzu", Runtime: "1:12:14"},
		{ID: "faust_librivox", Title: "Faust", Author: "Goethe", Language: "ger", Runtime: "4:05:00"},
	}}
	h.librivoxSrc = fake
	// The Free audiobooks library, under Free Resources (Set up makes it).
	root := filepath.Join(h.cfg.MediaRoot, openMediaDir, "Free Audiobooks")
	if withLibrary {
		if _, err := h.ensureOpenLibrary(context.Background(), "audiobooks", "audiobooks"); err != nil {
			t.Fatal(err)
		}
	}
	return h, fake, root
}

func getPage(t *testing.T, h *Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}

func postAdd(t *testing.T, h *Handler, ctx context.Context, id string) (int, addResult) {
	t.Helper()
	return postJSONAdd(t, h, ctx, "/audiobooks/free/add", id)
}

// postJSONAdd posts a free tab's Add as book_catalog.js does, under ctx.
func postJSONAdd(t *testing.T, h *Handler, ctx context.Context, path, id string) (int, addResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"id": {id}}.Encode())).WithContext(ctx)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	var res addResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("add answer %q: %v", rec.Body.String(), err)
	}
	return rec.Code, res
}

func TestFreeAudiobooksSetupCreatesTheLibraryAndContactsNothing(t *testing.T) {
	h, fake, root := newLibrivoxHandler(t, false)
	code, body := getPage(t, h, "/audiobooks/free")
	if code != 200 || !strings.Contains(body, `action="/audiobooks/free/setup"`) || !strings.Contains(body, filepath.Join(openMediaDir, "Free Audiobooks")) {
		t.Fatalf("setup page %d: %s", code, body)
	}
	if len(fake.searches) != 0 {
		t.Fatal("the setup page searched archive.org")
	}
	req := httptest.NewRequest(http.MethodPost, "/audiobooks/free/setup", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/audiobooks/free" {
		t.Fatalf("setup answered %d %s", rec.Code, rec.Header().Get("Location"))
	}
	lib, ok, err := h.findOpenLibrary(context.Background(), "audiobooks", "audiobooks")
	if err != nil || !ok || lib.Root != root {
		t.Fatalf("free audiobooks library = %+v %v %v", lib, ok, err)
	}
	if libs, _ := h.librariesOfType(context.Background(), "audiobooks"); len(libs) != 0 {
		t.Fatalf("Set up made a library of the user's own: %+v", libs)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		t.Fatalf("folder not created: %v", err)
	}
}

func TestFreeAudiobooksListsBooksAndSaysWhenTheSearchFails(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	code, body := getPage(t, h, "/audiobooks/free")
	if code != 200 {
		t.Fatalf("page %d", code)
	}
	for _, want := range []string{"The Art of War", "Sun Tzu · 1h 12m", "Goethe · 4h 5m · German",
		`name="id" value="art_of_war_librivox"`, `data-free-done="Listen"`,
		`src="https://archive.org/services/img/art_of_war_librivox"`, `aria-current="page">Free audiobooks`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if len(fake.searches) != 1 || fake.searches[0] != "" {
		t.Fatalf("searches = %q", fake.searches)
	}
	getPage(t, h, "/audiobooks/free?q=w") // one letter: not a search
	getPage(t, h, "/audiobooks/free?q=war")
	if fake.searches[1] != "" || fake.searches[2] != "war" {
		t.Fatalf("searches = %q", fake.searches)
	}
	fake.searchErr = errors.New("down")
	if _, body := getPage(t, h, "/audiobooks/free?q=war"); !strings.Contains(body, "The Internet Archive didn&#39;t answer") {
		t.Fatalf("no notice on a failed search: %s", body)
	}
}

func TestFreeAudiobooksAddRefusesAnythingButALibriVoxRecording(t *testing.T) {
	h, fake, root := newLibrivoxHandler(t, true)
	code, res := postAdd(t, h, context.Background(), "someone_elses_item")
	if code != http.StatusNotFound || res.OK || fake.downloadCount() != 0 {
		t.Fatalf("add answered %d %+v after %d downloads", code, res, fake.downloadCount())
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("something was written: %v", entries)
	}
}

func TestFreeAudiobooksAddWithoutAnM4BSaysSo(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	fake.files = map[string][]iarchive.File{"art_of_war_librivox": {{Name: "art_of_war_01_64kb.mp3"}}}
	code, res := postAdd(t, h, context.Background(), "art_of_war_librivox")
	if code != http.StatusBadGateway || !strings.Contains(res.Message, "no m4b") {
		t.Fatalf("add answered %d %+v", code, res)
	}
}

// m4bPart is a real chaptered m4a of secs seconds, for the join.
func m4bPart(t *testing.T, secs int, chapter string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	meta := filepath.Join(dir, "meta.txt")
	if err := os.WriteFile(meta, []byte(";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND="+strconv.Itoa(secs*1000)+"\ntitle="+chapter+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "p.m4b")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=duration="+strconv.Itoa(secs),
		"-i", meta, "-map", "0:a", "-map_chapters", "1", "-c:a", "aac", "-f", "mp4", out).CombinedOutput(); err != nil {
		t.Fatalf("make part: %v %s", err, b)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func twoPartBook(t *testing.T, fake *fakeLibrivox) {
	t.Helper()
	fake.files = map[string][]iarchive.File{"art_of_war_librivox": {
		{Name: "ArtOfWarPart2_librivox.m4b"}, {Name: "ArtOfWarPart1_librivox.m4b"},
		{Name: "art_of_war_1104.jpg", Size: 4}, {Name: "__ia_thumb.jpg", Size: 9},
	}}
	fake.bodies = map[string][]byte{
		"ArtOfWarPart1_librivox.m4b": m4bPart(t, 3, "Laying Plans"),
		"ArtOfWarPart2_librivox.m4b": m4bPart(t, 2, "Waging War"),
		"art_of_war_1104.jpg":        []byte("not a jpeg"),
	}
}

func TestFreeAudiobooksAddJoinsThePartsIntoOneTaggedBook(t *testing.T) {
	h, fake, root := newLibrivoxHandler(t, true)
	twoPartBook(t, fake)
	code, res := postAdd(t, h, context.Background(), "art_of_war_librivox")
	if code != 200 || !res.OK || res.State != "added" || res.BookID == 0 || res.Href != "/audiobook/player?file="+strconv.FormatInt(res.BookID, 10) {
		t.Fatalf("add answered %d %+v", code, res)
	}
	var title, author string
	var chapters int
	var path string
	if err := h.db.QueryRow(`SELECT title, author, chapter_count, abs_path FROM audiobooks WHERE id=?`, res.BookID).Scan(&title, &author, &chapters, &path); err != nil {
		t.Fatal(err)
	}
	if title != "The Art of War" || author != "Sun Tzu" || chapters != 2 {
		t.Fatalf("row = %q %q %d chapters", title, author, chapters)
	}
	if filepath.Base(path) != "Sun Tzu - The Art of War [art_of_war_librivox].m4b" || filepath.Base(filepath.Dir(path)) != librivox.Folder {
		t.Fatalf("saved as %s", path)
	}
	// Both parts, then the cover (refused: not a JPEG), and nothing left over.
	if got := strings.Join(fake.downloads, ","); got != "ArtOfWarPart1_librivox.m4b,ArtOfWarPart2_librivox.m4b,art_of_war_1104.jpg" {
		t.Fatalf("downloads = %s", got)
	}
	entries, _ := os.ReadDir(filepath.Join(root, librivox.Folder))
	if len(entries) != 1 {
		t.Fatalf("folder holds %v", entries)
	}
	// Adding it again finds it and downloads nothing.
	n := fake.downloadCount()
	code, again := postAdd(t, h, context.Background(), "art_of_war_librivox")
	if code != 200 || again.State != "present" || again.BookID != res.BookID || fake.downloadCount() != n {
		t.Fatalf("second add %d %+v", code, again)
	}
	if _, body := getPage(t, h, "/audiobooks/free"); !strings.Contains(body, `href="/audiobook/player?file=`+strconv.FormatInt(res.BookID, 10)+`"`) {
		t.Fatal("the card doesn't link to the added book")
	}
}

func TestFreeAudiobooksAddOutlivesTheRequestAndRunsOnce(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	twoPartBook(t, fake)
	fake.started = make(chan struct{})
	fake.gate = make(chan struct{})
	// Wait on a local copy: the fake clears fake.started the moment the add's
	// download begins, so reading the field after starting the add can find
	// nil and block forever (it did, under load, in the v0.58.10 gate).
	started := fake.started
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan addResult, 1)
	go func() {
		_, res := postAdd(t, h, ctx, "art_of_war_librivox")
		done <- res
	}()
	<-started
	// A second add of the same book while the first runs is refused.
	if code, res := postAdd(t, h, context.Background(), "art_of_war_librivox"); code != http.StatusConflict {
		t.Fatalf("second add answered %d %+v", code, res)
	}
	if _, body := getPage(t, h, "/audiobooks/free"); !strings.Contains(body, "Adding…") {
		t.Fatal("the card doesn't show the add in progress")
	}
	cancel() // the user leaves the page
	close(fake.gate)
	res := <-done
	if !res.OK || res.BookID == 0 {
		t.Fatalf("the add died with its request: %+v", res)
	}
}

func TestFreeAudiobooksPagesThroughTheSearch(t *testing.T) {
	h, fake, _ := newLibrivoxHandler(t, true)
	fake.total = 21999
	code, body := getPage(t, h, "/audiobooks/free?q=war&page=2")
	if code != 200 {
		t.Fatalf("page %d", code)
	}
	if len(fake.pages) != 1 || fake.pages[0] != 2 {
		t.Fatalf("asked the archive for pages %v, want [2]", fake.pages)
	}
	// 21,999 matches, but the archive serves only its first 10,000:
	// 166 pages of 60.
	if !strings.Contains(body, `max="166" value="2"`) || !strings.Contains(body, `aria-current="page">2</span>`) {
		t.Fatalf("pager missing or wrong: %s", body)
	}
	if !strings.Contains(body, `href="/audiobooks/free?q=war&page=1"`) || !strings.Contains(body, `href="/audiobooks/free?q=war&page=3"`) {
		t.Fatalf("pager links lose the query: %s", body)
	}
	// An Add from page 2 comes back to page 2.
	if !strings.Contains(body, `name="back" value="/audiobooks/free?q=war&amp;page=2"`) {
		t.Fatalf("back link drops the page: %s", body)
	}
	fake.total = 2
	if _, body := getPage(t, h, "/audiobooks/free"); strings.Contains(body, `class="pagination"`) {
		t.Fatal("a one-page search shows a pager")
	}
}

// A part whose bytes aren't the archive's (its SHA-1 differs) fails the add
// before anything is joined, and leaves nothing in the library folder.
func TestFreeAudiobooksAddRefusesAPartThatDoesntMatchTheArchive(t *testing.T) {
	h, fake, root := newLibrivoxHandler(t, true)
	twoPartBook(t, fake)
	sum := func(b []byte) string { s := sha1.Sum(b); return hex.EncodeToString(s[:]) }
	p1, p2 := fake.bodies["ArtOfWarPart1_librivox.m4b"], fake.bodies["ArtOfWarPart2_librivox.m4b"]
	fake.files["art_of_war_librivox"] = []iarchive.File{
		{Name: "ArtOfWarPart1_librivox.m4b", Size: int64(len(p1)), SHA1: sum(p1)},
		// The archive lists part 2 with another file's hash: what arrives isn't its copy.
		{Name: "ArtOfWarPart2_librivox.m4b", Size: int64(len(p2)), SHA1: sum([]byte("something else"))},
	}
	code, res := postAdd(t, h, context.Background(), "art_of_war_librivox")
	if code != http.StatusBadGateway || res.OK || !strings.Contains(res.Message, "doesn't match the Internet Archive's copy") {
		t.Fatalf("add answered %d %+v", code, res)
	}
	var n int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM audiobooks`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("audiobooks rows = %d (%v)", n, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, librivox.Folder)); len(entries) != 0 {
		t.Fatalf("folder holds %v", entries)
	}
}

// The stale-temp sweep judges a temp folder by the newest thing inside it: a
// live add that has been writing one part for over an hour leaves the folder's
// own mtime old, and must not be deleted under it. An abandoned one still goes.
func TestSweepStaleDownloadsKeepsAFolderStillBeingWritten(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * staleTempAge)
	mk := func(name string, partOld bool) string {
		tmp := filepath.Join(dir, name)
		if err := os.Mkdir(tmp, 0o755); err != nil {
			t.Fatal(err)
		}
		part := filepath.Join(tmp, "part01.m4b")
		if err := os.WriteFile(part, []byte("audio"), 0o600); err != nil {
			t.Fatal(err)
		}
		if partOld {
			if err := os.Chtimes(part, old, old); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(tmp, old, old); err != nil { // after the write, which moved it
			t.Fatal(err)
		}
		return tmp
	}
	live := mk(".hespera-dl-live", false)
	dead := mk(".hespera-dl-dead", true)
	sweepStaleDownloads(dir)
	if _, err := os.Stat(filepath.Join(live, "part01.m4b")); err != nil {
		t.Fatalf("the live add's folder was swept: %v", err)
	}
	if _, err := os.Stat(dead); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the abandoned folder survived: %v", err)
	}
}
