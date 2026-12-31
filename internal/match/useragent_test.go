package match

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"hespera/internal/ratelimit"
)

// MusicBrainz asks for "AppName/version ( contact )" and may refuse an app that
// gives no contact, so the request itself must carry one.
func TestMusicBrainzIsSentAContact(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		w.Write([]byte(`{"artists":[]}`))
	}))
	defer srv.Close()
	c := &MBClient{client: srv.Client(), baseURL: srv.URL, limiter: ratelimit.New(0)}
	if _, err := c.SearchArtistCandidates(context.Background(), "Bing Crosby"); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^hespera/[0-9.]+ \( https://github\.com/[^ ]+/hespera \)$`).MatchString(got) {
		t.Fatalf("User-Agent %q has no contact", got)
	}
}
