package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// lowerUpstreamCap shrinks maxUpstreamJSON for one test, so an oversized answer
// costs a kilobyte rather than 64 MiB.
func lowerUpstreamCap(t *testing.T, n int64) {
	t.Helper()
	orig := maxUpstreamJSON
	maxUpstreamJSON = n
	t.Cleanup(func() { maxUpstreamJSON = orig })
}

// queueOfSize is a valid queue JSON body of roughly n bytes.
func queueOfSize(n int) string {
	return `{"title":"` + strings.Repeat("x", n) + `","tracks":[{"id":1,"title":"t","artist":"A","artistId":7}]}`
}

// The upstream is repointable from the phone (PUT /api/server), so its answers
// are untrusted in size: a hostile or broken server must not be able to make
// hesplay buffer without bound. Both readers of it — getJSON and the browse
// index — refuse a body past the cap, and still accept one under it.
func TestUpstreamJSONIsCapped(t *testing.T) {
	lowerUpstreamCap(t, 1024)
	size := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(queueOfSize(size)))
	}))
	defer srv.Close()
	c := newClient(srv.URL)

	size = 100 // under the cap: the stimulus, so a reader that refuses everything fails
	var q queue
	if err := c.getJSON("/music/queue", nil, &q); err != nil || len(q.Tracks) != 1 {
		t.Fatalf("getJSON under the cap: err=%v tracks=%d, want a decoded queue", err, len(q.Tracks))
	}
	if err := newBrowseIndex().build(srv.URL); err != nil {
		t.Fatalf("browse build under the cap: %v", err)
	}

	size = 4096 // past the cap
	if err := c.getJSON("/music/queue", nil, &q); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("getJSON past the cap: err=%v, want a size refusal", err)
	}
	if err := newBrowseIndex().build(srv.URL); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("browse build past the cap: err=%v, want a size refusal", err)
	}
}

// A non-200 answer's body becomes the error text the CLI and the remote show,
// so it is bounded too — a server answering 500 with a megabyte of HTML must
// not become a megabyte-long error string.
func TestUpstreamErrorTextIsCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("e", 10_000), http.StatusInternalServerError)
	}))
	defer srv.Close()
	err := newClient(srv.URL).getJSON("/music/queue", nil, &queue{})
	if err == nil {
		t.Fatal("a 500 answer was not an error")
	}
	if n := len(err.Error()); n > maxErrorText+64 {
		t.Fatalf("error text is %d bytes, want at most ~%d — the server's body was copied in whole", n, maxErrorText)
	}
	if !strings.Contains(err.Error(), "eee") {
		t.Fatalf("error text %q lost the server's message entirely", err)
	}
}

// The upstream is repointable, so a redirect must not carry hesplay to a
// machine it was not pointed at. One within the same host still works (a proxy
// sending http to https).
func TestUpstreamRedirectsStayOnTheHost(t *testing.T) {
	asked := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Header().Set("X-Hespera", "1.0")
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.Error(w, "router admin page", http.StatusForbidden)
	}))
	defer other.Close()
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/moved") {
			_, _ = w.Write([]byte(queueOfSize(10)))
			return
		}
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	c := newClient(srv.URL)

	if _, err := c.probe(); err == nil {
		t.Error("another machine's health check passed for this one's")
	}
	if err := c.getJSON("/music/queue", nil, &queue{}); err == nil || strings.Contains(err.Error(), "router admin") {
		t.Errorf("getJSON: %v, want a refusal without the other machine's text", err)
	}
	if err := newBrowseIndex().build(srv.URL); err == nil || !strings.Contains(err.Error(), "redirects to another host") {
		t.Errorf("browse build: %v, want a refusal", err)
	}
	if asked != 0 {
		t.Errorf("the other machine was asked %d times", asked)
	}

	target = srv.URL + "/moved"
	if err := c.getJSON("/music/queue", nil, &queue{}); err != nil {
		t.Errorf("a redirect on the same host: %v", err)
	}
}
