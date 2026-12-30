package web

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/webcams"
)

// fakeCamList stands in for one list-only source (volcanoes, a state's roads).
type fakeCamList struct {
	mu    sync.Mutex
	cams  []webcams.Cam
	calls int
}

func (f *fakeCamList) Cams(ctx context.Context) ([]webcams.Cam, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.cams, nil
}

// withCamLists gives every list-only source a fake, so no test reaches a
// real host; it returns them by source key.
func withCamLists(h *Handler) map[string]*fakeCamList {
	fakes := map[string]*fakeCamList{
		"volcanoes": {cams: []webcams.Cam{
			{Source: "volcanoes", ID: "akutan_aksd", Title: "Akutan [AKS, 720 ft]", Park: "Akutan", Group: "Akutan", States: "AK",
				Agency: "Alaska Volcano Observatory", PageURL: webcams.VolcanoesURL,
				Image: "https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/akutan_aksd/current.jpg",
				Photo: "https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/akutan_aksd/current-medium.jpg"},
			{Source: "volcanoes", ID: "kilauea-b1-cam", Title: "Kilauea (B1)", Park: "Kilauea", Group: "Kilauea", States: "HI",
				Agency: "Hawaiian Volcano Observatory", PageURL: webcams.VolcanoesURL,
				Image: "https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/kilauea-b1-cam/current.jpg"},
		}},
		"ca": {cams: []webcams.Cam{
			{Source: "ca", ID: "d4-tv102i580westofsr24", Title: "I-580: West of SR-24", Park: "Oakland", Group: "I-580",
				Description: "Alameda County. Looking west.", PageURL: webcams.CaltransURL,
				Image: "https://cwwp2.dot.ca.gov/data/d4/cctv/image/tv102i580westofsr24/tv102i580westofsr24.jpg"},
			{Source: "ca", ID: "d3-x", Title: "I-80: Sacramento", Park: "Sacramento", Group: "I-80", PageURL: webcams.CaltransURL,
				Image: "https://cwwp2.dot.ca.gov/data/d3/cctv/image/x/x.jpg"},
			{Source: "ca", ID: "d4-y", Title: "SR-84: Vallecitos Road", Park: "Pleasanton", Group: "SR-84", PageURL: webcams.CaltransURL,
				Image: "https://cwwp2.dot.ca.gov/data/d4/cctv/image/y/y.jpg"},
		}},
		"or": {cams: []webcams.Cam{
			{Source: "or", ID: "497", Title: "I-205 at Powell", Park: "I-205", Group: "I-205", PageURL: webcams.TripCheckURL,
				Image: "https://tripcheck.com/RoadCams/cams/i205powl_pid497.jpg"},
		}},
		"wa": {cams: []webcams.Cam{
			{Source: "wa", ID: "8310", Title: "I-90 at MP 220: US 395 Interchange @ Ritzville (1)", Park: "I-90", Group: "I-90",
				PageURL: webcams.WSDOTURL, Image: "https://images.wsdot.wa.gov/rweather/Ritzville.jpg"},
		}},
	}
	h.camListSrc = map[string]camLister{}
	for k, f := range fakes {
		h.camListSrc[k] = f
	}
	return fakes
}

// The first visit to Webcams asks every source once, side by side, and has
// no tab per source; every folder level is pills, never a picture.
func TestWebcamsAskEverySourceOnceAndShowFoldersAsPills(t *testing.T) {
	h, nps := newWebcamsHandler(t, t.TempDir())
	wf := h.weatherCamSrc.(*fakeWeatherCams)
	for _, u := range []string{"/webcams", "/webcams?state=CA", "/webcams?state=CA&src=ca", "/webcams?state=AK&src=volcanoes"} {
		code, body := getPage(t, h, u)
		if code != http.StatusOK || !strings.Contains(body, `class="webcam-pills"`) || strings.Contains(body, "band-album-card") ||
			strings.Contains(body, `aria-label="Webcam source"`) {
			t.Fatalf("%s (%d) isn't pills", u, code)
		}
	}
	if nps.listCalls != 1 || wf.calls != 1 {
		t.Fatalf("the parks were asked %d times, the weather %d", nps.listCalls, wf.calls)
	}
	for k, f := range h.camListSrc {
		if f := f.(*fakeCamList); f.calls != 1 {
			t.Fatalf("%s was asked %d times", k, f.calls)
		}
	}
}

// Volcanoes are a source in each state that has them: a pill per volcano, a
// volcano lists its cameras, a camera's page names the observatory and
// climbs through its state.
func TestVolcanoCams(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	_, body := getPage(t, h, "/webcams?state=HI")
	if !strings.Contains(body, `href="/webcams?src=volcanoes&amp;state=HI"`) || strings.Contains(body, `src=nps`) {
		t.Fatal("Hawaii's pills")
	}
	_, body = getPage(t, h, "/webcams?state=AK&src=volcanoes")
	for _, want := range []string{"Volcanoes in Alaska", "1 camera in 1 volcano</span>", `href="/webcams?src=volcanoes&amp;state=AK&amp;volcano=Akutan"`, "U.S. Geological Survey"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(body, "Kilauea") {
		t.Fatal("Hawaii's volcano is in Alaska")
	}
	_, body = getPage(t, h, "/webcams?state=HI&src=volcanoes&volcano=Kilauea")
	if !strings.Contains(body, "Kilauea (B1)") || !strings.Contains(body, "1 camera") ||
		!strings.Contains(body, `href="/webcams/view?id=kilauea-b1-cam&amp;src=volcanoes&amp;state=HI&amp;volcano=Kilauea"`) {
		t.Fatal("the volcano folder doesn't list its cameras")
	}
	code, body := getPage(t, h, "/webcams/view?src=volcanoes&id=kilauea-b1-cam")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{`data-webcam-live="https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/kilauea-b1-cam/current.jpg"`,
		`data-webcam-refresh="120"`, "Camera: Hawaiian Volcano Observatory.", `<a href="/webcams?state=HI">Hawaii</a>`,
		`<a href="/webcams?src=volcanoes&amp;state=HI">Volcanoes</a>`, `<a href="/webcams?src=volcanoes&amp;state=HI&amp;volcano=Kilauea">Kilauea</a>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if _, err := os.Stat(h.webcamListPath(webcamSourceFor("volcanoes"))); err != nil {
		t.Fatalf("the volcano list wasn't kept: %v", err)
	}
}

// A state's roads open on a pill per road in a driver's order (I-80 before
// I-580, though "I-580" sorts first as text); a road lists its cameras; a
// search finds a place; a camera's page shows its listed picture.
func TestRoadCams(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	_, body := getPage(t, h, "/webcams?state=CA&src=ca&by=road")
	folder := func(road string) int {
		return strings.Index(body, `href="/webcams?road=`+road+`&amp;src=ca&amp;state=CA"`)
	}
	i80, i580, sr84 := folder("I-80"), folder("I-580"), folder("SR-84")
	if i80 < 0 || i580 < 0 || sr84 < 0 || !(i80 < i580 && i580 < sr84) {
		t.Fatalf("road order: I-80 %d, I-580 %d, SR-84 %d", i80, i580, sr84)
	}
	if !strings.Contains(body, "Roads in California") || !strings.Contains(body, "3 cameras in 3 roads") || !strings.Contains(body, "Caltrans") {
		t.Fatal("California's roads are missing their heading, count or credit")
	}
	if _, body = getPage(t, h, "/webcams?state=CA&src=ca&road=I-580"); !strings.Contains(body, "1 camera") || !strings.Contains(body, "West of SR-24") ||
		strings.Contains(body, "Vallecitos") {
		t.Fatal("the road folder doesn't list just its cameras")
	}
	if _, body = getPage(t, h, "/webcams?state=CA&src=ca&q=pleasanton"); !strings.Contains(body, "Vallecitos") || !strings.Contains(body, "1 camera") {
		t.Fatal("search didn't find a camera by its place")
	}
	if code, _ := getPage(t, h, "/webcams?state=OR&src=ca"); code != http.StatusNotFound {
		t.Fatalf("California's roads in Oregon answered %d", code)
	}
	code, body := getPage(t, h, "/webcams/view?src=or&id=497")
	if code != http.StatusOK || !strings.Contains(body, `data-webcam-live="https://tripcheck.com/RoadCams/cams/i205powl_pid497.jpg"`) ||
		!strings.Contains(body, "TripCheck") || !strings.Contains(body, `<a href="/webcams?state=OR">Oregon</a>`) {
		t.Fatalf("Oregon camera page %d: %s", code, body)
	}
	// An id from another state is not this state's.
	if code, _ := getPage(t, h, "/webcams/view?src=wa&id=497"); code != http.StatusNotFound {
		t.Fatalf("a foreign id answered %d", code)
	}
}

// WSDOT grants display on condition of its own attribution wording
// ("Use of travel information", read 2026-12-10), so every page showing its
// pictures says exactly that: its roads, and a search that finds them.
func TestWSDOTAttribution(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	for _, u := range []string{"/webcams?state=WA&src=wa&road=I-90", "/webcams?q=ritzville"} {
		if _, body := getPage(t, h, u); !strings.Contains(body, "Camera image provided by WSDOT.") || !strings.Contains(body, "Ritzville") {
			t.Fatalf("%s doesn't carry WSDOT's attribution", u)
		}
	}
}

// Inside a source, its state's row of sources stays above it, where the
// state's page has it: the page's own pill marked and leading back to the
// state, the others one click away (Dan, 2026-12-10).
func TestStateSourceRowInsideASource(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	for _, u := range []string{"/webcams?state=CA&src=ca", "/webcams?state=CA&src=ca&road=I-80", "/webcams?state=CA&src=ca&q=pleasanton", "/webcams?state=CA&src=nps"} {
		_, body := getPage(t, h, u)
		parks := strings.Index(body, `class="webcam-pill" href="/webcams?src=nps&amp;state=CA"`)
		roads := strings.Index(body, `class="webcam-pill" href="/webcams?src=ca&amp;state=CA"`)
		back := strings.Index(body, `class="webcam-pill active" href="/webcams?state=CA" aria-current="page"`)
		heading := strings.Index(body, `<h2 class="section-title">California <span class="free-count">4 cameras</span>`)
		if heading < 0 || back < heading {
			t.Fatalf("%s: no California row above the page (%d, %d)", u, heading, back)
		}
		inRoads := strings.Contains(u, "src=ca")
		if inRoads && (parks < heading || roads >= 0 || !strings.Contains(body[back:], ">Roads <")) {
			t.Fatalf("%s: the row should offer the parks and mark Roads", u)
		}
		if !inRoads && (roads < heading || parks >= 0 || !strings.Contains(body[back:], ">National parks <")) {
			t.Fatalf("%s: the row should offer the roads and mark the parks", u)
		}
	}
	// The state's own page has the row once, nothing marked.
	if _, body := getPage(t, h, "/webcams?state=CA"); strings.Contains(body, "webcam-pill active") || strings.Count(body, `class="webcam-pills"`) != 1 {
		t.Fatal("the state's page")
	}
}

// A source that can't be read leaves the row of a page inside another
// source without a note: only the page's own source speaks.
func TestStateSourceRowWhileParksAreBusy(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.busy, f.busyWait = true, time.Hour
	_, body := getPage(t, h, "/webcams?state=AK&src=weather")
	if strings.Contains(body, "an hour") || strings.Contains(body, `src=nps`) || !strings.Contains(body, `href="/webcams?src=volcanoes&amp;state=AK"`) {
		t.Fatal("the weather page inside Alaska while the parks are busy")
	}
	if _, body := getPage(t, h, "/webcams?state=AK&src=nps"); !strings.Contains(body, "an hour") {
		t.Fatal("the parks' own page doesn't say they're busy")
	}
}
