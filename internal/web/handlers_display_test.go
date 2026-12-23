package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"hespera/internal/display"
)

// TestDisplayScaleEndpoint pins the auto-scale contract: app mode answers with
// the stubbed class for the window's point; server mode always answers unknown
// (a remote browser must never inherit the server's display class).
func TestDisplayScaleEndpoint(t *testing.T) {
	h, _ := newTestHandler(t)
	h.displayClassAt = func(_ context.Context, x, y int) string {
		if x == 2000 {
			return "tv"
		}
		return "desktop"
	}

	get := func(url string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", url, rec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		return out
	}

	// Server mode (the test handler default): unknown regardless of the stub.
	if got := get("/display/scale?x=2000&y=10")["class"]; got != "" {
		t.Fatalf("server mode class = %q, want unknown", got)
	}
	// …and says it cannot detect, so an Auto browser takes the desktop layout
	// instead of keeping a cached one.
	if got := get("/display/scale?x=2000&y=10")["detects"]; got != false {
		t.Fatalf("server mode detects = %v, want false", got)
	}

	// App mode: the stubbed lookup answers per-point.
	h.appMode = true
	if got := get("/display/scale?x=2000&y=10")["class"]; got != "tv" {
		t.Fatalf("app mode class = %q, want tv", got)
	}
	if got := get("/display/scale?x=5&y=5")["class"]; got != "desktop" {
		t.Fatalf("app mode class = %q, want desktop", got)
	}
	if got := get("/display/scale?x=5&y=5")["detects"]; got != true {
		t.Fatalf("app mode detects = %v, want true", got)
	}

	// Method guard.
	req := httptest.NewRequest(http.MethodPost, "/display/scale", nil)
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", rec.Code)
	}
}

// TestDisplayScreensLoopbackOnly: Settings → This screen lists the server's
// connected screens to a browser on the same machine, and to nobody else — a
// phone on the LAN gets a refusal, not the TV box's screens. The positive half
// runs in the same test so a handler refusing everyone cannot pass.
func TestDisplayScreensLoopbackOnly(t *testing.T) {
	h, _ := newTestHandler(t)
	h.displayList = func(context.Context) ([]display.Display, error) {
		return []display.Display{
			{Name: "HDMI-1", W: 1920, H: 1080, MMW: 1210, MMH: 680}, // xrandr: geometry + size
			{Name: "card1-HDMI-A-1", MMW: 710, MMH: 400},            // EDID fallback: size only
		}, nil
	}
	get := func(remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/display/screens", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, req)
		return rec
	}

	if rec := get("192.168.1.50:5555"); rec.Code != http.StatusForbidden {
		t.Fatalf("LAN request = %d, want 403", rec.Code)
	} else if strings.Contains(rec.Body.String(), "HDMI") {
		t.Fatalf("LAN request was shown the screens: %s", rec.Body)
	}

	rec := get("127.0.0.1:41234")
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback request = %d, want 200", rec.Code)
	}
	var out struct {
		Screens []screenInfo `json:"screens"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := []screenInfo{
		{Name: "HDMI-1", Inches: 54.6, Width: 1920, Height: 1080},
		{Name: "HDMI-A-1", Inches: 32.1},
	}
	if len(out.Screens) != len(want) {
		t.Fatalf("screens = %+v, want %+v", out.Screens, want)
	}
	for i := range want {
		if out.Screens[i] != want[i] {
			t.Errorf("screen %d = %+v, want %+v", i, out.Screens[i], want[i])
		}
	}

	// Method guard.
	req := httptest.NewRequest(http.MethodPost, "/display/screens", nil)
	req.RemoteAddr = "127.0.0.1:41234"
	rec = httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", rec.Code)
	}
}

// TestThisScreenCardRendersScreensOnlyLocally: the settings page carries the
// This screen card for every browser, and its "Screens on this computer" list
// only for one on the server's own machine (the render half of the gate).
var openScreenCard = regexp.MustCompile(`name="settings" open>\s*<summary>\s*<h3>This screen</h3>`)

func TestThisScreenCardRendersScreensOnlyLocally(t *testing.T) {
	h, _ := realTemplateHandler(t)
	page := func(remote string) string {
		req := httptest.NewRequest(http.MethodGet, "/settings?open=screen", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /settings from %s = %d", remote, rec.Code)
		}
		return rec.Body.String()
	}
	lan, local := page("192.168.1.50:5555"), page("127.0.0.1:41234")
	for name, body := range map[string]string{"lan": lan, "local": local} {
		if !strings.Contains(body, `id="this-screen"`) {
			t.Errorf("%s: no This screen card", name)
		}
		if !openScreenCard.MatchString(body) {
			t.Errorf("%s: ?open=screen did not open the card", name)
		}
		for _, v := range []string{"auto", "desktop", "large", "tv"} {
			if !strings.Contains(body, `data-screen-layout="`+v+`"`) {
				t.Errorf("%s: no %s layout button", name, v)
			}
		}
	}
	if strings.Contains(lan, `data-screen="screens"`) {
		t.Error("a LAN browser was offered this computer's screens")
	}
	if !strings.Contains(local, `data-screen="screens"`) {
		t.Error("a browser on this computer was not offered its screens")
	}
}
