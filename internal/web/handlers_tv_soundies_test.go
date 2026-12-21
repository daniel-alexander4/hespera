package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/prelinger"
)

// withSoundies gives h a fake Soundies source holding two films.
func withSoundies(h *Handler) *fakePrelinger {
	s := &fakePrelinger{fakeArchive: &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{}},
		films: []prelinger.Film{
			{ID: "ja-da", Title: "Ja-Da - Henry Levine soundie", Year: "1942"},
			{ID: "soundie_8", Title: `Snader Telescription - "Daddy"`, Year: "1951", Runtime: "0:02:41"},
		}}
	h.soundiesSrc = s
	return s
}

func TestSoundiesSetUpMakesItsOwnLibraryAndContactsNothing(t *testing.T) {
	h, o, p, root := newFreeShowsHandler(t, false)
	s := withSoundies(h)
	code, body := getPage(t, h, "/tv/free?src=soundies")
	if code != 200 || !strings.Contains(body, "jukeboxes") || !strings.Contains(body, filepath.Join(openMediaDir, "Soundies")) {
		t.Fatalf("setup page %d: %s", code, body)
	}
	if len(o.searches)+len(p.searches)+len(s.searches) != 0 {
		t.Fatal("the setup page searched archive.org")
	}
	req := httptest.NewRequest(http.MethodPost, "/tv/free/setup", strings.NewReader(url.Values{"back": {"/tv/free?src=soundies"}, "src": {"soundies"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tv/free?src=soundies" {
		t.Fatalf("setup answered %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	lib, ok, err := h.findOpenLibrary(context.Background(), "soundies", "tv")
	if err != nil || !ok || lib.Root != filepath.Join(root, "Soundies") {
		t.Fatalf("soundies library %+v %v, %v", lib, ok, err)
	}
	if _, ok, _ := h.findOpenLibrary(context.Background(), "prelinger", "tv"); ok {
		t.Fatal("Soundies' Set up made the Archive films library too")
	}
}

func TestSoundiesSearchesOnlyItsOwnSource(t *testing.T) {
	h, _, p, _ := newFreeShowsHandler(t, true)
	s := withSoundies(h)
	if _, err := h.ensureOpenLibrary(context.Background(), "soundies", "tv"); err != nil {
		t.Fatal(err)
	}
	code, body := getPage(t, h, "/tv/free?src=soundies&q=daddy")
	if code != 200 || !strings.Contains(body, "Snader Telescription") || !strings.Contains(body, `name="src" value="soundies"`) {
		t.Fatalf("soundies page %d: %s", code, body)
	}
	if len(s.searches) != 1 || s.searches[0] != "daddy" || len(p.searches) != 0 {
		t.Fatalf("searches: soundies %v, prelinger %v", s.searches, p.searches)
	}
	if !strings.Contains(body, `<h2 class="section-title">Soundies `) || strings.Contains(body, "Prelinger Archives <") {
		t.Fatal("the list isn't headed Soundies")
	}
	// Soundies and Archive films share the card: the archive's frame in a box
	// of its own shape.
	if !strings.Contains(body, `class="band-album-card free-card film-card" data-free-card=`) {
		t.Fatal("a Soundies card isn't a film card")
	}
	if strings.Contains(body, `aria-label="Course source"`) {
		t.Fatal("Soundies shows the course source row")
	}
	// Its Free Resources tab is the one on.
	if !strings.Contains(body, `href="/free/soundies"`) {
		t.Fatal("no Soundies tab in the Free Resources bar")
	}
}

func TestSoundieAddJoinsOneSoundiesShowAndRefusesOtherItems(t *testing.T) {
	h, _, p, root := newFreeShowsHandler(t, true)
	s := withSoundies(h)
	// ja-da's copies are named for the upload, not the identifier.
	s.put("ja-da", iarchive.File{Name: "Ja-Da.mp4", Format: "MPEG4", Source: "original"}, []byte("the 352 MB upload"))
	s.put("ja-da", iarchive.File{Name: "Ja-Da.ia.mp4", Format: "h.264 IA", Source: "derivative"}, clip(t, "ja-da"))
	s.put("soundie_8", iarchive.File{Name: "soundie_8.mp4", Format: "h.264", Source: "derivative"}, clip(t, "soundie_8"))
	for _, id := range []string{"soundie_8", "ja-da"} {
		code, res := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {id}, "src": {"soundies"}})
		if code != 200 || !res.OK || res.State != "added" {
			t.Fatalf("add %s: %d %+v", id, code, res)
		}
	}
	sid := h.localShowNamed(context.Background(), "Soundies")
	got := strings.Join(episodes(t, h, sid), " | ")
	if got != "1942 - Ja-Da - Henry Levine soundie [ja-da].mp4@1 | 1951 - Snader Telescription - Daddy [soundie_8].mp4@2" {
		t.Fatalf("episodes %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Soundies", "1942 - Ja-Da - Henry Levine soundie [ja-da].mp4")); string(b) != string(s.bodies["ja-da/Ja-Da.ia.mp4"]) {
		t.Fatal("the film isn't the archive's h.264 copy")
	}
	if h.localShowNamed(context.Background(), "Prelinger Archives") != "" {
		t.Fatal("a Soundie joined the Prelinger show")
	}
	// A Prelinger film is not a Soundie, and an unknown set is nothing.
	if code, _ := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"Doctorin1946"}, "src": {"soundies"}}); code != http.StatusNotFound {
		t.Fatalf("a Prelinger id as a Soundie answered %d", code)
	}
	if code, _ := postFreeShows(t, h, "/tv/free/film/add", url.Values{"id": {"soundie_8"}, "src": {"ocw"}}); code != http.StatusNotFound {
		t.Fatalf("a course source as a film set answered %d", code)
	}
	if len(p.downloads) != 0 {
		t.Fatalf("Prelinger downloaded %v", p.downloads)
	}
}
