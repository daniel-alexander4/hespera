package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHostAllowed(t *testing.T) {
	extra := []string{"media.example.com"}
	cases := []struct {
		host string
		want bool
	}{
		// The attack: a public DNS name the attacker controls.
		{"evil.example", false},
		{"evil.example:8080", false},
		{"evil.example.", false},
		{"EVIL.Example:8080", false},
		{"plex.example.com", false},
		// IP literals: rebinding needs a name.
		{"127.0.0.1:8080", true},
		{"192.168.1.189:8080", true},
		{"[::1]:8080", true},
		{"[fe80::1%25eth0]:8080", true},
		// Loopback names.
		{"localhost:8080", true},
		{"hespera.localhost", true},
		// Single-label names the household uses.
		{"plex:8080", true},
		{"hespera:8080", true},
		{"PLEX", true},
		// Local-only suffixes, any case, trailing dot.
		{"plex.lan", true},
		{"PLEX.local.", true},
		{"tv.home.arpa:8080", true},
		{"box.internal", true},
		// The operator's list, any case or port.
		{"media.example.com", true},
		{"Media.Example.COM:443", true},
		// Not a browser.
		{"", true},
	}
	for _, c := range cases {
		if got := hostAllowed(c.host, extra); got != c.want {
			t.Errorf("hostAllowed(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

// TestHTTPHandlerRefusesForeignHost runs the server's real handler: a
// rebinding page's requests (GET and the shutdown POST) are refused before any
// route sees them, and the same requests under this box's own names are not.
func TestHTTPHandlerRefusesForeignHost(t *testing.T) {
	h, _ := newTestHandler(t)
	srv := h.HTTPHandler()
	send := func(method, path, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Host = host
		if method == http.MethodPost {
			req.Header.Set("Origin", "http://"+host)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	for _, m := range []struct{ method, path string }{{http.MethodGet, "/"}, {http.MethodPost, "/shutdown"}} {
		rec := send(m.method, m.path, "evil.example:8080")
		if rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("%s %s from evil.example = %d, want 421", m.method, m.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "HESPERA_ALLOWED_HOSTS") {
			t.Fatalf("refusal body does not name the setting: %q", rec.Body.String())
		}
	}
	if rec := send(http.MethodGet, "/healthz", "127.0.0.1:8080"); rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz on 127.0.0.1 = %d, want 200", rec.Code)
	}
	if rec := send(http.MethodGet, "/healthz", "plex:8080"); rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz on plex = %d, want 200", rec.Code)
	}
}

func TestHTTPHandlerAllowsConfiguredHosts(t *testing.T) {
	h, _ := newTestHandler(t)
	h.cfg.AllowedHosts = []string{"media.example.com"}
	h.cfg.Listen = "box.example.net:8080"
	srv := h.HTTPHandler()
	for _, host := range []string{"media.example.com", "box.example.net:8080"} {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /healthz on configured host %q = %d, want 200", host, rec.Code)
		}
	}
}

func BenchmarkHostGuardAllowed(b *testing.B) {
	extra := []string{"media.example.com"}
	for i := 0; i < b.N; i++ {
		hostAllowed("plex.lan:8080", extra)
	}
}

func BenchmarkHostGuardIP(b *testing.B) {
	for i := 0; i < b.N; i++ {
		hostAllowed("127.0.0.1:8080", nil)
	}
}
