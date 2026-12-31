package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/config"
	"hespera/internal/webcams"
)

// fakeWebcams stands in for the National Park Service.
type fakeWebcams struct {
	mu        sync.Mutex
	cams      []webcams.Cam
	live      map[string]webcams.Live
	listCalls int
	liveCalls []string
	fail      bool
	busy      bool
	busyWait  time.Duration
}

func (f *fakeWebcams) Cams(ctx context.Context) ([]webcams.Cam, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.busy {
		return nil, webcams.NewBusyError(webcams.ErrBusy, f.busyWait)
	}
	if f.fail {
		return nil, errors.New("down")
	}
	return f.cams, nil
}

func (f *fakeWebcams) Live(ctx context.Context, id string) (webcams.Live, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.liveCalls = append(f.liveCalls, id)
	return f.live[id], nil
}

const (
	camElCap = "9849DE2B-BC23-1110-33CED7C04E8AAF05"
	camBear  = "D32F071A-B8F7-08A4-65F765E8BB714DCF"
	camYose  = "81B464EA-1DD8-B71B-0B367470E91A4A7F"
	camTwo   = "A1B2C3D4-1111-2222-3333-444455556666"
	camNone  = "A1B2C3D4-1111-2222-3333-444455557777"
)

func newWebcamsHandler(t *testing.T, dataDir string) (*Handler, *fakeWebcams) {
	t.Helper()
	h, err := New(Deps{Cfg: config.Config{DataDir: dataDir, MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	f := &fakeWebcams{
		cams: []webcams.Cam{
			{ID: camElCap, Title: "El Capitan View", Park: "Guadalupe Mountains National Park", States: "TX", Photo: "https://www.nps.gov/common/uploads/elcap.jpg", PageURL: "https://www.nps.gov/media/webcam/view.htm?id=" + camElCap},
			{ID: camBear, Title: "Brooks Falls Bearcam", Park: "Katmai National Park & Preserve", States: "AK", Streaming: true, PageURL: "https://www.nps.gov/media/webcam/view.htm?id=" + camBear},
			{ID: camYose, Title: "Turtleback Dome & Air Quality", Park: "Yosemite National Park", States: "CA", Description: "The view west from near Yosemite Valley.", PageURL: "https://www.nps.gov/media/webcam/view.htm?id=" + camYose},
		},
		live: map[string]webcams.Live{
			camYose: {Image: "https://www.nps.gov/featurecontent/ard/webcams/images/yoselarge.jpg"},
			camBear: {VideoID: "J7ZrIDvqlic"},
		},
	}
	h.webcamSrc = f
	withWeatherCams(h)
	withCamLists(h)
	return h, f
}

// The fixtures: 13 cameras in 6 states — Alaska 5 (1 park, 3 FAA weather,
// 1 volcano), California 4 (1 park, 3 roads), Hawaii, Oregon, Texas and
// Washington 1 each.

// pageContent is the page without the shell after it: the menu drawer's logo is
// a picture on every page.
func pageContent(body string) string {
	content, _, _ := strings.Cut(body, "<footer")
	return content
}

func TestWebcamsListsFiltersAndKeepsTheList(t *testing.T) {
	dir := t.TempDir()
	h, f := newWebcamsHandler(t, dir)
	if _, body := getPage(t, h, "/"); f.listCalls != 0 || strings.Contains(body, "Bearcam") {
		t.Fatal("the home page asked the Park Service")
	}
	// Webcams opens on a pill per state, by name, with no pictures.
	code, body := getPage(t, h, "/webcams")
	if code != 200 || !strings.Contains(body, "13 cameras in 6 states and territories") || strings.Contains(body, "band-album-card") || strings.Contains(pageContent(body), "<img") {
		t.Fatalf("states %d: %s", code, body)
	}
	pill := func(body, href string) int { return strings.Index(body, `class="webcam-pill" href="`+href+`"`) }
	ak, ca, hi, tx, wa := pill(body, "/webcams?state=AK"), pill(body, "/webcams?state=CA"), pill(body, "/webcams?state=HI"), pill(body, "/webcams?state=TX"), pill(body, "/webcams?state=WA")
	if ak < 0 || !(ak < ca && ca < hi && hi < tx && tx < wa) || !strings.Contains(body, `>Alaska <span class="webcam-pill-count">5</span>`) {
		t.Fatalf("state pills missing or out of order: %d %d %d %d %d", ak, ca, hi, tx, wa)
	}
	// A state (any case in the URL) is a pill per source with cameras there,
	// in the sources' order, and climbs to Webcams.
	_, body = getPage(t, h, "/webcams?state=ak")
	parks, weather, volc := pill(body, "/webcams?src=nps&amp;state=AK"), pill(body, "/webcams?src=weather&amp;state=AK"), pill(body, "/webcams?src=volcanoes&amp;state=AK")
	if parks < 0 || !(parks < weather && weather < volc) || strings.Contains(body, "Brooks Falls") || strings.Contains(pageContent(body), "<img") ||
		!strings.Contains(body, `>FAA weather <span class="webcam-pill-count">3</span>`) || !strings.Contains(body, "Alaska <span") {
		t.Fatalf("the Alaska pills: %s", body)
	}
	if !strings.Contains(body, `<a href="/webcams">Webcams</a>`) || !strings.Contains(body, `name="state" value="AK"`) {
		t.Fatal("the state doesn't climb to Webcams, or its search leaves it")
	}
	if _, body := getPage(t, h, "/webcams?state=CA"); pill(body, "/webcams?src=ca&amp;state=CA") < 0 || pill(body, "/webcams?src=weather&amp;state=CA") >= 0 {
		t.Fatal("California's pills")
	}
	if code, _ := getPage(t, h, "/webcams?state=ZZ"); code != http.StatusNotFound {
		t.Fatalf("a state with no cameras answered %d", code)
	}
	if code, _ := getPage(t, h, "/webcams?state=TX&src=weather"); code != http.StatusNotFound {
		t.Fatalf("a source with no cameras in the state answered %d", code)
	}
	// The parks in a state are its cameras at once.
	_, body = getPage(t, h, "/webcams?state=AK&src=nps")
	if !strings.Contains(body, "Brooks Falls") || strings.Contains(body, "El Capitan") || !strings.Contains(body, "National parks in Alaska <span") ||
		!strings.Contains(body, `href="/webcams/view?id=`+camBear+`&amp;src=nps&amp;state=AK"`) || !strings.Contains(body, "Live video") {
		t.Fatalf("the parks in Alaska: %s", body)
	}
	if !strings.Contains(body, `<a href="/webcams?state=AK">Alaska</a>`) || !strings.Contains(body, "National Park Service") {
		t.Fatal("the parks don't climb to their state or don't credit the Park Service")
	}
	// Words search every camera, crediting only the sources shown.
	if _, body := getPage(t, h, "/webcams?q=yosemite+valley"); !strings.Contains(body, "Turtleback") || strings.Contains(body, "Brooks") ||
		!strings.Contains(body, "U.S. National Park Service") || strings.Contains(body, "Caltrans") {
		t.Fatal("search doesn't match title, park and description words, or credits sources it didn't show")
	}
	if f.listCalls != 1 {
		t.Fatalf("the list was fetched %d times", f.listCalls)
	}
	// A restart reads the kept list instead of asking again.
	if _, err := os.Stat(h.webcamListPath(webcamSourceFor("nps"))); err != nil {
		t.Fatalf("the list wasn't kept: %v", err)
	}
	h2, f2 := newWebcamsHandler(t, dir)
	if _, body := getPage(t, h2, "/webcams"); !strings.Contains(body, ">Texas <") || f2.listCalls != 0 {
		t.Fatalf("a restart asked again (%d)", f2.listCalls)
	}
}

func TestWebcamsRefreshesAStaleListInTheBackground(t *testing.T) {
	dir := t.TempDir()
	h, f := newWebcamsHandler(t, dir)
	getPage(t, h, "/webcams")
	st := h.webcamStateFor("nps")
	st.mu.Lock()
	st.fetched = time.Now().Add(-webcamSourceFor("nps").maxAge - time.Hour)
	st.mu.Unlock()
	f.mu.Lock()
	f.cams = f.cams[:1]
	f.mu.Unlock()
	// The visit that finds it old is answered from the old list at once.
	if _, body := getPage(t, h, "/webcams"); !strings.Contains(body, "13 cameras") {
		t.Fatal("a stale list wasn't served while it refreshed")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.Lock()
		n, busy := len(st.cams), st.refreshing
		st.mu.Unlock()
		if n == 1 && !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the stale list was never refreshed")
}

func TestWebcamsSaysSoWhenTheParkServiceIsDown(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.fail = true
	// The other sources' states are still there.
	if code, body := getPage(t, h, "/webcams"); code != 200 || !strings.Contains(body, "The National Park Service didn&#39;t answer. Try again in a moment.") ||
		!strings.Contains(body, ">Hawaii <") || strings.Contains(body, ">Texas <") {
		t.Fatalf("down: %d %s", code, body)
	}
}

func TestWebcamsPointsAtAKeyWhenTheDemoKeyIsSpent(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.busy = true
	if _, body := getPage(t, h, "/webcams"); !strings.Contains(body, "Settings → Integrations") || !strings.Contains(body, "Try again later") {
		t.Fatalf("busy: %s", body)
	}
	// And the key the user saves is the one asked with.
	if _, err := h.db.Exec("INSERT INTO app_settings(key, value) VALUES('nps_api_key', ' mine ')"); err != nil {
		t.Fatal(err)
	}
	if got := h.effectiveNPSKey(context.Background()); got != "mine" {
		t.Fatalf("key = %q", got)
	}
}

func TestWebcamPageShowsTheLivePictureAndAsksOnlyForListedCameras(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	code, body := getPage(t, h, "/webcams/view?id="+camYose)
	if code != 200 || !strings.Contains(body, `data-webcam-live="https://www.nps.gov/featurecontent/ard/webcams/images/yoselarge.jpg"`) || !strings.Contains(body, `data-webcam-refresh="60"`) {
		t.Fatalf("still camera %d: %s", code, body)
	}
	if !strings.Contains(body, "The view west from near Yosemite Valley.") || !strings.Contains(body, `<a href="/webcams?state=CA">California</a>`) ||
		!strings.Contains(body, `<a href="/webcams?src=nps&amp;state=CA">National parks</a>`) {
		t.Fatal("no description, or the breadcrumb doesn't climb through its state")
	}
	if !strings.Contains(body, "data-couch-climb") {
		t.Error("a camera's Back doesn't climb to its folder off the TV")
	}
	if _, list := getPage(t, h, "/webcams?state=CA"); strings.Contains(list, "data-couch-climb") {
		t.Error("a list page climbs: its Back should stay the Home shortcut off the TV")
	}
	// The page's answer is kept: a second visit doesn't ask again.
	getPage(t, h, "/webcams/view?id="+camYose)
	if len(f.liveCalls) != 1 {
		t.Fatalf("camera page asked %v", f.liveCalls)
	}
	// Live video plays on nps.gov: the page says so and embeds nothing.
	_, body = getPage(t, h, "/webcams/view?id="+camBear)
	if !strings.Contains(body, "plays on the Park Service") || strings.Contains(body, "youtube") || strings.Contains(body, "data-webcam-live") {
		t.Fatalf("video camera: %s", body)
	}
	// An id the list doesn't hold never reaches a request.
	before := len(f.liveCalls)
	for _, id := range []string{"CE843A37-74A2-4408-9176-26A8DCC97294", "../x", ""} {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/webcams/view?id="+id, nil))
		if rr.Code != http.StatusNotFound {
			t.Errorf("id %q answered %d", id, rr.Code)
		}
	}
	if len(f.liveCalls) != before {
		t.Fatal("an unlisted id reached the Park Service")
	}
}

func TestWebcamsIsAnOpenMediaCollectionWithNoHomeOfItsOwn(t *testing.T) {
	h, _ := newWebcamsHandler(t, t.TempDir())
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/free/webcams", nil))
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/webcams" {
		t.Fatalf("/free/webcams answered %d → %q", rr.Code, rr.Header().Get("Location"))
	}
	if _, body := getPage(t, h, "/free"); !strings.Contains(body, `<a href="/webcams" class="card">`) {
		t.Fatal("the hub has no Webcams tile")
	}
}

// fakeWeatherCams stands in for the Alaska Volcano Observatory's list.
type fakeWeatherCams struct {
	mu    sync.Mutex
	cams  []webcams.Cam
	calls int
}

func (f *fakeWeatherCams) WeatherCams(ctx context.Context) ([]webcams.Cam, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.cams, nil
}

func weatherCam(code, name, volcano string) webcams.Cam {
	c := webcams.Cam{
		Source: "weather", ID: code, Title: name, Park: webcams.Place(name), States: "AK",
		Image:   "https://avo.alaska.edu/ashcam-api/images/" + code + "/current.jpg",
		Photo:   "https://avo.alaska.edu/ashcam-api/images/" + code + "/current-medium.jpg",
		PageURL: webcams.WeatherCamsURL,
	}
	if volcano != "" {
		c.Description = "Near " + volcano + " volcano."
	}
	return c
}

func withWeatherCams(h *Handler) *fakeWeatherCams {
	f := &fakeWeatherCams{cams: []webcams.Cam{
		weatherCam("anchorPoint-N", "Anchor Point - N", ""),
		weatherCam("anchorPoint-W", "Anchor Point - W", "Iliamna"),
		weatherCam("homer-NE", "Homer NorthEast", ""),
	}}
	h.weatherCamSrc = f
	return f
}

// The FAA's weather cameras are a source in Alaska: a pill per place, a
// place lists its cameras, a search stays inside them, and the list is kept;
// an old link to their tab lands there.
func TestWeatherCamsListByPlace(t *testing.T) {
	h, nps := newWebcamsHandler(t, t.TempDir())
	wf := h.weatherCamSrc.(*fakeWeatherCams)
	_, body := getPage(t, h, "/webcams?state=AK&src=weather")
	for _, want := range []string{"FAA weather in Alaska", "3 cameras in 2 places", `class="webcam-pill" href="/webcams?place=Homer&amp;src=weather&amp;state=AK"`,
		">Anchor Point <", "FAA WeatherCams", "Not for flight planning", `<a href="/webcams?state=AK">Alaska</a>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(body, "Brooks Falls") || strings.Contains(pageContent(body), "<img") {
		t.Fatal("the places show a park or a picture")
	}
	_, body = getPage(t, h, "/webcams?state=AK&src=weather&place=anchor+point")
	if !strings.Contains(body, "2 cameras") || strings.Contains(body, "Homer NorthEast") || !strings.Contains(body, "Anchor Point - N") ||
		!strings.Contains(body, `href="/webcams/view?id=anchorPoint-N&amp;place=Anchor&#43;Point&amp;src=weather&amp;state=AK"`) ||
		!strings.Contains(body, `<a href="/webcams?src=weather&amp;state=AK">FAA weather</a>`) {
		t.Fatal("the place folder didn't hold its cameras or climb to FAA weather")
	}
	if code, _ := getPage(t, h, "/webcams?state=AK&src=weather&place=Nowhere"); code != http.StatusNotFound {
		t.Fatalf("an unknown place answered %d", code)
	}
	if _, body = getPage(t, h, "/webcams?state=AK&src=weather&q=iliamna"); !strings.Contains(body, "Anchor Point - W") || !strings.Contains(body, "1 camera") || strings.Contains(body, "Akutan") {
		t.Fatal("the search didn't stay inside the weather cameras")
	}
	if _, err := os.Stat(h.webcamListPath(webcamSourceFor("weather"))); err != nil {
		t.Fatalf("the weather list wasn't kept: %v", err)
	}
	if wf.calls != 1 || nps.listCalls != 1 {
		t.Fatalf("the list was asked %d times, the parks %d", wf.calls, nps.listCalls)
	}
	for from, to := range map[string]string{"/webcams?src=weather": "/webcams?src=weather&state=AK", "/webcams?src=ca&road=I-5": "/webcams?src=ca&state=CA",
		"/webcams?src=volcanoes": "/webcams", "/webcams?src=nps": "/webcams"} {
		rr := httptest.NewRecorder()
		h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, from, nil))
		if rr.Code != http.StatusFound || rr.Header().Get("Location") != to {
			t.Fatalf("%s → %d %q", from, rr.Code, rr.Header().Get("Location"))
		}
	}
	if code, _ := getPage(t, h, "/webcams?src=nope"); code != http.StatusNotFound {
		t.Fatalf("an unknown source answered %d", code)
	}
}

// A weather camera's page shows the picture its list names, reloaded every
// two minutes, with no page request; an id from the other source is 404.
func TestWeatherCamPageShowsTheListedPicture(t *testing.T) {
	h, nps := newWebcamsHandler(t, t.TempDir())
	code, body := getPage(t, h, "/webcams/view?src=weather&id=anchorPoint-W")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{`data-webcam-live="https://avo.alaska.edu/ashcam-api/images/anchorPoint-W/current.jpg"`,
		`data-webcam-refresh="120"`, "Updates every two minutes.", "Near Iliamna volcano.", "Not for flight planning",
		`<a href="/webcams?place=Anchor&#43;Point&amp;src=weather&amp;state=AK">Anchor Point</a>`, "FAA WeatherCams",
		`<a href="/webcams?state=AK">Alaska</a>`, `<a href="/webcams?src=weather&amp;state=AK">FAA weather</a>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if len(nps.liveCalls) != 0 {
		t.Fatalf("a page was read: %v", nps.liveCalls)
	}
	for _, u := range []string{"/webcams/view?src=weather&id=" + camElCap, "/webcams/view?id=anchorPoint-W", "/webcams/view?src=nope&id=anchorPoint-W"} {
		if code, _ := getPage(t, h, u); code != http.StatusNotFound {
			t.Fatalf("%s answered %d", u, code)
		}
	}
}

// A 429 that says how long to wait: the page says that wait, not a guess, and
// nothing is asked again until it is over — unless a new key is saved, which
// has its own limit.
func TestWebcamsWaitOutTheParkServicesRetryAfter(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.busy, f.busyWait = true, 39159*time.Second
	_, body := getPage(t, h, "/webcams")
	if !strings.Contains(body, "wait about 11 hours before asking again") || strings.Contains(body, "an hour") {
		t.Fatalf("busy page: %s", body)
	}
	_, body = getPage(t, h, "/webcams")
	rr := httptest.NewRecorder()
	h.Router().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/webcams/view?id="+camYose, nil))
	if f.listCalls != 1 || !strings.Contains(body, "about 11 hours") || rr.Code != http.StatusBadGateway {
		t.Fatalf("asked %d times while waiting (view %d): %s", f.listCalls, rr.Code, body)
	}
	if err := h.saveAPIKey(context.Background(), "tmdb_api_key", "x"); err != nil {
		t.Fatal(err)
	}
	getPage(t, h, "/webcams")
	if f.listCalls != 1 {
		t.Fatal("another key's save ended the wait")
	}
	f.busy = false
	if err := h.saveAPIKey(context.Background(), "nps_api_key", "mine"); err != nil {
		t.Fatal(err)
	}
	if _, body := getPage(t, h, "/webcams"); f.listCalls != 2 || !strings.Contains(body, ">Texas <") {
		t.Fatalf("a new key didn't ask again (%d): %s", f.listCalls, body)
	}
}

// A 429 with no wait is left alone for webcamBusyDefault.
func TestWebcamsWaitAnHourWhenTheParkServiceSaysNothing(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.busy = true
	getPage(t, h, "/webcams")
	s := h.webcamStateFor("nps")
	s.mu.Lock()
	left := time.Until(s.busyUntil)
	s.mu.Unlock()
	if left < 59*time.Minute || left > webcamBusyDefault {
		t.Fatalf("waiting %v", left)
	}
	if _, body := getPage(t, h, "/webcams"); f.listCalls != 1 || !strings.Contains(body, "wait about an hour") {
		t.Fatalf("second visit asked (%d): %s", f.listCalls, body)
	}
}

func TestAboutWait(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:    "about a minute",
		10 * time.Minute:    "about 10 minutes",
		50 * time.Minute:    "about 50 minutes",
		59 * time.Minute:    "about an hour",
		100 * time.Minute:   "about 2 hours",
		39159 * time.Second: "about 11 hours",
	} {
		if got := aboutWait(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

// An old list isn't refreshed while the source is refusing: the old list is
// served and nothing is asked until the wait is over.
func TestWebcamsDontRefreshWhileTheParkServiceSaysWait(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	getPage(t, h, "/webcams")
	st := h.webcamStateFor("nps")
	st.mu.Lock()
	st.fetched = time.Now().Add(-webcamSourceFor("nps").maxAge - time.Hour)
	st.busyUntil, st.busyCause = time.Now().Add(time.Hour), webcams.ErrBusy
	st.mu.Unlock()
	if _, body := getPage(t, h, "/webcams"); !strings.Contains(body, "13 cameras") {
		t.Fatal("the old list wasn't served")
	}
	time.Sleep(50 * time.Millisecond)
	st.mu.Lock()
	refreshing := st.refreshing
	st.mu.Unlock()
	f.mu.Lock()
	calls := f.listCalls
	f.mu.Unlock()
	if calls != 1 || refreshing {
		t.Fatalf("asked %d times (refreshing %v) while waiting", calls, refreshing)
	}
}

func TestNPSUserAgentLeavesOutTheProjectURL(t *testing.T) {
	if got := npsUserAgent("0.77.2"); got != "Hespera/0.77.2" || strings.Contains(got, "daniel-alexander4") {
		t.Fatalf("User-Agent %q", got)
	}
}

// A park in two states is in both, and its page climbs to the one it was
// opened from; a camera with no state is in Other, listed last.
func TestWebcamFoldersForTwoStatesAndNone(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.cams = append(f.cams,
		webcams.Cam{ID: camTwo, Title: "Lake Mead Overlook", Park: "Lake Mead National Recreation Area", States: "AZ,NV"},
		webcams.Cam{ID: camNone, Title: "Old Faithful"})
	_, body := getPage(t, h, "/webcams")
	wa, other := strings.Index(body, `href="/webcams?state=WA"`), strings.Index(body, `href="/webcams?state=other"`)
	if !strings.Contains(body, "15 cameras in 9 states and territories") || !strings.Contains(body, ">Arizona <") || !strings.Contains(body, ">Nevada <") || wa < 0 || other < wa {
		t.Fatalf("states: %s", body)
	}
	for _, st := range []string{"AZ", "NV"} {
		if _, body := getPage(t, h, "/webcams?src=nps&state="+st); !strings.Contains(body, "Lake Mead Overlook") {
			t.Fatalf("not in %s", st)
		}
	}
	if _, body := getPage(t, h, "/webcams?src=nps&state=other"); !strings.Contains(body, "Old Faithful") || strings.Contains(body, "Lake Mead") {
		t.Fatal("the Other state")
	}
	_, body = getPage(t, h, "/webcams/view?id="+camTwo+"&state=NV")
	if !strings.Contains(body, `<a href="/webcams?state=NV">Nevada</a>`) {
		t.Fatalf("opened from Nevada: %s", body)
	}
	_, body = getPage(t, h, "/webcams/view?id="+camTwo)
	if !strings.Contains(body, `<a href="/webcams?state=AZ">Arizona</a>`) {
		t.Fatal("opened from a search: not its first state")
	}
	_, body = getPage(t, h, "/webcams/view?id="+camNone)
	if !strings.Contains(body, `<a href="/webcams?state=other">Other</a>`) {
		t.Fatal("a camera with no state doesn't climb to Other")
	}
}

// While the Park Service refuses its list, Webcams says so and still shows
// every other source's states and cameras.
func TestOtherSourcesReachableWhileParksAreBusy(t *testing.T) {
	h, f := newWebcamsHandler(t, t.TempDir())
	f.busy, f.busyWait = true, time.Hour
	_, body := getPage(t, h, "/webcams")
	if !strings.Contains(body, "an hour") || !strings.Contains(body, `href="/webcams?state=AK"`) || !strings.Contains(body, "10 cameras") {
		t.Fatal("the other sources aren't offered while the parks are busy")
	}
	if _, body := getPage(t, h, "/webcams?state=AK"); !strings.Contains(body, `href="/webcams?src=weather&amp;state=AK"`) || strings.Contains(body, `href="/webcams?src=nps&amp;state=AK"`) {
		t.Fatal("Alaska while the parks are busy")
	}
	// A state only the parks fill says why it's empty rather than 404.
	if code, body := getPage(t, h, "/webcams?state=TX"); code != http.StatusOK || !strings.Contains(body, "an hour") {
		t.Fatalf("Texas while the parks are busy: %d", code)
	}
}

func TestCountCams(t *testing.T) {
	for n, want := range map[int]string{1: "1 camera", 2: "2 cameras", 999: "999 cameras", 3449: "3,449 cameras", 1234567: "1,234,567 cameras"} {
		if got := countCams(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}
