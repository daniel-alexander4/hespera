package webcams

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/avo-webcams.json is eight cameras trimmed from AVO's real list
// (2026-12-10) plus one with its picture moved off AVO's server; the clock is
// the moment it was fetched.
var avoNow = time.Unix(1796902616, 0)

func TestWeatherCamsKeepsRecentPublicFAACamerasOnAVOsServer(t *testing.T) {
	b, err := os.ReadFile("testdata/avo-webcams.json")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseWeatherCams(b, avoNow)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cams {
		got = append(got, c.ID+"|"+c.Park)
	}
	// Dropped: akunIsland-N (last picture months ago), chitina-N (not
	// public), akutan_aksd (AVO's own), offsite-N (picture off AVO).
	want := "anchorPoint-N|Anchor Point anchorPoint-NE|Anchor Point anchorPoint-W|Anchor Point homer-NE|Homer"
	if strings.Join(got, " ") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	c := cams[0]
	if c.Source != "weather" || c.States != "AK" || c.PageURL != WeatherCamsURL ||
		c.Image != "https://avo.alaska.edu/ashcam-api/images/anchorPoint-N/current.jpg" ||
		c.Photo != "https://avo.alaska.edu/ashcam-api/images/anchorPoint-N/current-medium.jpg" {
		t.Fatalf("camera: %+v", c)
	}
	if cams[2].Description != "Near Iliamna volcano." || cams[0].Description != "" {
		t.Fatalf("descriptions %q %q", cams[2].Description, cams[0].Description)
	}
}

func TestWeatherCamsRefusesAnUnreadableAnswer(t *testing.T) {
	if _, err := parseWeatherCams([]byte("<html>"), avoNow); err == nil {
		t.Fatal("an unreadable answer parsed")
	}
}

func TestPlace(t *testing.T) {
	for name, want := range map[string]string{
		"Anchor Point - N":     "Anchor Point",
		"Tazlina-Tolsona - SE": "Tazlina-Tolsona",
		"Homer NorthEast":      "Homer",
		"Iliamna sw":           "Iliamna",
		"Lake Clark Pass East": "Lake Clark Pass",
		"Nome":                 "Nome",
		"Akutan [AKS, 720 ft]": "Akutan [AKS, 720 ft]",
		" Cold Bay - W ":       "Cold Bay",
	} {
		if got := Place(name); got != want {
			t.Errorf("Place(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestAVOPicture(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://avo.alaska.edu/ashcam-api/images/x/current.jpg":      true,
		"http://avo.alaska.edu/ashcam-api/images/x/current.jpg":       false,
		"https://avo.alaska.edu:8443/ashcam-api/images/x/current.jpg": false,
		"https://avo.alaska.edu.evil.example/x.jpg":                   false,
		"https://example.com/x.jpg":                                   false,
		"":                                                            false,
	} {
		if got := avoPicture(raw) != ""; got != ok {
			t.Errorf("avoPicture(%q) kept = %v", raw, got)
		}
	}
}

// The client asks only AVO's list and refuses a redirect anywhere else.
func TestAVOClientAsksOnlyItsHost(t *testing.T) {
	list, _ := os.ReadFile("testdata/avo-webcams.json")
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.URL.Query().Get("bounce") != "" {
			http.Redirect(w, r, "https://elsewhere.example/x", http.StatusFound)
			return
		}
		w.Write(list)
	}))
	defer srv.Close()
	c := NewAVOClient("test")
	c.base = srv.URL
	if _, err := c.WeatherCams(context.Background()); err != nil || path != avoListPath {
		t.Fatalf("path %q err %v", path, err)
	}
	c.base = srv.URL + "/?bounce=1&"
	if _, err := c.WeatherCams(context.Background()); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("a redirect off AVO was followed: %v", err)
	}
}
