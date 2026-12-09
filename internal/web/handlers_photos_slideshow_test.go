package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// slidesIn reads the slideshow page's JSON list and its start index.
func slidesIn(t *testing.T, body string) ([]slide, string) {
	t.Helper()
	const open = `id="slideshowData">`
	i := strings.Index(body, open)
	if i < 0 {
		t.Fatalf("no slideshow data in the page:\n%s", body)
	}
	rest := body[i+len(open):]
	var out []slide
	if err := json.Unmarshal([]byte(rest[:strings.Index(rest, "</script>")]), &out); err != nil {
		t.Fatalf("slideshow data: %v", err)
	}
	start := ""
	if j := strings.Index(body, `data-start="`); j >= 0 {
		start = body[j+len(`data-start="`):]
		start = start[:strings.Index(start, `"`)]
	}
	return out, start
}

func slideIDs(s []slide) []int64 {
	var out []int64
	for _, x := range s {
		out = append(out, x.ID)
	}
	return out
}

func TestSlideshowShowsThePicturesOfOneList(t *testing.T) {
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
	ins := func(lib int64, path, kind, taken, dir string) int64 {
		r, err := h.db.Exec("INSERT INTO photos (library_id, abs_path, kind, container, taken_at, dir_rel) VALUES (?, ?, ?, 'jpg', ?, ?)", lib, path, kind, taken, dir)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	fam1 := ins(ownID, filepath.Join(own, "Beach", "IMG_1.jpg"), "photo", "2019-07-04 12:00:00", "Beach")
	clip := ins(ownID, filepath.Join(own, "Beach", "MOV_1.mp4"), "video", "2020-01-01 09:00:00", "Beach")
	fam2 := ins(ownID, filepath.Join(own, "</script><b>odd.jpg"), "photo", "2026-12-09 11:00:00", ".")
	painting := ins(art.ID, filepath.Join(art.Root, "The Met", "Repose [met-10065].jpg"), "photo", "2026-12-09 10:00:00", "The Met")
	if _, err := h.db.Exec("INSERT INTO art_works (source, source_id, title, artist, date) VALUES ('met', '10065', 'Repose', 'John White Alexander', '1895')"); err != nil {
		t.Fatal(err)
	}

	// The household's list: its pictures, newest first, never a clip and
	// never the museum's work.
	_, body := getPage(t, h, "/photos/slideshow")
	got, start := slidesIn(t, body)
	if ids := slideIDs(got); len(ids) != 2 || ids[0] != fam2 || ids[1] != fam1 {
		t.Fatalf("household slideshow = %v, want [%d %d] (clip %d, painting %d)", ids, fam2, fam1, clip, painting)
	}
	if start != "0" || got[1].When != "July 4, 2019" || got[1].Name != "IMG_1" {
		t.Fatalf("start %q, slide %+v", start, got[1])
	}
	if strings.Contains(body, "data-picked") {
		t.Fatal("a slideshow begun from no picture is marked as begun from one (a shuffle would always start on the first)")
	}
	if strings.Contains(body, "</script><b>odd") {
		t.Fatal("a file name closes the slideshow's script element")
	}

	// The grid's own filter and order carry over, and ?start picks the slide.
	_, body = getPage(t, h, "/photos/slideshow?order=asc&start="+strconv.FormatInt(fam2, 10))
	got, start = slidesIn(t, body)
	if ids := slideIDs(got); len(ids) != 2 || ids[0] != fam1 || start != "1" {
		t.Fatalf("asc from fam2 = %v start %s", ids, start)
	}
	if !strings.Contains(body, `data-start="1" data-picked`) {
		t.Fatal("begun from a picture, the page doesn't say so (a shuffle would start elsewhere)")
	}
	if _, body = getPage(t, h, "/photos/slideshow?start=999999"); strings.Contains(body, "data-picked") {
		t.Fatal("a start that isn't in the list is marked as picked")
	}
	_, body = getPage(t, h, "/photos/slideshow?dir=Beach&tab=videos")
	if ids := slideIDs(mustSlides(t, body)); len(ids) != 1 || ids[0] != fam1 {
		t.Fatalf("Beach folder = %v, want only the picture %d", ids, fam1)
	}
	if !strings.Contains(body, `href="/photos?dir=Beach"`) {
		t.Fatal("Exit doesn't return to the list the slideshow came from")
	}

	// A museum's work: started from it or named by collection, the slideshow
	// is the collection alone, with the credit line and no [key] in the name.
	for _, u := range []string{"/photos/slideshow?start=" + strconv.FormatInt(painting, 10), "/photos/slideshow?coll=art"} {
		_, body = getPage(t, h, u)
		got, _ = slidesIn(t, body)
		if len(got) != 1 || got[0].ID != painting || got[0].Name != "Repose" ||
			got[0].Credit != "John White Alexander. Repose, 1895. The Metropolitan Museum of Art." || got[0].When != "" {
			t.Fatalf("%s = %+v", u, got)
		}
		if !strings.Contains(body, `href="/free/art?tab=added"`) {
			t.Fatalf("%s: Exit doesn't return to Museum art", u)
		}
	}
	// A collection that isn't pictures is not a slideshow of it.
	_, body = getPage(t, h, "/photos/slideshow?coll=books")
	if ids := slideIDs(mustSlides(t, body)); len(ids) != 2 {
		t.Fatalf("coll=books = %v, want the household's pictures", ids)
	}

	// Every way in links it.
	_, body = getPage(t, h, "/photos")
	if !strings.Contains(body, `href="/photos/slideshow"`) {
		t.Fatal("Home Media has no Slideshow button")
	}
	_, body = getPage(t, h, "/photos/view?id="+strconv.FormatInt(fam1, 10))
	if !strings.Contains(body, `href="/photos/slideshow?start=`+strconv.FormatInt(fam1, 10)) {
		t.Fatal("the viewer has no Slideshow from here")
	}
	_, body = getPage(t, h, "/photos/view?id="+strconv.FormatInt(clip, 10))
	if strings.Contains(body, "/photos/slideshow") {
		t.Fatal("a clip's viewer offers a slideshow")
	}
	for _, u := range []string{"/free/art", "/free/art?tab=added"} {
		if _, body = getPage(t, h, u); !strings.Contains(body, `href="/photos/slideshow?coll=art"`) {
			t.Fatalf("%s has no Slideshow button", u)
		}
	}
}

func mustSlides(t *testing.T, body string) []slide {
	t.Helper()
	s, _ := slidesIn(t, body)
	return s
}

func TestSlideshowOfAnEmptyListSaysSo(t *testing.T) {
	h, _ := newArtHandler(t, false)
	_, body := getPage(t, h, "/photos/slideshow")
	if !strings.Contains(body, "No pictures to show here.") || strings.Contains(body, "slideshowData") {
		t.Fatalf("empty slideshow:\n%s", body)
	}
}
