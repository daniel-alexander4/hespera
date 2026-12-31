package opensubtitles

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"hespera/internal/ratelimit"
)

func TestNewNilOnEmptyKey(t *testing.T) {
	if New("", "Some App v1") != nil {
		t.Fatal("New(\"\") should return nil so callers can gate on a nil client")
	}
	if New("abc", "Some App v1") == nil {
		t.Fatal("New with a key should return a client")
	}
	// An empty UA falls back to the registered default, never a blank UA.
	if c := New("abc", ""); c == nil || c.userAgent != defaultUserAgent {
		t.Fatalf("empty UA should default to %q, got %+v", defaultUserAgent, c)
	}
}

func TestSearchParsesResultsAndSkipsFileless(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.String()
		if r.Header.Get("Api-Key") != "k" || r.Header.Get("User-Agent") != "TestApp v1" {
			t.Errorf("missing/incorrect auth headers: %v / %v", r.Header.Get("Api-Key"), r.Header.Get("User-Agent"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"attributes": map[string]any{
					"language": "en", "download_count": 42, "hearing_impaired": false, "release": "GROUP.x264",
					"files": []map[string]any{{"file_id": 999, "file_name": "ep.srt"}},
				}},
				{"attributes": map[string]any{ // no files → skipped
					"language": "en", "release": "no-files", "files": []map[string]any{},
				}},
			},
		})
	}))
	defer srv.Close()

	c := New("k", "TestApp v1")
	c.baseURL = srv.URL

	res, err := c.Search(context.Background(), "1396", 2, 5, "en")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 {
		t.Fatalf("want 1 result (fileless one skipped), got %d", len(res))
	}
	if res[0].FileID != 999 || res[0].DownloadCount != 42 || res[0].Release != "GROUP.x264" {
		t.Fatalf("unexpected result: %+v", res[0])
	}
	for _, want := range []string{"parent_tmdb_id=1396", "season_number=2", "episode_number=5", "languages=en"} {
		if !strings.Contains(gotPath, want) {
			t.Errorf("query missing %q; got %s", want, gotPath)
		}
	}
}

func TestSearchRejectsBadArgs(t *testing.T) {
	c := New("k", "")
	if _, err := c.Search(context.Background(), "", 1, 1, "en"); err == nil {
		t.Error("empty series id should error")
	}
	if _, err := c.Search(context.Background(), "1396", 1, 0, "en"); err == nil {
		t.Error("episode 0 should error")
	}
}

func TestSearchMovieSendsMovieQuery(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.String()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"attributes": map[string]any{
					"language": "en", "release": "GROUP.x264",
					"files": []map[string]any{{"file_id": 777, "file_name": "movie.srt"}},
				}},
			},
		})
	}))
	defer srv.Close()

	c := New("k", "TestApp v1")
	c.baseURL = srv.URL

	res, err := c.SearchMovie(context.Background(), "696506", "en")
	if err != nil {
		t.Fatalf("SearchMovie: %v", err)
	}
	if len(res) != 1 || res[0].FileID != 777 {
		t.Fatalf("unexpected result: %+v", res)
	}
	// A movie search sends a plain tmdb_id + languages, and NEVER the episode params.
	if !strings.Contains(gotPath, "tmdb_id=696506") || !strings.Contains(gotPath, "languages=en") {
		t.Errorf("query missing movie params; got %s", gotPath)
	}
	for _, forbidden := range []string{"parent_tmdb_id", "season_number", "episode_number"} {
		if strings.Contains(gotPath, forbidden) {
			t.Errorf("movie query must not carry %q; got %s", forbidden, gotPath)
		}
	}
}

func TestSearchMovieRejectsEmptyID(t *testing.T) {
	if _, err := New("k", "").SearchMovie(context.Background(), "", "en"); err == nil {
		t.Error("empty movie tmdb id should error")
	}
}

func TestDownloadReturnsLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("want POST, got %s", r.Method)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "\"file_id\":999") {
			t.Errorf("body missing file_id: %s", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://www.opensubtitles.com/download/abc/sub.srt", "file_name": "Show.S01E01.srt", "remaining": 99})
	}))
	defer srv.Close()

	c := New("k", "")
	c.baseURL = srv.URL

	link, fileName, err := c.Download(context.Background(), 999, nil)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if link != "https://www.opensubtitles.com/download/abc/sub.srt" {
		t.Fatalf("unexpected link: %s", link)
	}
	// The web layer pins ffmpeg's demuxer from this name's extension.
	if fileName != "Show.S01E01.srt" {
		t.Fatalf("file name: %q", fileName)
	}
}

func TestNilClientIsNoOp(t *testing.T) {
	var c *OSClient
	if res, err := c.Search(context.Background(), "1", 1, 1, "en"); res != nil || err != nil {
		t.Errorf("nil Search should be a no-op, got %v / %v", res, err)
	}
	if _, _, err := c.Download(context.Background(), 1, nil); err == nil {
		t.Error("nil Download should error (no key configured)")
	}
}

// A login posts the credentials, and only the VIP host name changes where the
// account's downloads go: any other base_url must not steer the token.
func TestLoginAndSignedInDownload(t *testing.T) {
	for _, tc := range []struct {
		baseURL string
		vip     bool
	}{
		{"api.opensubtitles.com", false},
		{"vip-api.opensubtitles.com", true},
		{"evil.example", false},
		{"", false},
	} {
		var hits []string
		serve := func(name string) *httptest.Server {
			return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits = append(hits, name+r.URL.Path+" "+r.Header.Get("Authorization"))
				if r.URL.Path == "/login" {
					var b map[string]string
					_ = json.NewDecoder(r.Body).Decode(&b)
					if b["username"] != "u" || b["password"] != "p" || r.Header.Get("Api-Key") != "k" {
						t.Errorf("login sent %v, key %q", b, r.Header.Get("Api-Key"))
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok", "base_url": tc.baseURL, "user": map[string]any{"allowed_downloads": 20}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"link": "https://www.opensubtitles.com/x", "file_name": "a.srt"})
			}))
		}
		std, vip := serve("std"), serve("vip")
		c := New("k", "")
		c.baseURL, c.vipURL = std.URL, vip.URL
		c.limiter = ratelimit.New(0)
		sess, err := c.Login(context.Background(), "u", "p")
		if err != nil || sess.AllowedDownloads != 20 || sess.VIP != tc.vip {
			t.Fatalf("%q: session %+v, err %v", tc.baseURL, sess, err)
		}
		if _, _, err := c.Download(context.Background(), 1, sess); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Download(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		host := "std"
		if tc.vip {
			host = "vip"
		}
		want := []string{"std/login ", host + "/download Bearer tok", "std/download "}
		if !slices.Equal(hits, want) {
			t.Errorf("%q: requests %q, want %q", tc.baseURL, hits, want)
		}
		std.Close()
		vip.Close()
	}
}

func TestLoginAndDownloadErrors(t *testing.T) {
	status, body := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := New("k", "")
	c.baseURL, c.limiter = srv.URL, ratelimit.New(0)

	var se *StatusError
	status = 401
	if _, err := c.Login(context.Background(), "u", "p"); !errors.As(err, &se) || se.Code != 401 {
		t.Fatalf("login 401: %v", err)
	}
	status, body = 200, `{"status":200}`
	if s, err := c.Login(context.Background(), "u", "p"); err == nil {
		t.Fatalf("a login with no token returned %+v", s)
	}

	var q *QuotaError
	status, body = 406, `{"requests":21,"remaining":-1,"reset_time_utc":"2026-12-31T20:00:00.000Z"}`
	if _, _, err := c.Download(context.Background(), 1, nil); !errors.As(err, &q) || q.ResetAt.Hour() != 20 {
		t.Fatalf("used-up quota: %v", err)
	}
	status, body = 406, `{"remaining":3}`
	if _, _, err := c.Download(context.Background(), 1, nil); errors.As(err, &q) || !errors.As(err, &se) || se.Code != 406 {
		t.Fatalf("406 with downloads left: %v", err)
	}
}

// The key, a password and a token stay on the API's own hosts.
func TestRedirectStaysOnTheAPI(t *testing.T) {
	check := New("k", "").client.CheckRedirect
	for u, ok := range map[string]bool{
		"https://api.opensubtitles.com/api/v1/subtitles": true,
		"https://vip-api.opensubtitles.com/api/v1/login": true,
		"http://api.opensubtitles.com/api/v1/login":      false,
		"https://evil.example/login":                     false,
		"https://api.opensubtitles.com.evil.example/":    false,
	} {
		r := httptest.NewRequest(http.MethodGet, u, nil)
		if err := check(r, []*http.Request{r}); (err == nil) != ok {
			t.Errorf("%s: err %v, want allowed=%v", u, err, ok)
		}
	}
}
