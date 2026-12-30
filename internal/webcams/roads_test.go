package webcams

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// Fixtures are trimmed from each state's answer of 2026-12-10.

func TestParseCaltrans(t *testing.T) {
	b, err := os.ReadFile("testdata/caltrans-d04.json")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseCaltrans(b)
	if err != nil {
		t.Fatal(err)
	}
	// The I-80 camera is out of service.
	if len(cams) != 3 {
		t.Fatalf("got %d cams, want 3: %+v", len(cams), cams)
	}
	c := cams[0]
	want := Cam{
		Source: "ca", ID: "d4-tv102i580westofsr24", Title: "I-580: West of SR-24", Park: "Oakland",
		Description: "Alameda County. Looking west.", Group: "I-580", PageURL: CaltransURL,
		Image: "https://cwwp2.dot.ca.gov/data/d4/cctv/image/tv102i580westofsr24/tv102i580westofsr24.jpg",
		Photo: "https://cwwp2.dot.ca.gov/data/d4/cctv/image/tv102i580westofsr24/tv102i580westofsr24.jpg",
		Lat:   37.82539, Lon: -122.27291,
	}
	if c != want {
		t.Errorf("cam = %+v\nwant  %+v", c, want)
	}
	if cams[1].Title != "SR-84: Vallecitos Road" {
		t.Errorf("title = %q, want the code stripped with no space before --", cams[1].Title)
	}
}

func TestParseCaltransRefusesOffHostPicture(t *testing.T) {
	b := []byte(`{"data":[{"cctv":{"inService":"true","location":{"locationName":"X","route":"I-5"},
		"imageData":{"static":{"currentImageURL":"https://evil.example/data/d4/cctv/image/a/a.jpg"}}}}]}`)
	cams, err := parseCaltrans(b)
	if err != nil || len(cams) != 0 {
		t.Fatalf("cams = %+v, err %v; want none", cams, err)
	}
}

func TestParseTripCheck(t *testing.T) {
	b, err := os.ReadFile("testdata/tripcheck-cctvinventory.json")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseTripCheck(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(cams) != 5 {
		t.Fatalf("got %d cams, want 5", len(cams))
	}
	by := map[string]Cam{}
	for _, c := range cams {
		by[c.ID] = c
	}
	if c := by["497"]; c.Title != "I-205 at Powell" || c.Group != "I-205" || c.Park != "I-205" ||
		c.Image != "https://tripcheck.com/RoadCams/cams/i205powl_pid497.jpg" || c.Description != "" ||
		c.Lat != 45.49769 || c.Lon != -122.56558 {
		t.Errorf("497 = %+v", c)
	}
	// A file name with a space and .JPG is escaped, not dropped.
	if c := by["654"]; c.Image != "https://tripcheck.com/RoadCams/cams/Snake%20River_pid654.JPG" {
		t.Errorf("654 image = %q", c.Image)
	}
	if c := by["2554"]; c.Group != "County roads" || c.Description != partnerNote {
		t.Errorf("county camera = %+v", c)
	}
	if c := by["4129"]; c.Group != "City streets" || c.Description != partnerNote {
		t.Errorf("city camera = %+v", c)
	}
}

// TripCheck spells some roads in lower case ("i-5" beside "I-5", 2026-12-10):
// they are one road.
func TestParseTripCheckFoldsRoadCase(t *testing.T) {
	b := []byte(`{"features":[
		{"attributes":{"filename":"a_pid1.jpg","publishedImageId":1,"route":"I-5   ","title":"I-5 at A"}},
		{"attributes":{"filename":"b_pid2.jpg","publishedImageId":2,"route":"i-5   ","title":"I-5 at B"}}]}`)
	cams, err := parseTripCheck(b)
	if err != nil || len(cams) != 2 {
		t.Fatalf("cams %+v, err %v", cams, err)
	}
	if cams[0].Group != "I-5" || cams[1].Group != "I-5" {
		t.Fatalf("groups %q, %q; want both I-5", cams[0].Group, cams[1].Group)
	}
}

func TestParseWSDOT(t *testing.T) {
	b, err := os.ReadFile("testdata/wsdot-cameras.kml")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseWSDOT(b)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Cam{}
	for _, c := range cams {
		by[c.ID] = c
	}
	// Desert Aire's picture is on webcam.io, not WSDOT's server: left out.
	if len(cams) != 4 || by["10149"].ID != "" {
		t.Fatalf("cams = %+v", cams)
	}
	if c := by["8310"]; c.Group != "I-90" || c.Image != "https://images.wsdot.wa.gov/rweather/Ritzville.jpg" ||
		c.Title != "I-90 at MP 220: US 395 Interchange @ Ritzville (1)" ||
		c.Lat != 47.111128 || c.Lon != -118.399652 || c.Mile != 220 {
		t.Errorf("8310 = %+v", c)
	}
	if c := by["10275"]; c.Group != "SR 18" || c.Mile != 26.1 {
		t.Errorf("10275 group = %q, mile %v", c.Group, c.Mile)
	}
	if c := by["9692"]; c.Group != "Ferries" {
		t.Errorf("ferry group = %q", c.Group)
	}
	if c := by["10147"]; c.Group != otherRoads {
		t.Errorf("airport group = %q", c.Group)
	}
}

func TestRoadLess(t *testing.T) {
	roads := []string{"Other", "SR 18", "US 2", "I-90", "SR 9", "I-5", "Ferries", "US-101", "I-405", "OR217"}
	slices.SortFunc(roads, func(a, b string) int {
		switch {
		case RoadLess(a, b):
			return -1
		case RoadLess(b, a):
			return 1
		}
		return 0
	})
	want := []string{"I-5", "I-90", "I-405", "US 2", "US-101", "SR 9", "SR 18", "OR217", "Ferries", "Other"}
	if !slices.Equal(roads, want) {
		t.Errorf("order = %v, want %v", roads, want)
	}
}

// TestCaltransClientAllDistricts: the client asks for all twelve districts
// and fails the whole list when one fails.
func TestCaltransClientAllDistricts(t *testing.T) {
	var asked atomic.Int32
	var failD atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		var d int
		if _, err := fmt.Sscanf(r.URL.Path, "/data/d%d/cctv/", &d); err != nil {
			http.NotFound(w, r)
			return
		}
		if int32(d) == failD.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		want := fmt.Sprintf("/data/d%d/cctv/cctvStatusD%02d.json", d, d)
		if r.URL.Path != want {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"data":[{"cctv":{"inService":"true","location":{"locationName":"I-5 : Cam %d","route":"I-5"},
			"imageData":{"static":{"currentImageURL":"https://cwwp2.dot.ca.gov/data/d%d/cctv/image/c%d/c%d.jpg"}}}}]}`, d, d, d, d)
	}))
	defer srv.Close()
	c := NewCaltransClient("test")
	c.base, c.hc = srv.URL, srv.Client()
	cams, err := c.Cams(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cams) != 12 || asked.Load() != 12 {
		t.Fatalf("got %d cams from %d requests, want 12 and 12", len(cams), asked.Load())
	}
	failD.Store(7)
	if _, err := c.Cams(context.Background()); err == nil || !strings.Contains(err.Error(), "district 7") {
		t.Fatalf("err = %v, want district 7's failure", err)
	}
}
