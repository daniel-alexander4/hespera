package opencourses

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"hespera/internal/iarchive"
)

var sha1Hex = regexp.MustCompile(`^[0-9a-f]{40}$`)

// The lists hold only what an add may fetch: every Yale lecture names an
// archive file with its size and SHA-1, and every CS50 or Stanford lecture is
// a URL on that school's own host. A course's show name is unique across all
// three, since a local show is found by name.
func TestListsNameOnlyTheirSourcesFiles(t *testing.T) {
	host := map[string]string{"cs50": CS50Host, "stanford": StanfordHost}
	shows := map[string]string{}
	if len(Sources) != 3 {
		t.Fatalf("%d sources", len(Sources))
	}
	for _, s := range Sources {
		if len(s.Courses) == 0 {
			t.Errorf("%s lists no course", s.Key)
		}
		keys, folders := map[string]bool{}, map[string]bool{}
		for _, c := range s.Courses {
			where := s.Key + "/" + c.Key
			if c.Key == "" || keys[c.Key] {
				t.Errorf("%s: empty or repeated key", where)
			}
			keys[c.Key] = true
			if folders[c.FolderName()] {
				t.Errorf("%s: folder %q repeated", where, c.FolderName())
			}
			folders[c.FolderName()] = true
			if c.Title == "" || shows[strings.ToLower(c.Title)] != "" {
				t.Errorf("%s: show name %q empty or also %s's", where, c.Title, shows[strings.ToLower(c.Title)])
			}
			shows[strings.ToLower(c.Title)] = where
			if u, err := url.Parse(c.Page); err != nil || u.Scheme != "https" {
				t.Errorf("%s: page %q", where, c.Page)
			}
			if len(c.Lectures) == 0 {
				t.Errorf("%s: no lectures", where)
			}
			prev, names := 0, map[string]bool{}
			for _, l := range c.Lectures {
				if l.N <= prev || l.Title == "" || l.Size <= 0 || l.Size > MaxLectureBytes {
					t.Errorf("%s lecture %d: number, title or size wrong (%+v)", where, l.N, l)
				}
				prev = l.N
				if names[l.FileName(len(c.Lectures))] {
					t.Errorf("%s: file name %q repeated", where, l.FileName(len(c.Lectures)))
				}
				names[l.FileName(len(c.Lectures))] = true
				if s.Key == "yale" {
					if !iarchive.ValidID(c.ArchiveID) || l.File == "" || strings.Contains(l.File, "..") || !sha1Hex.MatchString(l.SHA1) || l.URL != "" {
						t.Errorf("%s lecture %d: not a pinned archive file (%+v)", where, l.N, l)
					}
					continue
				}
				if l.File != "" || c.ArchiveID != "" {
					t.Errorf("%s lecture %d: an archive file in a URL list", where, l.N)
				}
				for _, raw := range []string{l.URL, l.Captions} {
					if raw == "" && raw != l.URL {
						continue // no captions
					}
					u, _ := url.Parse(raw)
					if !Allowed(raw) || u.Host != host[s.Key] {
						t.Errorf("%s lecture %d: %q is not on %s", where, l.N, raw, host[s.Key])
					}
				}
			}
		}
	}
	// CS50 publishes captions for every lecture; the others none.
	for _, s := range Sources {
		for _, c := range s.Courses {
			for _, l := range c.Lectures {
				if (l.Captions != "") != (s.Key == "cs50") {
					t.Errorf("%s/%s lecture %d: captions %q", s.Key, c.Key, l.N, l.Captions)
				}
			}
		}
	}
}

func TestFindAndFileNames(t *testing.T) {
	s, c, ok := Find("stanford", "CS229")
	if !ok || s.Key != "stanford" || c.Title != "Stanford CS229: Machine Learning" {
		t.Fatalf("Find = %v %+v %v", s.Key, c.Title, ok)
	}
	if _, _, ok := Find("stanford", "phil-176"); ok {
		t.Fatal("Find crossed sources")
	}
	if _, _, ok := Find("ocw", "x"); ok {
		t.Fatal("Find took a source that isn't a list")
	}
	l := Lecture{N: 3, Title: "Arrays: and/or Pointers"}
	if got := l.FileName(9); !strings.HasPrefix(got, "03 - Arrays") || !strings.HasSuffix(got, ".mp4") || strings.Contains(got, "/") {
		t.Fatalf("FileName = %q", got)
	}
	if got := (Lecture{N: 7, Title: "x"}).FileName(120); !strings.HasPrefix(got, "007 - ") {
		t.Fatalf("FileName pads to the course's width: %q", got)
	}
}

func TestAllowedIsHttpsOnTheTwoHostsOnly(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://cdn.cs50.net/2025/fall/lectures/0/lecture0-720p.mp4":           true,
		"https://see.stanford.edu/videos/courses/see/CS229/CS229-lecture01.mp4": true,
		"http://cdn.cs50.net/a.mp4":                                             false,
		"https://cdn.cs50.net.example.com/a.mp4":                                false,
		"https://user@cdn.cs50.net/a.mp4":                                       false,
		"https://cdn.cs50.net/a.mp4?u=https://evil":                             false,
		"https://cdn.cs50.net/a.mp4#x":                                          false,
		"https://archive.org/download/OpenYaleCoursePhilosophyOfDeath/x.mp4":    false,
		"https://cdn.cs50.net:8443/a.mp4":                                       false,
	} {
		if got := Allowed(raw); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", raw, got, want)
		}
	}
}

// testClient talks to srv as if it were one of the two hosts.
func testClient(srv *httptest.Server) *Client {
	c := NewClient("test")
	c.hc.Transport = srv.Client().Transport
	c.allowed = func(raw string) bool { return strings.HasPrefix(raw, srv.URL+"/") }
	return c
}

func TestFetchHoldsTheAnswerToItsLengthAndItsHost(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("someone else's bytes"))
	}))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.mp4":
			w.Write([]byte("lecture"))
		case "/moved.mp4":
			http.Redirect(w, r, "/ok.mp4", http.StatusFound)
		case "/away.mp4":
			http.Redirect(w, r, other.URL+"/ok.mp4", http.StatusFound)
		case "/short.mp4":
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("only part"))
		case "/big.mp4":
			// A declared length past the cap is refused before any byte is
			// read: this answer never sends its body.
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/stream.mp4":
			// No declared length: the cap must hold on the bytes themselves.
			w.(http.Flusher).Flush()
			w.Write(bytes.Repeat([]byte("x"), 100))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := testClient(srv)
	ctx := context.Background()
	fetch := func(path string, max int64) (string, error) {
		var b bytes.Buffer
		err := c.Fetch(ctx, srv.URL+path, &b, max)
		return b.String(), err
	}
	if got, err := fetch("/ok.mp4", 1<<20); err != nil || got != "lecture" {
		t.Fatalf("ok: %q %v", got, err)
	}
	if got, err := fetch("/moved.mp4", 1<<20); err != nil || got != "lecture" {
		t.Fatalf("a redirect on the same host: %q %v", got, err)
	}
	if _, err := fetch("/away.mp4", 1<<20); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("a redirect off the host: %v", err)
	}
	if _, err := fetch("/short.mp4", 1<<20); err == nil {
		t.Fatal("an answer shorter than its length was accepted")
	}
	{
		tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var b bytes.Buffer
		err := c.Fetch(tctx, srv.URL+"/big.mp4", &b, 50)
		cancel()
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("a declared length past the cap: %v", err)
		}
	}
	if _, err := fetch("/stream.mp4", 50); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a stream past the cap: %v", err)
	}
	if _, err := fetch("/missing.mp4", 1<<20); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("a 404: %v", err)
	}
	var b bytes.Buffer
	if err := c.Fetch(ctx, other.URL+"/ok.mp4", &b, 1<<20); err == nil || b.Len() != 0 {
		t.Fatalf("a URL off the hosts was fetched: %v %q", err, b.String())
	}
}

// Every video course names its lecturer: the list view has a column for it.
func TestEveryVideoCourseNamesItsLecturer(t *testing.T) {
	for _, s := range Sources {
		for _, c := range s.Courses {
			if strings.TrimSpace(c.Lecturer) == "" {
				t.Errorf("%s %s has no lecturer", s.Key, c.Key)
			}
		}
	}
}
