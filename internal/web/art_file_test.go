package web

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noisePNG is a picture that doesn't compress, so its size on disk is real.
func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestArtInATVsSize(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	h, db := newTestHandler(t)
	_, artistID, albumID, _ := seedMusicData(t, db)
	dir := filepath.Join(h.cfg.DataDir, "thumbs", "music")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.png")
	full := noisePNG(t, 800, 600)
	if err := os.WriteFile(big, full, 0o644); err != nil {
		t.Fatal(err)
	}
	exec_ := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec_(`UPDATE music_albums SET art_path=? WHERE id=?`, big, albumID)
	exec_(`UPDATE music_artists SET art_path=? WHERE id=?`, big, artistID)
	exec_(`INSERT INTO people (tmdb_id, name, art_path) VALUES (5, 'P', ?)`, big)
	exec_(`INSERT INTO movie_art (tmdb_movie_id, art_type, art_path) VALUES (6, 'poster', ?)`, big)
	exec_(`INSERT INTO tv_series_art (tmdb_series_id, art_type, season_number, art_path) VALUES (7, 'series_poster', -1, ?)`, big)

	get := func(path, known string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if known != "" {
			r.Header.Set("If-None-Match", known)
		}
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, r)
		return rec
	}
	album := fmt.Sprint("/art/album/", albumID)
	for _, p := range []string{album, fmt.Sprint("/art/artist/", artistID), "/art/person/5", "/art/movie/poster/6", "/art/tv/poster/7"} {
		// A browser still gets the file itself, and asks each time.
		rec := get(p, "")
		if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), full) || rec.Header().Get("Cache-Control") != "no-cache" || rec.Header().Get("Content-Type") != "image/png" {
			t.Errorf("%s: %d, %d bytes of %d, %v", p, rec.Code, rec.Body.Len(), len(full), rec.Header())
		}
		if again := get(p, rec.Header().Get("ETag")); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s asked again: %d, %d bytes", p, again.Code, again.Body.Len())
		}
		rec = get(p+"?size=tv", "")
		if rec.Code != 200 || rec.Body.Len() >= len(full)/2 || rec.Header().Get("Cache-Control") != "private, max-age=86400" || rec.Header().Get("Content-Type") != "image/webp" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s for a TV: %d, %d bytes of %d, %v", p, rec.Code, rec.Body.Len(), len(full), rec.Header())
		}
		probe := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=width,height", "-of", "csv=p=0", "-")
		probe.Stdin = rec.Body
		if out, _ := probe.Output(); strings.Trim(strings.TrimSpace(string(out)), ",") != "512,384" {
			t.Errorf("%s for a TV is %s", p, out)
		}
	}
	if rec := get(album+"?size=huge", ""); !bytes.Equal(rec.Body.Bytes(), full) {
		t.Error("an unknown size changed the picture")
	}

	// One copy for five addresses of one picture, made once.
	copies, _ := filepath.Glob(filepath.Join(h.tvArtCacheRoot(), "*", "*"))
	if len(copies) != 1 {
		t.Fatalf("copies: %v", copies)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(copies[0], old, old); err != nil {
		t.Fatal(err)
	}
	get(album+"?size=tv", "")
	if st, _ := os.Stat(copies[0]); !st.ModTime().Equal(old) && time.Since(st.ModTime()) < time.Minute {
		t.Error("the copy was made again")
	}

	// An album given another, older file: the browser must not keep the first.
	tag := get(album, "").Header().Get("ETag")
	other := filepath.Join(dir, "other.png")
	small := noisePNG(t, 40, 40)
	if err := os.WriteFile(other, small, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, old, old); err != nil {
		t.Fatal(err)
	}
	exec_(`UPDATE music_albums SET art_path=? WHERE id=?`, other, albumID)
	if rec := get(album, tag); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), small) {
		t.Errorf("another cover: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	// Even one of the same size and date.
	twin := filepath.Join(dir, "twin.png")
	if err := os.WriteFile(twin, small, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(twin, old, old); err != nil {
		t.Fatal(err)
	}
	tag = get(album, "").Header().Get("ETag")
	exec_(`UPDATE music_albums SET art_path=? WHERE id=?`, twin, albumID)
	if rec := get(album, tag); rec.Code != 200 {
		t.Errorf("a cover of the same size and date: %d", rec.Code)
	}
	exec_(`UPDATE music_albums SET art_path=? WHERE id=?`, other, albumID)
	// Small already: sent as it is, and it may be kept.
	if rec := get(album+"?size=tv", ""); !bytes.Equal(rec.Body.Bytes(), small) || rec.Header().Get("Cache-Control") != "private, max-age=86400" {
		t.Errorf("a small cover for a TV: %d bytes, %v", rec.Body.Len(), rec.Header())
	}

	// A file that can't be shrunk is sent as it is, and not kept.
	broken := bytes.Repeat([]byte("not a picture "), 10000)
	if err := os.WriteFile(other, broken, 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get(album+"?size=tv", ""); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), broken) || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("a broken cover for a TV: %d, %d bytes, %v", rec.Code, rec.Body.Len(), rec.Header())
	}
}
