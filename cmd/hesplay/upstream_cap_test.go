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
