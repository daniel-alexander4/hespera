package web

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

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

// Every source with a tab has it on every source's page, and each page asks
// only its own source. A source kept in another's folder has no tab, and its
// pages mark its parent's tab.
func TestWebcamSourceTabs(t *testing.T) {
	h, nps := newWebcamsHandler(t, t.TempDir())
	withWeatherCams(h)
	fakes := withCamLists(h)
	for _, src := range webcamSources {
		code, body := getPage(t, h, src.href())
		if code != http.StatusOK {
			t.Fatalf("%s answered %d", src.Key, code)
		}
		for _, other := range webcamSources {
			tab := `class="subtab"`
			if other == src || other == src.parent() {
				tab = `class="subtab active"`
			}
			tab += ` href="` + strings.ReplaceAll(other.href(), "&", "&amp;") + `"`
			if got := strings.Contains(body, tab); got != (other.underKey == "") {
				t.Fatalf("%s's page: tab for %s shown %v", src.Key, other.Key, got)
			}
		}
		cur := src
		if p := src.parent(); p != nil {
			cur = p
		}
		if !strings.Contains(body, `aria-current="page">`+cur.Name) {
			t.Fatalf("%s's page doesn't mark %s's tab", src.Key, cur.Key)
		}
	}
	if nps.listCalls != 1 {
		t.Fatalf("the parks were asked %d times", nps.listCalls)
	}
	for k, f := range fakes {
		if f.calls != 1 {
			t.Fatalf("%s was asked %d times", k, f.calls)
		}
	}
}

// The volcano tab opens on a folder per volcano, a folder lists its cameras,
// and a camera's page shows the listed picture and names the observatory.
func TestVolcanoCams(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	withCamLists(h)
	_, body := getPage(t, h, "/webcams?src=volcanoes")
	for _, want := range []string{"2 cameras in 2 volcanoes", `href="/webcams?src=volcanoes&amp;volcano=Kilauea"`,
		`href="/webcams?src=volcanoes&amp;volcano=Akutan"`, "U.S. Geological Survey"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	_, body = getPage(t, h, "/webcams?src=volcanoes&volcano=Kilauea")
	if !strings.Contains(body, "Kilauea (B1)") || !strings.Contains(body, "1 camera") || strings.Contains(body, "Akutan [AKS") ||
		!strings.Contains(body, `href="/webcams/view?id=kilauea-b1-cam&amp;src=volcanoes&amp;volcano=Kilauea"`) {
		t.Fatal("the volcano folder doesn't list just its cameras")
	}
	code, body := getPage(t, h, "/webcams/view?src=volcanoes&id=kilauea-b1-cam")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{`data-webcam-live="https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/kilauea-b1-cam/current.jpg"`,
		`data-webcam-refresh="120"`, "Camera: Hawaiian Volcano Observatory.", `href="/webcams?src=volcanoes"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if _, err := os.Stat(h.webcamListPath(webcamSourceFor("volcanoes"))); err != nil {
		t.Fatalf("the volcano list wasn't kept: %v", err)
	}
}

// A state's tab opens on a folder per road in a driver's order (I-80 before
// I-580, though "I-580" sorts first as text); a folder lists its road; search
// finds a place; a camera's page shows its listed picture.
func TestRoadCams(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	withCamLists(h)
	_, body := getPage(t, h, "/webcams?src=ca")
	folder := func(road string) int { return strings.Index(body, `href="/webcams?road=`+road+`&amp;src=ca"`) }
	i80, i580, sr84 := folder("I-80"), folder("I-580"), folder("SR-84")
	if i80 < 0 || i580 < 0 || sr84 < 0 || !(i80 < i580 && i580 < sr84) {
		t.Fatalf("road folder order: I-80 %d, I-580 %d, SR-84 %d", i80, i580, sr84)
	}
	if !strings.Contains(body, "3 cameras in 3 roads") || !strings.Contains(body, "Caltrans") {
		t.Fatal("the California page is missing its count or credit")
	}
	if _, body = getPage(t, h, "/webcams?src=ca&road=I-580"); !strings.Contains(body, "1 camera") || !strings.Contains(body, "West of SR-24") ||
		strings.Contains(body, "Vallecitos") {
		t.Fatal("the road folder doesn't list just its cameras")
	}
	if _, body = getPage(t, h, "/webcams?src=ca&q=pleasanton"); !strings.Contains(body, "Vallecitos") || !strings.Contains(body, "1 camera") {
		t.Fatal("search didn't find a camera by its place")
	}
	code, body := getPage(t, h, "/webcams/view?src=or&id=497")
	if code != http.StatusOK || !strings.Contains(body, `data-webcam-live="https://tripcheck.com/RoadCams/cams/i205powl_pid497.jpg"`) ||
		!strings.Contains(body, "TripCheck") {
		t.Fatalf("Oregon camera page %d: %s", code, body)
	}
	// An id from another state is not this state's.
	if code, _ := getPage(t, h, "/webcams/view?src=wa&id=497"); code != http.StatusNotFound {
		t.Fatalf("a foreign id answered %d", code)
	}
}

// WSDOT grants display on condition of its own attribution wording
// ("Use of travel information", read 2026-12-10), so the page says exactly that.
func TestWSDOTAttribution(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	withCamLists(h)
	if _, body := getPage(t, h, "/webcams?src=wa"); !strings.Contains(body, "Camera image provided by WSDOT.") {
		t.Fatal("the Washington page doesn't carry WSDOT's attribution")
	}
}
