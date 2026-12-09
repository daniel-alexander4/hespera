package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/photoscan"
)

func TestPhotoDeleteRemovesTheFileItsLeftoversAndLandsOnTheNext(t *testing.T) {
	h, _ := newArtHandler(t, true)
	ctx := context.Background()
	router := h.Router()
	art, _, _ := h.findOpenLibrary(ctx, "art", "home_media")
	thumbs := filepath.Join(h.cfg.DataDir, "thumbs", "photos")
	if err := os.MkdirAll(thumbs, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ins := func(lib int64, path, kind, taken string) int64 {
		t.Helper()
		write(path)
		r, err := h.db.Exec("INSERT INTO photos (library_id, abs_path, kind, container, taken_at, dir_rel) VALUES (?, ?, ?, 'jpg', ?, '.')", lib, path, kind, taken)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		names := photoscan.ThumbFileNames(id)
		thumb := filepath.Join(thumbs, names[0])
		write(thumb)
		write(filepath.Join(thumbs, names[1]))
		if _, err := h.db.Exec("UPDATE photos SET thumb_path=? WHERE id=?", thumb, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone := func(p string) bool { _, err := os.Stat(p); return os.IsNotExist(err) }
	met := filepath.Join(art.Root, "The Met")
	older := ins(art.ID, filepath.Join(met, "Wheat Field [met-436535].jpg"), "photo", "2026-12-09 09:00:00")
	repose := ins(art.ID, filepath.Join(met, "Repose [met-10065].jpg"), "photo", "2026-12-09 10:00:00")
	for _, id := range []string{"10065", "436535"} {
		if _, err := h.db.Exec("INSERT INTO art_works (source, source_id, title) VALUES ('met', ?, 't')", id); err != nil {
			t.Fatal(err)
		}
	}

	// The viewer offers it, behind the confirm.
	_, body := getPage(t, h, "/photos/view?id="+strconv.FormatInt(repose, 10))
	if !strings.Contains(body, `action="/photos/delete"`) || !strings.Contains(body, `data-confirm="Delete Repose?"`) {
		t.Fatal("the viewer has no confirmed Delete")
	}

	get := httptest.NewRecorder()
	router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/photos/delete?id=1", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d, want 405", get.Code)
	}

	// Newest first: after Repose comes the older work.
	rec := postForm(t, router, "/photos/delete", url.Values{"id": {strconv.FormatInt(repose, 10)}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/photos/view?id="+strconv.FormatInt(older, 10)+"&deleted=Repose" {
		t.Fatalf("landed on %q, want the next work with the notice", loc)
	}
	names := photoscan.ThumbFileNames(repose)
	if !gone(filepath.Join(met, "Repose [met-10065].jpg")) || !gone(filepath.Join(thumbs, names[0])) || !gone(filepath.Join(thumbs, names[1])) {
		t.Fatal("the file, its thumbnail or its rendition is still there")
	}
	var n int
	h.db.QueryRow("SELECT COUNT(*) FROM photos WHERE id=?", repose).Scan(&n)
	var credits int
	h.db.QueryRow("SELECT COUNT(*) FROM art_works WHERE source='met' AND source_id='10065'").Scan(&credits)
	if n != 0 || credits != 0 {
		t.Fatalf("rows left: photo %d, credit %d", n, credits)
	}
	if gone(filepath.Join(met, "Wheat Field [met-436535].jpg")) {
		t.Fatal("the other work went too")
	}
	_, body = getPage(t, h, "/photos/view?id="+strconv.FormatInt(older, 10)+"&deleted=Repose")
	if !strings.Contains(body, "Deleted “Repose”.") {
		t.Fatal("the next work doesn't say what went")
	}

	// The last of a collection: back to its Added tab, the emptied folder gone.
	rec = postForm(t, router, "/photos/delete", url.Values{"id": {strconv.FormatInt(older, 10)}})
	if loc := rec.Header().Get("Location"); loc != "/free/art?tab=added&deleted=Wheat+Field" {
		t.Fatalf("last one landed on %q", loc)
	}
	if !gone(met) || gone(art.Root) {
		t.Fatal("the emptied museum folder stayed, or the library's own folder went")
	}

	// A household clip: its subtitle sidecar goes with it, and it returns to
	// the list it was deleted from.
	own := filepath.Join(h.cfg.MediaRoot, "Photos")
	res, err := h.db.Exec("INSERT INTO libraries (name, type, root_path) VALUES ('Photos', 'home_media', ?)", own)
	if err != nil {
		t.Fatal(err)
	}
	ownID, _ := res.LastInsertId()
	clip := ins(ownID, filepath.Join(own, "Trip", "MOV_1.mp4"), "video", "2020-01-01 09:00:00")
	write(filepath.Join(own, "Trip", "MOV_1.en.srt"))
	write(filepath.Join(own, "Trip", "keep.jpg"))
	rec = postForm(t, router, "/photos/delete?tab=videos&dir=Trip", url.Values{"id": {strconv.FormatInt(clip, 10)}})
	if loc := rec.Header().Get("Location"); loc != "/photos?dir=Trip&tab=videos&deleted=MOV_1.mp4" {
		t.Fatalf("clip landed on %q", loc)
	}
	if !gone(filepath.Join(own, "Trip", "MOV_1.en.srt")) || gone(filepath.Join(own, "Trip", "keep.jpg")) {
		t.Fatal("the sidecar stayed, or a neighbour went")
	}

	// A row whose file is outside its library: refused, nothing touched.
	outside := filepath.Join(t.TempDir(), "elsewhere.jpg")
	write(outside)
	r2, _ := h.db.Exec("INSERT INTO photos (library_id, abs_path, kind, container, taken_at) VALUES (?, ?, 'photo', 'jpg', '2021-01-01 00:00:00')", ownID, outside)
	bad, _ := r2.LastInsertId()
	rec = postForm(t, router, "/photos/delete", url.Values{"id": {strconv.FormatInt(bad, 10)}})
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/photos/view?id="+strconv.FormatInt(bad, 10)+"&error=") {
		t.Fatalf("refusal landed on %q", loc)
	}
	h.db.QueryRow("SELECT COUNT(*) FROM photos WHERE id=?", bad).Scan(&n)
	if gone(outside) || n != 1 {
		t.Fatal("a refused delete touched the file or the row")
	}
}
