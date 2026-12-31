package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"hespera"
	"hespera/internal/config"
	"hespera/internal/photoscan"
)

// TestBlockedHEICSaysWhy: iPhone pictures an old ffmpeg can't open say so on
// Home Media and in the viewer, from what the thumbnail job recorded, and only
// then.
func TestBlockedHEICSaysWhy(t *testing.T) {
	db := openTestDB(t)
	dir := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	seedPhotos(t, h, [][3]string{
		{"photo", "2020-01-01 10:00:00", "."}, // 1 heic, failed
		{"photo", "2020-01-02 10:00:00", "."}, // 2 heif, failed
		{"photo", "2020-01-03 10:00:00", "."}, // 3 heic, fine
		{"photo", "2020-01-04 10:00:00", "."}, // 4 jpg, failed
	})
	for id, v := range map[int][2]string{1: {"heic", "unavailable"}, 2: {"heif", "unavailable"}, 3: {"heic", "/x.webp"}, 4: {"jpg", "unavailable"}} {
		if _, err := db.Exec("UPDATE photos SET container=?, thumb_path=? WHERE id=?", v[0], v[1], id); err != nil {
			t.Fatal(err)
		}
	}
	record := func(v string) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO app_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
			photoscan.ThumbStateKey(1), v); err != nil {
			t.Fatal(err)
		}
	}
	const cant = "can&#39;t be shown"
	page := func(path string) string {
		t.Helper()
		_, body := getPage(t, h, path)
		return strings.ReplaceAll(body, "can't be shown", cant)
	}

	record("2 7.1.1")
	for _, p := range []string{"/photos", "/photos/view?id=1"} {
		if strings.Contains(page(p), cant) {
			t.Fatalf("%s blames ffmpeg 7.1.1", p)
		}
	}

	record("2 6.1.1-3ubuntu5")
	for _, p := range []string{"/photos", "/photos?tab=date", "/photos?tab=folders"} {
		body := page(p)
		if !strings.Contains(body, "2 iPhone pictures (HEIC) "+cant+": ffmpeg 6.1.1 is too old. Install ffmpeg 7 or newer") {
			t.Fatalf("%s does not say why the HEIC pictures are missing", p)
		}
	}
	if strings.Contains(page("/photos?tab=videos"), cant) {
		t.Fatal("the Videos tab talks about pictures")
	}
	view := page("/photos/view?id=1")
	if !strings.Contains(view, "This iPhone picture (HEIC) "+cant+": ffmpeg 6.1.1 is too old.") ||
		strings.Contains(view, "/photos/full/1") || strings.Contains(view, "/photos/slideshow") {
		t.Fatal("the viewer shows a broken image, or offers a slideshow, for a blocked HEIC")
	}
	for _, id := range []string{"3", "4"} {
		if v := page("/photos/view?id=" + id); strings.Contains(v, cant) || !strings.Contains(v, "/photos/full/"+id) {
			t.Fatalf("photo %s lost its image", id)
		}
	}
	show := page("/photos/slideshow")
	if strings.Contains(show, `"id":1,`) || strings.Contains(show, `"id":2,`) || !strings.Contains(show, `"id":3,`) || !strings.Contains(show, `"id":4,`) {
		t.Fatal("the slideshow's list is not the pictures that can be shown")
	}

	record("2 none")
	if !strings.Contains(page("/photos"), cant+": ffmpeg isn") {
		t.Fatal("no ffmpeg at all is not said")
	}

	if rr := postForm(t, h.Router(), "/libraries/delete", url.Values{"id": {"1"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("delete library = %d", rr.Code)
	}
	var left int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_settings WHERE key=?", photoscan.ThumbStateKey(1)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("deleted library's note is still there (%d, %v)", left, err)
	}
}
