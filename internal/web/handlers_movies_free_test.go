package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/openmovies"
)

// The tab is tested against its real template, with a one-film catalog whose
// file is a real (tiny) video so the scan probes it. The fake archive serves
// it; no test reaches archive.org or TMDB (no key is set).

// tinyFilm is a 2-second h.264 mp4 made by ffmpeg.
func tinyFilm(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "film.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=duration=2:size=160x90:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// withTestFilms swaps the catalog for one film pinned to body.
func withTestFilms(t *testing.T, body []byte) openmovies.Film {
	t.Helper()
	sum := sha1.Sum(body)
	f := openmovies.Film{
		Title: "Big Buck Bunny", Year: 2008, TMDBID: 10378, Minutes: 10,
		Credit: "Blender Foundation", Licence: "CC BY 3.0", LicenceURL: "https://creativecommons.org/licenses/by/3.0/",
		ArchiveID: "BigBuckBunnyFULLHD60FPS", File: "bbb.mp4",
		Size: int64(len(body)), SHA1: hex.EncodeToString(sum[:]),
	}
	saved := openmovies.Films
	openmovies.Films = []openmovies.Film{f}
	t.Cleanup(func() { openmovies.Films = saved })
	return f
}

func newOpenMoviesHandler(t *testing.T, withLibrary bool) (*Handler, *fakeLibrivox, string) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	t.Cleanup(func() { waitJobsDrained(t, h) })
	<-h.displayBootDone
	fake := &fakeLibrivox{bodies: map[string][]byte{}}
	h.openMovieSrc = fake
	root := filepath.Join(h.cfg.MediaRoot, "Movies")
	if withLibrary {
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := h.createLibrary(context.Background(), "Movies", "movies", root); err != nil {
			t.Fatal(err)
		}
	}
	return h, fake, root
}

// waitJobsDrained waits out the library scan an add queues before Shutdown
// and the DB closing (/pending 24).
func waitJobsDrained(t *testing.T, h *Handler) {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := h.db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE status IN ('queued', 'running')`).Scan(&n); err != nil || n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("background jobs still running 20 s after the test")
}

func postMovieAdd(t *testing.T, h *Handler, ctx context.Context, id string) (int, addResult) {
	t.Helper()
	return postJSONAdd(t, h, ctx, "/movies/free/add", id)
}

func TestFreeMoviesSetupCreatesTheLibraryAndContactsNothing(t *testing.T) {
	h, fake, _ := newOpenMoviesHandler(t, false)
	code, body := getPage(t, h, "/movies/free")
	if code != http.StatusOK || !strings.Contains(body, `action="/movies/free/setup"`) || strings.Contains(body, "data-free-add") {
		t.Fatalf("setup page: %d, setup form missing or add shown", code)
	}
	rec := postForm(t, h.Router(), "/movies/free/setup", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("setup = %d", rec.Code)
	}
	libs, err := h.librariesOfType(context.Background(), "movies")
	if err != nil || len(libs) != 1 || libs[0].Root != filepath.Join(h.cfg.MediaRoot, "Movies") {
		t.Fatalf("libraries = %+v %v", libs, err)
	}
	if fake.downloadCount() != 0 {
		t.Fatal("setup reached the Internet Archive")
	}
}

func TestFreeMoviesListsEveryFilmWithItsCredit(t *testing.T) {
	h, _, _ := newOpenMoviesHandler(t, true)
	code, body := getPage(t, h, "/movies/free")
	if code != http.StatusOK {
		t.Fatalf("page = %d", code)
	}
	for _, f := range openmovies.Films {
		if !strings.Contains(body, `name="id" value="`+f.ArchiveID+`"`) {
			t.Errorf("no Add for %s", f.Title)
		}
	}
	// CC BY asks for credit: on every card, and linked in the footer.
	for _, f := range openmovies.Films {
		if !strings.Contains(body, "· "+f.Credit+" · "+f.Licence+"</div>") {
			t.Errorf("%s's card lacks its credit and licence", f.Title)
		}
		if !strings.Contains(body, `href="`+f.LicenceURL+`"`) || !strings.Contains(body, `href="`+f.DetailsURL()+`"`) {
			t.Errorf("the footer doesn't link %s's page and licence", f.Title)
		}
	}
	if !strings.Contains(body, `aria-current="page">Open movies`) {
		t.Error("the Open movies tab (the Free Resources bar) isn't marked")
	}
}

func TestFreeMoviesAddRefusesAnythingOffTheList(t *testing.T) {
	h, fake, _ := newOpenMoviesHandler(t, true)
	code, res := postMovieAdd(t, h, context.Background(), "someone_elses_item")
	if code != http.StatusNotFound || res.OK || fake.downloadCount() != 0 {
		t.Fatalf("off-list add = %d %+v, downloads %d", code, res, fake.downloadCount())
	}
}

func TestFreeMoviesAddSavesScansAndListsTheFilm(t *testing.T) {
	h, fake, root := newOpenMoviesHandler(t, true)
	body := tinyFilm(t)
	f := withTestFilms(t, body)
	fake.bodies[f.File] = body

	code, res := postMovieAdd(t, h, context.Background(), f.ArchiveID)
	if code != http.StatusOK || !res.OK || res.State != "added" || res.BookID == 0 {
		t.Fatalf("add = %d %+v", code, res)
	}
	dst := filepath.Join(root, openmovies.Folder, "Big Buck Bunny (2008).mp4")
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("film not saved: %v", err)
	}
	var title string
	var year int
	if err := h.db.QueryRow("SELECT guessed_title, year FROM movie_files WHERE id=?", res.BookID).Scan(&title, &year); err != nil || title != "Big Buck Bunny" || year != 2008 {
		t.Fatalf("row = %q %d %v", title, year, err)
	}
	if res.Href != "/movie/player?file="+strconv.FormatInt(res.BookID, 10) || !strings.Contains(res.Message, "TMDB key") {
		t.Fatalf("result = %+v", res)
	}
	entries, _ := os.ReadDir(filepath.Join(root, openmovies.Folder))
	if len(entries) != 1 {
		t.Fatalf("Blender folder holds %d entries, want just the film", len(entries))
	}
	_, page := getPage(t, h, "/movies/free")
	if !strings.Contains(page, `href="/movie/player?file=`+strconv.FormatInt(res.BookID, 10)+`"`) {
		t.Fatal("the card doesn't offer Watch")
	}
	if code, again := postMovieAdd(t, h, context.Background(), f.ArchiveID); code != http.StatusOK || again.State != "present" || fake.downloadCount() != 1 {
		t.Fatalf("repeat add = %d %+v, downloads %d", code, again, fake.downloadCount())
	}
}

func TestFreeMoviesAddRefusesADownloadThatDoesntMatchThePin(t *testing.T) {
	h, fake, root := newOpenMoviesHandler(t, true)
	body := tinyFilm(t)
	f := withTestFilms(t, body)
	altered := append([]byte(nil), body...)
	altered[len(altered)-1] ^= 0xFF
	fake.bodies[f.File] = altered

	code, res := postMovieAdd(t, h, context.Background(), f.ArchiveID)
	if code != http.StatusBadGateway || res.OK || !strings.Contains(res.Message, "doesn't match") {
		t.Fatalf("altered add = %d %+v", code, res)
	}
	entries, _ := os.ReadDir(filepath.Join(root, openmovies.Folder))
	if len(entries) != 0 {
		t.Fatalf("an altered download left %d entries behind", len(entries))
	}
}

func TestFreeMoviesAddOutlivesTheRequestAndRunsOnce(t *testing.T) {
	h, fake, root := newOpenMoviesHandler(t, true)
	body := tinyFilm(t)
	f := withTestFilms(t, body)
	fake.bodies[f.File] = body
	fake.started, fake.gate = make(chan struct{}), make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan addResult, 1)
	go func() {
		_, res := postMovieAdd(t, h, ctx, f.ArchiveID)
		done <- res
	}()
	<-fake.started
	if code, res := postMovieAdd(t, h, context.Background(), f.ArchiveID); code != http.StatusConflict {
		t.Fatalf("second add while one runs = %d %+v", code, res)
	}
	cancel() // the user leaves the page
	close(fake.gate)
	if res := <-done; !res.OK {
		t.Fatalf("add didn't survive its request: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, openmovies.Folder, "Big Buck Bunny (2008).mp4")); err != nil {
		t.Fatalf("film not saved: %v", err)
	}
}

func TestOpenMovieMatchTakesTheCatalogIDButNeverOverridesTheUser(t *testing.T) {
	h, _, _ := newOpenMoviesHandler(t, true)
	f := openmovies.Film{ArchiveID: "Sintel", TMDBID: 45745}
	var libID int64
	if err := h.db.QueryRow("SELECT id FROM libraries WHERE type='movies'").Scan(&libID); err != nil {
		t.Fatal(err)
	}
	insert := func(path, status string, tmdbID int) int64 {
		r, err := h.db.Exec(`INSERT INTO movie_files (library_id, abs_path, container, file_size_bytes, mtime_unix, stream_info_json, guessed_title, year, match_status, tmdb_id)
VALUES (?, ?, 'mp4', 1, 1, '{}', 'Sintel', 2010, ?, ?)`, libID, path, status, tmdbID)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	fresh := insert("/a.mp4", "", 0)
	if matched, wrote := h.setOpenMovieMatch(context.Background(), fresh, f); !matched || !wrote {
		t.Fatalf("new row: matched %v wrote %v", matched, wrote)
	}
	var tmdbID int
	var source string
	_ = h.db.QueryRow("SELECT tmdb_id, match_source FROM movie_files WHERE id=?", fresh).Scan(&tmdbID, &source)
	if tmdbID != 45745 || source != "catalog" {
		t.Fatalf("new row got %d %q", tmdbID, source)
	}
	mine := insert("/b.mp4", "matched", 999)
	if matched, wrote := h.setOpenMovieMatch(context.Background(), mine, f); !matched || wrote {
		t.Fatalf("user's match: matched %v wrote %v", matched, wrote)
	}
	_ = h.db.QueryRow("SELECT tmdb_id FROM movie_files WHERE id=?", mine).Scan(&tmdbID)
	if tmdbID != 999 {
		t.Fatalf("the user's match was overwritten with %d", tmdbID)
	}
	skipped := insert("/c.mp4", "skipped", 0)
	if matched, wrote := h.setOpenMovieMatch(context.Background(), skipped, f); matched || wrote {
		t.Fatalf("skipped row: matched %v wrote %v", matched, wrote)
	}
}
