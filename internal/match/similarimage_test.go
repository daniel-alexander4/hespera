package match

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hespera/internal/ratelimit"
)

// imageSources fakes fanart.tv, TheAudioDB, MusicBrainz, Wikidata and Commons
// on one server: fanart has a picture for "fan", TheAudioDB for "fan" and
// "adb", MusicBrainz links "wd" to a Wikidata item with a P18, "nowd" to
// nothing, "plainwd" to an item with no P18, and refuses "busy". It records
// every path asked.
func imageSources(t *testing.T) (*Matcher, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		p := r.URL.Path
		switch {
		case p == "/fanart/music/fan":
			_, _ = w.Write([]byte(`{"artistthumb":[{"url":"https://assets.example/fan.jpg"}]}`))
		case strings.HasPrefix(p, "/fanart/"):
			http.NotFound(w, r)
		case p == "/adb/k/artist-mb.php":
			if id := r.URL.Query().Get("i"); id == "adb" || id == "fan" {
				_, _ = w.Write([]byte(`{"artists":[{"strArtistThumb":"https://img.example/adb.jpg"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"artists":null}`))
		case p == "/ws/2/artist/busy":
			w.WriteHeader(http.StatusServiceUnavailable)
		case p == "/ws/2/artist/wd":
			_, _ = w.Write([]byte(`{"id":"wd","name":"W","relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q7"}}]}`))
		case p == "/ws/2/artist/plainwd":
			_, _ = w.Write([]byte(`{"id":"plainwd","name":"P","relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q8"}}]}`))
		case strings.HasPrefix(p, "/ws/2/artist/"):
			_, _ = w.Write([]byte(`{"id":"x","name":"X","relations":[]}`))
		case p == "/wiki/Special:EntityData/Q7.json":
			_, _ = w.Write([]byte(`{"entities":{"Q7":{"claims":{"P18":[{"mainsnak":{"datavalue":{"value":"W face.jpg","type":"string"}}}]}}}}`))
		case p == "/wiki/Special:EntityData/Q8.json":
			_, _ = w.Write([]byte(`{"entities":{"Q8":{"claims":{}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	m := &Matcher{
		mb: &MBClient{
			client: srv.Client(), baseURL: srv.URL + "/ws/2", limiter: ratelimit.New(0),
			wikiClient: srv.Client(), wikiBaseURL: srv.URL, wikidataBaseURL: srv.URL, commonsBaseURL: srv.URL,
		},
		fanart:  &FanartClient{client: srv.Client(), apiKey: "k", baseURL: srv.URL + "/fanart", limiter: ratelimit.New(0)},
		audiodb: &AudioDBClient{client: srv.Client(), apiKey: "k", baseURL: srv.URL + "/adb", limiter: ratelimit.New(0)},
	}
	return m, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func TestResolveArtistImageURL(t *testing.T) {
	for _, tc := range []struct {
		mbid, want string
		wantMB     bool // MusicBrainz was asked
		wantErr    error
	}{
		{"fan", "https://assets.example/fan.jpg", false, nil},
		{"adb", "https://img.example/adb.jpg", false, nil},
		{"wd", "/wiki/Special:FilePath/W%20face.jpg?width=500", true, nil},
		{"plainwd", "", true, nil},
		{"nowd", "", true, nil},
		{"busy", "", true, ErrMBUnavailable},
	} {
		t.Run(tc.mbid, func(t *testing.T) {
			m, seen := imageSources(t)
			got, err := m.ResolveArtistImageURL(context.Background(), tc.mbid)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("err = %v", err)
			}
			if tc.want == "" && got != "" || tc.want != "" && !strings.HasSuffix(got, tc.want) {
				t.Fatalf("got %q, want …%q", got, tc.want)
			}
			asked := false
			for _, p := range seen() {
				if strings.HasPrefix(p, "/ws/2/") {
					asked = true
				}
			}
			if asked != tc.wantMB {
				t.Fatalf("MusicBrainz asked = %v, want %v (paths %v)", asked, tc.wantMB, seen())
			}
		})
	}
}
