package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/jobs"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
}

func pictureSize(t *testing.T, b []byte) string {
	t.Helper()
	probe := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=width,height", "-of", "csv=p=0", "-")
	probe.Stdin = bytes.NewReader(b)
	out, err := probe.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Trim(strings.TrimSpace(string(out)), ",")
}

func fetchPicture(h *Handler, path, known string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if known != "" {
		r.Header.Set("If-None-Match", known)
	}
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, r)
	return rec
}

func TestArtCards(t *testing.T) {
	needFFmpeg(t)
	was := artCardsDelay
	artCardsDelay = 20 * time.Millisecond
	defer func() { artCardsDelay = was }()

	// A data folder behind a link: the handlers and the job must name a
	// picture the same way.
	real := t.TempDir()
	dir := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, dir); err != nil {
		t.Skip(err)
	}
	db := openTestDB(t)
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: stubAssetsFS()})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	h.freeWG.Wait()

	_, artistID, albumID, _ := seedMusicData(t, db)
	save := func(kind, name string, b []byte) string {
		t.Helper()
		p := filepath.Join(dir, "thumbs", kind, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	jobsRun := func() (n int) {
		t.Helper()
		if err := db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE job_type='art_cards'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	wait := func(want int) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			var n int
			_ = db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE job_type='art_cards' AND status='done'`).Scan(&n)
			if n == want {
				return
			}
		}
		t.Fatalf("the job didn't finish %d times (%d rows)", want, jobsRun())
	}

	// The pictures, each filling another limit, and the copies they should have.
	wide, tall, little := noisePNG(t, 1000, 500), noisePNG(t, 600, 1200), noisePNG(t, 200, 120)
	tiny := noisePNG(t, 40, 40)
	run(`UPDATE music_albums SET art_path=? WHERE id=?`, save("music", "wide.png", wide), albumID)
	run(`UPDATE music_artists SET art_path=? WHERE id=?`, save("music", "little.png", little), artistID)
	run(`INSERT INTO people (tmdb_id, name, art_path) VALUES (5, 'P', ?), (6, 'Q', ?)`, save("tv", "tiny.png", tiny), save("tv", "broken.jpg", bytes.Repeat([]byte("no picture "), 9000)))
	run(`INSERT INTO movie_art (tmdb_movie_id, art_type, art_path) VALUES (6, 'poster', ?)`, save("movies", "tall.png", tall))
	// A phone's picture, lying on its side with a note to turn it.
	var lying bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 900, 600))
	for i := 0; i < 900*600; i++ {
		img.Set(i%900, i/900, color.RGBA{uint8(i * 7), uint8(i * 13), uint8(i * 29), 255})
	}
	if err := jpeg.Encode(&lying, img, nil); err != nil {
		t.Fatal(err)
	}
	turn := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	turned := append(append([]byte("\xff\xd8"), turn...), lying.Bytes()[2:]...)
	run(`INSERT INTO tv_series_art (tmdb_series_id, art_type, season_number, art_path) VALUES (7, 'series_poster', -1, ?)`, save("tv", "turned.jpg", turned))

	album := fmt.Sprintf("/art/album/%d", albumID)
	// Nothing made yet: the whole picture, at once.
	first := fetchPicture(h, album+"?size=card", "")
	if first.Code != 200 || !bytes.Equal(first.Body.Bytes(), wide) {
		t.Fatalf("no copy yet: %d, %d bytes of %d", first.Code, first.Body.Len(), len(wide))
	}
	for range 5 {
		fetchPicture(h, album+"?size=card", "")
	}
	wait(1)

	for path, want := range map[string]string{
		album: "480,240", "/art/movie/poster/6": "360,720", "/art/tv/poster/7": "480,720",
		fmt.Sprintf("/art/artist/%d", artistID): "200,120", // never enlarged
	} {
		whole := fetchPicture(h, path, "")
		rec := fetchPicture(h, path+"?size=card", "")
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/webp" || rec.Header().Get("Cache-Control") != "no-cache" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Body.Len() >= whole.Body.Len() {
			t.Fatalf("%s: %d, %d bytes of %d, %v", path, rec.Code, rec.Body.Len(), whole.Body.Len(), rec.Header())
		}
		if got := pictureSize(t, rec.Body.Bytes()); got != want {
			t.Errorf("%s is %s, want %s", path, got, want)
		}
		if again := fetchPicture(h, path+"?size=card", rec.Header().Get("ETag")); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s asked again: %d, %d bytes", path, again.Code, again.Body.Len())
		}
	}
	// A browser that kept the whole picture under this address gets the copy.
	if rec := fetchPicture(h, album+"?size=card", first.Header().Get("ETag")); rec.Code != 200 {
		t.Errorf("the whole picture's tag answered %d for the copy", rec.Code)
	}
	// Small already, and not a picture: both as they are, and neither asks again.
	for path, want := range map[string]int{"/art/person/5": len(tiny), "/art/person/6": 11 * 9000} {
		if rec := fetchPicture(h, path+"?size=card", ""); rec.Code != 200 || rec.Body.Len() != want {
			t.Errorf("%s: %d, %d bytes, want %d", path, rec.Code, rec.Body.Len(), want)
		}
	}
	time.Sleep(5 * artCardsDelay)
	if n := jobsRun(); n != 1 {
		t.Errorf("%d jobs for pictures that all had their answer", n)
	}
	if todo, stale, err := h.planArtCards(); err != nil || len(todo)+len(stale) != 0 {
		t.Errorf("still to do: %v %v %v", todo, stale, err)
	}
	// A failure is tried again a month later.
	cards, _ := filepath.Glob(filepath.Join(h.artCardsRoot(), "*"))
	old := time.Now().Add(-artCardRetry - time.Hour)
	for _, c := range cards {
		_ = os.Chtimes(c, old, old)
	}
	if todo, _, _ := h.planArtCards(); len(todo) != 1 || filepath.Base(todo[0].src) != "broken.jpg" {
		t.Errorf("a month later: %v", todo)
	}

	// Another cover over the same file shows at once, and its copy follows.
	save("music", "wide.png", tall)
	if rec := fetchPicture(h, album+"?size=card", ""); !bytes.Equal(rec.Body.Bytes(), tall) {
		t.Errorf("a replaced cover: %d bytes, want the new one's %d", rec.Body.Len(), len(tall))
	}
	wait(2)
	if got := pictureSize(t, fetchPicture(h, album+"?size=card", "").Body.Bytes()); got != "360,720" {
		t.Errorf("the new cover's copy is %s", got)
	}
	// The first cover's copy is gone; the five pictures' answers are left.
	if cards, _ := filepath.Glob(filepath.Join(h.artCardsRoot(), "*")); len(cards) != 5 {
		t.Errorf("copies left: %v", cards)
	}
}

func TestArtCardsStepAside(t *testing.T) {
	needFFmpeg(t)
	h, db := newTestHandler(t)
	dir := filepath.Join(h.cfg.DataDir, "thumbs", "music")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i, ".png")), noisePNG(t, 200, 200), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO scan_jobs (library_id, job_type, status, created_at) VALUES (1, 'music_match', 'queued', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	if err := h.makeArtCards(context.Background(), 0); !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("with a match waiting: %v", err)
	}
	if todo, _, _ := h.planArtCards(); len(todo) != 2 {
		t.Errorf("%d left of 3 after stepping aside", len(todo))
	}
	if _, err := db.Exec(`DELETE FROM scan_jobs`); err != nil {
		t.Fatal(err)
	}
	if err := h.makeArtCards(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ := h.planArtCards(); len(todo) != 0 {
		t.Errorf("%d left", len(todo))
	}
	// A folder that can't be read must not cost its pictures their copies.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.makeArtCards(context.Background(), 0); err == nil {
		t.Error("an unreadable folder passed for an empty one")
	}
	if cards, _ := filepath.Glob(filepath.Join(h.artCardsRoot(), "*")); len(cards) != 3 {
		t.Errorf("copies left: %v", cards)
	}
}

// Every stored picture a page shows is a small copy, but for the one big picture
// at the top of an album, an artist and a person.
func TestPagesAskForSmallPictures(t *testing.T) {
	big := map[string]string{"music_album.html": "/art/album/", "music_artist.html": "/art/artist/", "person.html": "/art/person/"}
	img := regexp.MustCompile(`<img[^>]*src="((?:/art/(?:album|artist|person|movie|tv)/|\{\{\.(?:ArtURL|PosterURL)\}\})[^"]*)"[^>]*>`)
	files, err := filepath.Glob("../../web/templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal("no templates", err)
	}
	small, whole := 0, 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range img.FindAllStringSubmatch(string(b), -1) {
			src := m[1]
			switch {
			case strings.Contains(src, "?size=card"):
				small++
			case big[filepath.Base(f)] != "" && strings.HasPrefix(src, big[filepath.Base(f)]):
				whole++
			case src == "{{.PosterURL}}" && strings.Contains(m[0], `" referrerpolicy="no-referrer"`):
				// Always TMDB's own address, small already.
			default:
				t.Errorf("%s: %s without ?size=card", filepath.Base(f), src)
			}
		}
	}
	if small < 30 || whole != len(big) {
		t.Errorf("found %d small and %d whole pictures", small, whole)
	}
}
