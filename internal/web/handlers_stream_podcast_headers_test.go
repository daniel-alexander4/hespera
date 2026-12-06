package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// ctFetcher is fakeFetcher with the upstream Content-Type under the test's control.
type ctFetcher struct {
	*fakeFetcher
	ct string
}

func (f ctFetcher) Get(ctx context.Context, rawURL, rangeHdr string) (*http.Response, error) {
	resp, err := f.fakeFetcher.Get(ctx, rawURL, rangeHdr)
	if err != nil {
		return nil, err
	}
	resp.Header.Del("Content-Type")
	if f.ct != "" {
		resp.Header.Set("Content-Type", f.ct)
	}
	return resp, nil
}

// TestStreamEpisodeServesOnlyMediaTypes: the proxy serves an enclosure host's
// bytes from Hespera's origin, so a type the browser would render must never
// pass through — a direct navigation to /stream/episode/{id} would run the
// host's script here. Media types pass; everything else is octet-stream, and
// the response carries a sandbox CSP and nosniff whatever the type.
func TestStreamEpisodeServesOnlyMediaTypes(t *testing.T) {
	cases := []struct{ upstream, want string }{
		{"audio/mpeg", "audio/mpeg"},
		{"audio/x-m4a", "audio/x-m4a"},
		{"video/mp4", "video/mp4"},
		{"application/ogg", "application/ogg"},
		{"application/octet-stream", "application/octet-stream"},
		{"text/html; charset=utf-8", "application/octet-stream"},
		{"image/svg+xml", "application/octet-stream"},
		{"application/xhtml+xml", "application/octet-stream"},
		{"audio/mpeg, text/html", "application/octet-stream"},
		{"", "application/octet-stream"},
	}
	for _, tc := range cases {
		base := &fakeFetcher{feed: sampleFeed(), body: "<html><script>alert(1)</script></html>"}
		h, _ := podcastTestHandler(t, base)
		h.podcasts = ctFetcher{fakeFetcher: base, ct: tc.upstream}
		id, err := h.subscribeFeed(context.Background(), "https://example.com/feed.xml")
		if err != nil {
			t.Fatal(err)
		}
		eps, _ := h.loadEpisodes(context.Background(), id)
		w := httptest.NewRecorder()
		h.streamPodcastEpisode(w, httptest.NewRequest(http.MethodGet, "/stream/episode/"+strconv.FormatInt(eps[0].ID, 10), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%q: status %d", tc.upstream, w.Code)
		}
		if got := w.Header().Get("Content-Type"); got != tc.want {
			t.Errorf("upstream %q served as %q, want %q", tc.upstream, got, tc.want)
		}
		if got := w.Header().Get("Content-Security-Policy"); got != "sandbox; default-src 'none'" {
			t.Errorf("upstream %q: CSP %q, want the sandbox policy", tc.upstream, got)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("upstream %q: nosniff missing", tc.upstream)
		}
	}
}
