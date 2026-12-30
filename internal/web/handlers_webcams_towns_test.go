package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hespera/internal/webcams"
)

// townCam is a California road camera at a position.
func townCam(id, title, road string, lat, lon float64) webcams.Cam {
	return webcams.Cam{Source: "ca", ID: id, Title: title, Park: "Elsewhere", Group: road, Lat: lat, Lon: lon,
		PageURL: webcams.CaltransURL, Image: "https://cwwp2.dot.ca.gov/data/d4/cctv/image/" + id + "/" + id + ".jpg"}
}

// newTownsHandler is Webcams with California cameras in Oakland (two roads),
// Sacramento (one road) and nowhere.
func newTownsHandler(t *testing.T, dir string) (*Handler, *fakeCamList) {
	t.Helper()
	h, _ := newWebcamsHandler(t, dir)
	f := h.camListSrc["ca"].(*fakeCamList)
	f.cams = []webcams.Cam{
		townCam("oak-580", "West of SR-24", "I-580", 37.82539, -122.27291),
		townCam("oak-580b", "Hills", "I-580", 37.7990, -122.2160),
		townCam("oak-880", "Coliseum", "I-880", 37.7505, -122.2030),
		townCam("sac-80", "Capitol", "US-50", 38.5650, -121.4900),
		townCam("lost", "Nowhere", "I-580", 0, 0),
	}
	return h, f
}

func TestRoadCamsByTown(t *testing.T) {
	h, _ := newTownsHandler(t, t.TempDir())
	_, body := getPage(t, h, "/webcams?state=CA&src=ca")
	at := func(s string) int { return strings.Index(body, s) }
	o, oak := at(`<h3 class="webcam-letter-name">O</h3>`), at(`href="/webcams?src=ca&amp;state=CA&amp;town=Oakland">Oakland <span class="webcam-pill-count">3<`)
	s, sac, other := at(`<h3 class="webcam-letter-name">S</h3>`), at(`town=Sacramento">`), at(`town=other">Other <`)
	if o < 0 || !(o < oak && oak < s && s < sac && sac < other) {
		t.Fatalf("towns under letters: O %d, Oakland %d, S %d, Sacramento %d, Other %d", o, oak, s, sac, other)
	}
	if !strings.Contains(body, "5 cameras in 3 towns") || !strings.Contains(body, "U.S. Census Bureau") ||
		!strings.Contains(body, `href="/webcams?by=road&amp;src=ca&amp;state=CA">By road</a>`) {
		t.Fatal("the towns page is missing its count, credit or switch")
	}

	// A town with two roads opens on them; a road on its cameras.
	_, body = getPage(t, h, "/webcams?state=CA&src=ca&town=oakland")
	if !strings.Contains(body, `href="/webcams?road=I-580&amp;src=ca&amp;state=CA&amp;town=Oakland">I-580 <span class="webcam-pill-count">2<`) ||
		!strings.Contains(body, "3 cameras in 2 roads") || strings.Contains(body, "webcam-card") || strings.Contains(body, "By road</a>") {
		t.Fatal("Oakland doesn't open on its roads")
	}
	_, body = getPage(t, h, "/webcams?state=CA&src=ca&town=Oakland&road=I-580")
	if !strings.Contains(body, "I-580 in Oakland") || !strings.Contains(body, "2 cameras") || strings.Contains(body, "Nowhere") || strings.Contains(body, "Coliseum") {
		t.Fatal("I-580 in Oakland doesn't list just its cameras")
	}
	if p := parentOf(t, h, "/webcams?state=CA&src=ca&town=Oakland&road=I-580"); p != "/webcams?src=ca&state=CA&town=Oakland" {
		t.Fatalf("a road's Back goes to %s", p)
	}

	// A town with one road opens on its cameras, and its camera comes back there.
	_, body = getPage(t, h, "/webcams?state=CA&src=ca&town=Sacramento")
	if !strings.Contains(body, "Capitol") || !strings.Contains(body, "webcam-card") {
		t.Fatal("a one-road town doesn't open on its cameras")
	}
	if p := parentOf(t, h, "/webcams?state=CA&src=ca&town=Sacramento"); p != "/webcams?src=ca&state=CA" {
		t.Fatalf("a town's Back goes to %s", p)
	}
	for _, u := range []string{"town=Fresno", "town=Oakland&road=US-50", "road=I-999"} {
		if code, _ := getPage(t, h, "/webcams?state=CA&src=ca&"+u); code != http.StatusNotFound {
			t.Fatalf("%s answered %d", u, code)
		}
	}
	// Other sources have no towns.
	if code, body := getPage(t, h, "/webcams?state=AK&src=weather&town=Oakland"); code != http.StatusOK || strings.Contains(body, "By town") || strings.Contains(body, "webcam-letter") {
		t.Fatal("the weather cameras offer towns")
	}
}

// Every camera is in exactly one town folder: the pills add up to the list.
func TestEveryRoadCamIsInOneTown(t *testing.T) {
	h, f := newTownsHandler(t, t.TempDir())
	found := map[string]int{}
	for _, u := range []string{"town=Oakland&road=I-580", "town=Oakland&road=I-880", "town=Sacramento", "town=other"} {
		_, body := getPage(t, h, "/webcams?state=CA&src=ca&"+u)
		for _, c := range f.cams {
			if strings.Contains(body, "id="+c.ID+"&") {
				found[c.ID]++
			}
		}
	}
	for _, c := range f.cams {
		if found[c.ID] != 1 {
			t.Errorf("%s is in %d folders", c.ID, found[c.ID])
		}
	}
}

func TestRoadCamsUnderTheirExits(t *testing.T) {
	h, f := newTownsHandler(t, t.TempDir())
	// Two cameras at exit 19: one heading over both.
	f.cams = append(f.cams, townCam("oak-580c", "Another at SR-24", "I-580", 37.82539, -122.27291))
	_, body := getPage(t, h, "/webcams?state=CA&src=ca&road=I-580")
	at := func(s string) int { return strings.Index(body, s) }
	e19, west, none, lost := at(`<h3 class="photo-date-header">Exit 19</h3>`), at("West of SR-24"), at(`<h3 class="photo-date-header">Not near an exit</h3>`), at("Nowhere")
	hills := at(`title="Hills"`)
	if e19 < 0 || !(e19 < west && west < hills && hills < none && none < lost) || strings.Count(body, "photo-date-header") != 3 {
		t.Fatalf("exit 19 %d, its camera %d, the next exit's %d, no exit %d, its camera %d", e19, west, hills, none, lost)
	}
	if strings.Contains(body, "· Exit 19") {
		t.Fatal("a card repeats its heading's exit")
	}
	if !strings.Contains(body, webcams.ExitCredit) || !strings.Contains(body, webcams.ExitCreditURL) {
		t.Fatal("exits shown without OpenStreetMap's credit")
	}
	// A page with no exits has neither headings nor the credit.
	if _, body := getPage(t, h, "/webcams?state=CA&src=ca&town=other"); strings.Contains(body, "photo-date-header") || strings.Contains(body, "OpenStreetMap") {
		t.Fatal("exit words on a page with no exits")
	}
}

func TestRoadCamPageClimbsToWhereItWasOpened(t *testing.T) {
	h, _ := newTownsHandler(t, t.TempDir())
	const base = "/webcams?"
	for _, c := range []struct{ from, id, back string }{
		{"&state=CA&town=Oakland&road=I-580", "oak-580", base + "road=I-580&src=ca&state=CA&town=Oakland"},
		{"&state=CA&town=Sacramento", "sac-80", base + "src=ca&state=CA&town=Sacramento"},
		{"&state=CA&road=I-580", "oak-580", base + "road=I-580&src=ca&state=CA"},
		{"&state=CA&by=road", "oak-580", base + "road=I-580&src=ca&state=CA"},
		{"", "oak-580", base + "road=I-580&src=ca&state=CA&town=Oakland"},
		{"&state=CA&town=Fresno", "oak-580", base + "road=I-580&src=ca&state=CA&town=Oakland"},
		{"", "lost", base + "src=ca&state=CA&town=other"},
	} {
		if p := parentOf(t, h, "/webcams/view?src=ca&id="+c.id+c.from); p != c.back {
			t.Errorf("%s opened from %q: Back goes to %s, want %s", c.id, c.from, p, c.back)
		}
		if code, list := getPage(t, h, c.back); code != http.StatusOK || !strings.Contains(list, "id="+c.id+"&") {
			t.Errorf("%s: its Back (%d) doesn't list it", c.id, code)
		}
	}
	_, body := getPage(t, h, "/webcams/view?src=ca&id=oak-580")
	if !strings.Contains(body, "Oakland · I-580 · near exit 19") || !strings.Contains(body, webcams.ExitCredit) || strings.Contains(body, "Elsewhere") {
		t.Fatal("the camera's page doesn't say where it is")
	}
	if parentOf(t, h, "/webcams?state=CA&src=ca&by=road") != "/webcams?state=CA" {
		t.Fatal("the by-road list's Back")
	}
	if parentOf(t, h, "/webcams?state=CA&src=ca&road=I-580") != "/webcams?by=road&src=ca&state=CA" {
		t.Fatal("a statewide road's Back isn't the by-road list")
	}
}

func TestSearchFindsTownsAndExits(t *testing.T) {
	h, _ := newTownsHandler(t, t.TempDir())
	for q, want := range map[string]string{
		"oakland": "3 cameras", "exit+19": "1 camera", "Oakland+Exit+19B": "1 camera", "oakland+i-880": "1 camera",
		"sacramento+exit+19": "0 cameras", "elsewhere": "1 camera",
	} {
		if _, body := getPage(t, h, "/webcams?state=CA&src=ca&q="+q); !strings.Contains(body, `<span class="free-count">`+want+" for") {
			t.Errorf("%s: not %s", q, want)
		}
	}
	// A search's cards say their exit, there being no headings.
	if _, body := getPage(t, h, "/webcams?q=oakland"); !strings.Contains(body, "Oakland · Exit 19") || !strings.Contains(body, webcams.ExitCredit) {
		t.Fatal("a found camera doesn't say its exit")
	}
}

// failCams is a source that doesn't answer.
type failCams struct{ calls int }

func (f *failCams) Cams(ctx context.Context) ([]webcams.Cam, error) {
	f.calls++
	return nil, errors.New("down")
}

// A list kept before cameras had towns is fetched again on the first visit,
// not a week later; only when that fails is it shown as it is.
func TestOldKeptRoadListIsFetchedAgain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cache", "webcams-ca.json")
	old := func() {
		t.Helper()
		b, err := json.Marshal(map[string]any{"fetched": time.Now(), "cams": []webcams.Cam{townCam("old", "From before", "I-580", 0, 0)}})
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, b, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	old()
	h, f := newTownsHandler(t, dir)
	if _, body := getPage(t, h, "/webcams?state=CA&src=ca"); !strings.Contains(body, "Oakland") || f.calls != 1 {
		t.Fatalf("an old list was kept (%d requests)", f.calls)
	}
	// What was kept is read back by the next process with no request.
	h, f = newTownsHandler(t, dir)
	if _, body := getPage(t, h, "/webcams?state=CA&src=ca"); !strings.Contains(body, "Oakland") || f.calls != 0 {
		t.Fatalf("a new list wasn't kept (%d requests)", f.calls)
	}
	old()
	h, _ = newTownsHandler(t, dir)
	down := &failCams{}
	h.camListSrc["ca"] = down
	if code, body := getPage(t, h, "/webcams?state=CA&src=ca&road=I-580"); code != http.StatusOK || !strings.Contains(body, "From before") || down.calls != 1 {
		t.Fatalf("%d, %d requests: the old list isn't shown when the state doesn't answer", code, down.calls)
	}
}
