package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hespera/internal/config"
)

// TestLayoutReloadsOnUpgrade renders a real page and checks the versioned
// stylesheet is Turbo-tracked: Turbo compares tracked head elements on every
// visit, the tag's ?v= changes with each release, so the first visit after an
// upgrade is a full load. Without it a kiosk that is never reloaded keeps
// running the scripts it booted with (the Pi 5 was on v0.39.11's couch.js under
// a 0.48.1 server, 2026-12-05) — and would never arm the Downloads pickup.
func TestLayoutReloadsOnUpgrade(t *testing.T) {
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t), Version: "9.8.7"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/books/comics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /books/comics = %d", rec.Code)
	}
	want := `<link rel="stylesheet" href="/static/app.css?v=9.8.7" data-turbo-track="reload" />`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("the page head lacks %s", want)
	}
}
