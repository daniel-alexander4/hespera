package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hespera/internal/classicfilms"
	"hespera/internal/iarchive"
)

// Classic films over the real template, with a fake archive: no test reaches
// archive.org, and no TMDB key is set.

type fakeClassic struct {
	*fakeArchive
	films []classicfilms.Film
}

func (f *fakeClassic) Search(ctx context.Context, q, sort string, n, page int) ([]classicfilms.Film, int, error) {
	f.record(q, sort, page)
	return f.films, max(f.total, len(f.films)), nil
}

func (f *fakeClassic) Lookup(ctx context.Context, id string) (classicfilms.Film, bool, error) {
	for _, c := range f.films {
		if c.ID == id {
			return c, true, nil
		}
	}
	return classicfilms.Film{}, false, nil
}

// newClassicHandler returns the Free Resources folder: films land in its Classic
// Films library, shorts in Classic Films/Shorts.
func newClassicHandler(t *testing.T, withLibrary bool) (*Handler, *fakeClassic, string) {
	t.Helper()
	h, _, _ := newOpenMoviesHandler(t, false)
	if withLibrary {
		if _, err := h.ensureOpenLibrary(context.Background(), "classic", "movies"); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(h.cfg.MediaRoot, openMediaDir)
	fake := &fakeClassic{
		fakeArchive: &fakeArchive{files: map[string][]iarchive.File{}, bodies: map[string][]byte{}},
		films: []classicfilms.Film{
			{ID: "his_girl_friday", Title: "His Girl Friday", Year: "1940", Runtime: "1:31:44", Downloads: 1234567},
			{ID: "3stooges", Title: "Three Stooges", Year: "1936"},
		},
	}
	h.classicSrc = fake
	return h, fake, root
}

func TestClassicFilmsSetupContactsNothingAndComesBack(t *testing.T) {
	h, fake, _ := newClassicHandler(t, false)
	code, body := getPage(t, h, "/movies/free?src=classic")
	if code != http.StatusOK || !strings.Contains(body, `action="/movies/free/setup"`) || !strings.Contains(body, `name="src" value="classic"`) {
		t.Fatalf("setup page: %d, setup form or its source missing", code)
	}
	if len(fake.searches) != 0 {
		t.Fatal("the setup page searched the Internet Archive")
	}
	rec := postForm(t, h.Router(), "/movies/free/setup", map[string][]string{"src": {"classic"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/movies/free?src=classic" {
		t.Fatalf("setup = %d → %q, want back to Classic films", rec.Code, rec.Header().Get("Location"))
	}
}

func TestClassicFilmsPageSearchesAndOffersAdd(t *testing.T) {
	h, fake, _ := newClassicHandler(t, true)
	code, body := getPage(t, h, "/movies/free?src=classic&q=girl+friday")
	if code != http.StatusOK {
		t.Fatalf("page = %d", code)
	}
	if len(fake.searches) != 1 || fake.searches[0] != "girl friday" {
		t.Fatalf("searches = %q", fake.searches)
	}
	for _, want := range []string{
		`action="/movies/free/classic/add"`,
		`name="id" value="his_girl_friday"`,
		`aria-label="Movie source"`,
		`class="subtab active" href="/movies/free?src=classic"`,
		"marked public domain by the people who uploaded them",
		// The archive's 180x124 frame gets a box of its own shape.
		`class="band-album-card free-card film-card" data-free-card="his_girl_friday"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	// The Blender page is the other source, untouched by the search.
	if _, body := getPage(t, h, "/movies/free"); !strings.Contains(body, `class="subtab active" href="/movies/free"`) || strings.Contains(body, "/movies/free/classic/add") {
		t.Fatal("the Blender page shows the classic films")
	}
}

func TestClassicFilmAddSavesTheH264CopyAsAMovie(t *testing.T) {
	h, fake, root := newClassicHandler(t, true)
	fake.put("his_girl_friday", iarchive.File{Name: "his_girl_friday.mpeg", Format: "MPEG2", Source: "original"}, []byte("the MPEG-2 original"))
	fake.put("his_girl_friday", iarchive.File{Name: "his_girl_friday.mp4", Format: "h.264", Source: "derivative"}, clip(t, "hgf"))
	code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "his_girl_friday")
	if code != 200 || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/movie/player?file=") {
		t.Fatalf("add %d %+v", code, res)
	}
	dst := filepath.Join(root, "Classic Films", "His Girl Friday (1940).mp4")
	if b, _ := os.ReadFile(dst); string(b) != string(fake.bodies["his_girl_friday/his_girl_friday.mp4"]) {
		t.Fatal("the film isn't the archive's H.264 copy")
	}
	var title string
	var year int
	if err := h.db.QueryRow("SELECT guessed_title, year FROM movie_files WHERE id=?", res.BookID).Scan(&title, &year); err != nil || title != "His Girl Friday" || year != 1940 {
		t.Fatalf("row %q %d %v", title, year, err)
	}
	if _, body := getPage(t, h, "/movies/free?src=classic"); !strings.Contains(body, "/movie/player?file=") {
		t.Fatal("an added film still offers Add")
	}
	if code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "his_girl_friday"); code != 200 || res.State != "present" || fake.downloadCount() != 1 {
		t.Fatalf("re-add %d %+v, %d downloads", code, res, fake.downloadCount())
	}
}

func TestClassicFilmAddRefusesWhatItShouldNotTake(t *testing.T) {
	h, fake, root := newClassicHandler(t, true)
	// Bytes that aren't the archive's.
	fake.put("his_girl_friday", iarchive.File{Name: "his_girl_friday.mp4", Format: "h.264"}, []byte("the archive's bytes"))
	fake.bodies["his_girl_friday/his_girl_friday.mp4"] = []byte("someone elses bytes")
	if code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "his_girl_friday"); code != http.StatusBadGateway || !strings.Contains(res.Message, "doesn't match") {
		t.Fatalf("bad download answered %d %+v", code, res)
	}
	// Several files the archive gives no lengths for: refused for good, not
	// "try again".
	fake.put("3stooges", iarchive.File{Name: "a.mp4", Format: "h.264"}, []byte("one"))
	fake.put("3stooges", iarchive.File{Name: "b.mp4", Format: "h.264"}, []byte("two"))
	code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "3stooges")
	if code != http.StatusUnprocessableEntity || !res.Final || !strings.Contains(res.Message, "one film from several") {
		t.Fatalf("an item of unknown parts answered %d %+v", code, res)
	}
	// The page remembers: no Add form for it any more, and the reason shown.
	_, body := getPage(t, h, "/movies/free?src=classic")
	// 3stooges is the last card, and its markup is well under 1,500 bytes.
	card := body[strings.Index(body, `data-free-card="3stooges"`):]
	card = card[:min(len(card), 1500)]
	if strings.Contains(card, `name="id" value="3stooges"`) || !strings.Contains(card, "Can't add") || !strings.Contains(card, "one film from several") {
		t.Fatalf("a refused film's card: %s", card)
	}
	// A transient failure is not remembered: his_girl_friday still offers Add.
	if !strings.Contains(body, `name="id" value="his_girl_friday"`) {
		t.Fatal("a failed download was remembered as a refusal")
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "Classic Films")); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
	// Anything outside the filter is never looked at.
	before := fake.downloadCount()
	if code, _ := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "someone_elses_upload"); code != http.StatusNotFound || fake.downloadCount() != before {
		t.Fatalf("an item outside the filter answered %d", code)
	}
}

// An item of shorts (3stooges) becomes a local show, one episode per part, in
// the Classic film shorts TV library made for it (Free Resources/Classic
// Films/Shorts); nothing lands among the films.
func TestClassicFilmAddMakesAShowOfShorts(t *testing.T) {
	h, fake, root := newClassicHandler(t, true)
	fake.put("3stooges", iarchive.File{Name: "3stooges_NewMalice1.mp4", Format: "h.264", Length: "939.49"}, clip(t, "malice"))
	fake.put("3stooges", iarchive.File{Name: "3stooges_NewApants2.mp4", Format: "h.264", Length: "1014.36"}, clip(t, "apants"))
	fake.put("3stooges", iarchive.File{Name: "3stooges_512kb.mp4", Format: "512Kb MPEG4", Length: "1014.3"}, []byte("a lower copy"))
	code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "3stooges")
	if code != 200 || !res.OK || res.State != "added" || !strings.HasPrefix(res.Href, "/tv/series/local-") {
		t.Fatalf("add %d %+v", code, res)
	}
	shorts, ok, err := h.findOpenLibrary(context.Background(), "classic", "tv")
	if err != nil || !ok || shorts.Root != filepath.Join(root, "Classic Films", "Shorts") {
		t.Fatalf("shorts library = %+v %v %v", shorts, ok, err)
	}
	show := filepath.Join(shorts.Root, "Three Stooges")
	for _, name := range []string{"3stooges_NewMalice1.mp4", "3stooges_NewApants2.mp4"} {
		b, _ := os.ReadFile(filepath.Join(show, name))
		if string(b) != string(fake.bodies["3stooges/"+name]) {
			t.Fatalf("%s isn't the archive's part", name)
		}
	}
	if entries, _ := os.ReadDir(show); len(entries) != 2 {
		t.Fatalf("show folder holds %d entries", len(entries))
	}
	sid := strings.TrimPrefix(res.Href, "/tv/series/")
	var n int
	if err := h.db.QueryRow(`SELECT count(*) FROM tv_series_identities WHERE series_id=? AND provider='local' AND status='matched'`, sid).Scan(&n); err != nil || n != 2 {
		t.Fatalf("show %s has %d episodes, %v", sid, n, err)
	}
	// The films' folder holds only the shorts library's own folder.
	if entries, _ := os.ReadDir(filepath.Join(root, "Classic Films")); len(entries) != 1 || entries[0].Name() != "Shorts" {
		t.Fatalf("the films' library got %v", entries)
	}
	_, body := getPage(t, h, "/movies/free?src=classic")
	card := body[strings.Index(body, `data-free-card="3stooges"`):]
	card = card[:min(len(card), 1500)]
	if strings.Contains(card, `name="id" value="3stooges"`) || !strings.Contains(card, `href="`+res.Href+`"`) {
		t.Fatalf("an added show's card: %s", card)
	}
	before := fake.downloadCount()
	if code, res2 := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "3stooges"); code != 200 || res2.State != "present" || res2.Href != res.Href || fake.downloadCount() != before {
		t.Fatalf("re-add %d %+v, %d downloads", code, res2, fake.downloadCount()-before)
	}
}

// One bad part leaves no show at all, and the item can be tried again.
func TestClassicFilmShowIsAllPartsOrNone(t *testing.T) {
	h, fake, _ := newClassicHandler(t, true)
	fake.put("3stooges", iarchive.File{Name: "a.mp4", Format: "h.264", Length: "939.49"}, clip(t, "a"))
	fake.put("3stooges", iarchive.File{Name: "b.mp4", Format: "h.264", Length: "1014.36"}, []byte("the archive's bytes"))
	fake.bodies["3stooges/b.mp4"] = []byte("someone elses bytes")
	code, res := postJSONAdd(t, h, context.Background(), "/movies/free/classic/add", "3stooges")
	if code != http.StatusBadGateway || res.Final || !strings.Contains(res.Message, "b.mp4") {
		t.Fatalf("a bad part answered %d %+v", code, res)
	}
	entries, _ := os.ReadDir(filepath.Join(h.cfg.MediaRoot, "TV", "Classic Films"))
	if len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
	if _, body := getPage(t, h, "/movies/free?src=classic"); !strings.Contains(body, `name="id" value="3stooges"`) {
		t.Fatal("a failed show add stopped offering Add")
	}
}

func TestClassicFilmsBackStaysOnTheTab(t *testing.T) {
	for back, want := range map[string]string{
		"/movies/free?src=classic&page=3": "/movies/free?src=classic&page=3&error=x",
		"https://evil.example/":           "/movies/free?src=classic&error=x",
		"/movies/free?src=classic\r\nX:1": "/movies/free?src=classic&error=x",
		"":                                "/movies/free?src=classic&error=x",
	} {
		if got := moviesFreeClassicBack(back, "x"); got != want {
			t.Errorf("back %q → %q, want %q", back, got, want)
		}
	}
}
