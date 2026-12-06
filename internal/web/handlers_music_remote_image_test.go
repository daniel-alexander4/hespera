package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

// TestFetchRemoteImageGuardsEveryHop: candidate-set membership vouches only for
// the URL the provider listed. A provider host that answers with a redirect
// must not steer the server to a host the image guard refuses (SSRF), and the
// first URL faces the same guard.
func TestFetchRemoteImageGuardsEveryHop(t *testing.T) {
	var innerHits atomic.Int32
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerHits.Add(1)
		_, _ = w.Write([]byte("internal secret"))
	}))
	defer inner.Close()
	var outerHits atomic.Int32
	outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outerHits.Add(1)
		http.Redirect(w, r, inner.URL+"/meta-data", http.StatusFound)
	}))
	defer outer.Close()
	outerHost := mustHost(t, outer.URL)

	orig := remoteImageURLGuard
	defer func() { remoteImageURLGuard = orig }()
	remoteImageURLGuard = func(raw string) error {
		if mustHost(t, raw) == outerHost {
			return nil
		}
		return errors.New("refused host")
	}

	h, _ := newTestHandler(t)
	if _, err := h.fetchRemoteImage(context.Background(), outer.URL+"/art.jpg"); err == nil {
		t.Fatal("a redirect to a refused host was followed")
	}
	if outerHits.Load() != 1 {
		t.Fatalf("provider host hit %d times, want 1", outerHits.Load())
	}
	if innerHits.Load() != 0 {
		t.Fatalf("redirect target reached %d times — the hop was not guarded", innerHits.Load())
	}

	// The first URL is checked too.
	remoteImageURLGuard = func(string) error { return errors.New("refused host") }
	if _, err := h.fetchRemoteImage(context.Background(), outer.URL+"/art.jpg"); err == nil {
		t.Fatal("a refused first URL was fetched")
	}
	if outerHits.Load() != 1 {
		t.Fatalf("a refused first URL reached its host (%d hits)", outerHits.Load())
	}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}
