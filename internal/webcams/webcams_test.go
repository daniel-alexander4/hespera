package webcams

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseCamsKeepsActiveCamerasAndRepairsPhotos(t *testing.T) {
	b, err := os.ReadFile("testdata/webcams.json")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseCams(b)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, c := range cams {
		titles = append(titles, c.Title)
	}
	// Alpine Tundra is inactive; the rest are ordered by park (Guadalupe
	// Mountains, Katmai, Yosemite), then title.
	if got := strings.Join(titles, " | "); got != "El Capitan View | Brooks Falls Bearcam | Turtleback Dome & Air Quality" {
		t.Fatalf("cams = %s", got)
	}
	elcap, bear := cams[0], cams[1]
	if !bear.Streaming || bear.Park != "Katmai National Park & Preserve" || bear.States != "AK" {
		t.Fatalf("bearcam = %+v", bear)
	}
	// The API's doubled prefix is gone.
	if !strings.HasPrefix(elcap.Photo, "https://www.nps.gov/common/uploads/") || strings.Count(elcap.Photo, "https://") != 1 {
		t.Fatalf("photo = %q", elcap.Photo)
	}
	if cams[2].Photo != "" {
		t.Fatalf("a camera with no images has photo %q", cams[2].Photo)
	}
	if elcap.PageURL != "https://www.nps.gov/media/webcam/view.htm?id="+elcap.ID {
		t.Fatalf("page = %q", elcap.PageURL)
	}
}

func TestParseLiveReadsThePagesPictureOrVideo(t *testing.T) {
	for name, want := range map[string]Live{
		"still":   {Image: "https://www.nps.gov/featurecontent/ard/webcams/images/yoselarge.jpg"},
		"youtube": {VideoID: "J7ZrIDvqlic"},
	} {
		b, err := os.ReadFile("testdata/view-" + name + ".html")
		if err != nil {
			t.Fatal(err)
		}
		if got := parseLive(string(b)); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	// A picture at an address the browser must not be sent to is no picture.
	page := `<img id="webcamRefreshImage" src="http://192.168.1.197:80/cam.jpg">`
	if got := parseLive(page); got != (Live{}) {
		t.Fatalf("a LAN address: %+v", got)
	}
}

func TestImageURLTakesOnlyNamedWebAddresses(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://www.nps.gov/webcams-gumo/gumo2.jpg":            true,
		"https://volcanoes.usgs.gov/cams/HMcam/images/M.jpg":    true,
		"http://az511.com/map/Cctv/123":                         true,
		"https://usgs-nims-images.s3.amazonaws.com/x/y.jpg?t=1": true,
		"http://192.1681.1.197:80/x.jpg":                        false, // what the list really holds once
		"http://10.0.0.5/x.jpg":                                 false,
		"https://[::1]/x.jpg":                                   false,
		"https://localhost/x.jpg":                               false,
		"https://user:pw@www.nps.gov/x.jpg":                     false,
		"javascript:alert(1)":                                   false,
		"//www.nps.gov/x.jpg":                                   false,
		"https://www.nps.gov:8443/x.jpg":                        false,
		"data:image/png;base64,AAAA":                            false,
		"https://www.nps.gov./x.jpg":                            false,
	} {
		if got := ImageURL(raw) != ""; got != ok {
			t.Errorf("ImageURL(%q) accepted = %v, want %v", raw, got, ok)
		}
	}
}

func TestValidIDTakesBothShapesAndNothingElse(t *testing.T) {
	for id, ok := range map[string]bool{
		"81B464EA-1DD8-B71B-0B367470E91A4A7F":      true,
		"CE843A37-74A2-4408-9176-26A8DCC97294":     true,
		"ce843a37-74a2-4408-9176-26a8dcc97294":     true,
		"CE843A37-74A2-4408-9176-26A8DCC9729":      false,
		"../../etc/passwd":                         false,
		"CE843A37-74A2-4408-9176-26A8DCC97294&x=1": false,
		"": false,
	} {
		if ValidID(id) != ok {
			t.Errorf("ValidID(%q) = %v", id, !ok)
		}
	}
}

// The client asks only its two hosts, sends the key in the header and never in
// the URL (nor to the camera pages), and refuses to follow a redirect anywhere
// else.
func TestClientAsksOnlyThePinnedHosts(t *testing.T) {
	list, _ := os.ReadFile("testdata/webcams.json")
	var gotKey, pageKey string
	var keyInURL bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/webcams":
			gotKey = r.Header.Get("X-Api-Key")
			keyInURL = r.URL.Query().Has("api_key")
			w.Write(list)
		case "/media/webcam/view.htm":
			pageKey = r.Header.Get("X-Api-Key")
			http.Redirect(w, r, "https://elsewhere.example/x", http.StatusFound)
		}
	}))
	defer srv.Close()
	c := NewClient("test", "")
	c.apiBase, c.siteBase = srv.URL, srv.URL
	if cams, err := c.Cams(context.Background()); err != nil || len(cams) != 3 || gotKey != DemoKey {
		t.Fatalf("cams %d, %v, key %q", len(cams), err, gotKey)
	}
	if keyInURL {
		t.Fatal("the key went in the URL")
	}
	if _, err := c.Live(context.Background(), "81B464EA-1DD8-B71B-0B367470E91A4A7F"); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("a redirect off the site was followed: %v", err)
	}
	if pageKey != "" {
		t.Fatal("the key was sent to a camera page")
	}
	if _, err := c.Live(context.Background(), "../x"); err == nil {
		t.Fatal("a bad id reached a request")
	}
}

func TestATooManyRequestsAnswerIsErrBusy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "OVER_RATE_LIMIT", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := NewClient("test", "k")
	c.apiBase = srv.URL
	if _, err := c.Cams(context.Background()); !errors.Is(err, ErrBusy) || RetryAfter(err) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestATooManyRequestsAnswerCarriesItsWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "39159")
		http.Error(w, "OVER_RATE_LIMIT", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := NewClient("test", "k")
	c.apiBase = srv.URL
	if _, err := c.Cams(context.Background()); !errors.Is(err, ErrBusy) || RetryAfter(err) != 39159*time.Second {
		t.Fatalf("err = %v, wait %v", err, RetryAfter(err))
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"":                              0,
		"39159":                         39159 * time.Second,
		" 60 ":                          time.Minute,
		"0":                             0,
		"-5":                            0,
		"soon":                          0,
		"999999":                        0, // past maxRetryAfter
		"36028797018964028":             0, // 2^55+60: × 1e9 wraps to exactly a minute
		"Thu, 10 Dec 2026 14:00:00 GMT": 2 * time.Hour,
		"Thu, 10 Dec 2026 11:00:00 GMT": 0, // already past
		"Sat, 12 Dec 2026 12:00:01 GMT": 0, // past maxRetryAfter
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
