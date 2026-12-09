package museums

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeMuseums answers every request the client makes, whatever its host, from
// the fixtures in testdata (real answers saved 2026-12-09), and records what
// was asked.
type fakeMuseums struct {
	mu   sync.Mutex
	seen []*http.Request
	// object overrides the Met object answer by id, artwork AIC's.
	object  map[string]string
	artwork map[string]string
	status  map[string]int
}

func (f *fakeMuseums) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.seen = append(f.seen, req)
	f.mu.Unlock()
	rec := httptest.NewRecorder()
	body, code := f.answer(req.URL)
	rec.WriteHeader(code)
	rec.WriteString(body)
	res := rec.Result()
	res.Request = req
	return res, nil
}

func fixture(name string) string {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (f *fakeMuseums) answer(u *url.URL) (string, int) {
	p := u.Host + u.Path
	if c, ok := f.status[p]; ok {
		return "", c
	}
	switch {
	case p == AICHost+"/api/v1/artworks/search":
		return fixture("aic_search.json"), 200
	case strings.HasPrefix(p, AICHost+"/api/v1/artworks/"):
		if b, ok := f.artwork[strings.TrimPrefix(p, AICHost+"/api/v1/artworks/")]; ok {
			return b, 200
		}
		return fixture("aic_artwork.json"), 200
	case p == MetHost+"/public/collection/v1.1/search":
		return fixture("met_search.json"), 200
	case strings.HasPrefix(p, MetHost+"/public/collection/v1/objects/"):
		id := strings.TrimPrefix(p, MetHost+"/public/collection/v1/objects/")
		if b, ok := f.object[id]; ok {
			return b, 200
		}
		return strings.Replace(fixture("met_object.json"), `"objectID":10065`, `"objectID":`+id, 1), 200
	case u.Host == AICImageHost || u.Host == MetImageHost:
		return "\xff\xd8\xff\xe0picture:" + p, 200
	}
	return "", 404
}

func (f *fakeMuseums) headerOf(i int, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[i].Header.Get(name)
}

func newFake() (*Client, *fakeMuseums) {
	f := &fakeMuseums{object: map[string]string{}, artwork: map[string]string{}, status: map[string]int{}}
	c := NewClient("Hespera/test (+https://example.invalid)")
	c.Transport(f)
	return c, f
}

func TestAICSearchReadsWorksAndSendsTheHeader(t *testing.T) {
	c, f := newFake()
	works, total, err := c.Search(context.Background(), AIC, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if total != AICMaxResults || len(works) != 3 {
		t.Fatalf("total %d works %d, want %d and 3", total, len(works), AICMaxResults)
	}
	w := works[0]
	if w.Key() != "aic-28560" || w.Title != "The Bedroom" || w.Artist != "Vincent van Gogh" || w.Date != "1889" || !ValidImageID(w.ImageID) {
		t.Fatalf("first work = %+v", w)
	}
	if w.Width != 12614 || works[1].Width != 5085 {
		t.Fatalf("widths = %d, %d, want thumbnail.width 12614, 5085", w.Width, works[1].Width)
	}
	if !strings.Contains(q0(f), "thumbnail") {
		t.Fatal("the search doesn't ask for thumbnail (the picture's width)")
	}
	// No named artist: the display's first line is the maker.
	if works[1].Artist != "India" {
		t.Fatalf("second work's artist = %q, want India", works[1].Artist)
	}
	if f.headerOf(0, "AIC-User-Agent") == "" {
		t.Fatal("no AIC-User-Agent header: AIC answers 403 without it")
	}
	q := f.seen[0].URL.Query()
	if q.Get("query[term][is_public_domain]") != "true" || q.Get("q") != "" {
		t.Fatalf("search query = %v, want the public-domain filter and no q", q)
	}
}

func TestAICSearchStopsAtItsLimit(t *testing.T) {
	c, f := newFake()
	works, total, err := c.Search(context.Background(), AIC, "monet", AICMaxResults/AICPageSize+1)
	if err != nil || len(works) != 0 || total != AICMaxResults {
		t.Fatalf("past the limit: %d works, total %d, %v", len(works), total, err)
	}
	if len(f.seen) != 0 {
		t.Fatal("a page past AIC's limit was requested (it answers 403)")
	}
}

func TestLookupRefusesWorksNotPublicDomain(t *testing.T) {
	c, f := newFake()
	if w, ok, err := c.Lookup(context.Background(), Met, "10065"); err != nil || !ok || w.ImageURL == "" || w.Artist != "John White Alexander" {
		t.Fatalf("met 10065 = %+v %v %v", w, ok, err)
	}
	f.object["7"] = strings.Replace(fixture("met_object.json"), `"isPublicDomain":true`, `"isPublicDomain":false`, 1)
	if _, ok, _ := c.Lookup(context.Background(), Met, "7"); ok {
		t.Fatal("a Met object that isn't public domain was accepted")
	}
	// A picture anywhere but the Met's own host is never accepted.
	f.object["8"] = strings.Replace(fixture("met_object.json"), "https://images.metmuseum.org/", "https://evil.example/", 1)
	if _, ok, _ := c.Lookup(context.Background(), Met, "8"); ok {
		t.Fatal("a Met object whose picture is off images.metmuseum.org was accepted")
	}
	if w, ok, err := c.Lookup(context.Background(), AIC, "28560"); err != nil || !ok || w.ImageID == "" {
		t.Fatalf("aic 28560 = %+v %v %v", w, ok, err)
	}
	f.artwork["7"] = strings.Replace(fixture("aic_artwork.json"), `"is_public_domain":true`, `"is_public_domain":false`, 1)
	if _, ok, _ := c.Lookup(context.Background(), AIC, "7"); ok {
		t.Fatal("an AIC work that isn't public domain was accepted")
	}
	f.status[AICHost+"/api/v1/artworks/99"] = 404
	if _, ok, err := c.Lookup(context.Background(), AIC, "99"); ok || err != nil {
		t.Fatalf("a missing AIC work: ok %v err %v", ok, err)
	}
	if _, ok, _ := c.Lookup(context.Background(), AIC, "../x"); ok {
		t.Fatal("a non-numeric id was looked up")
	}
}

func TestMetSearchFansOutAndCaches(t *testing.T) {
	c, f := newFake()
	works, total, err := c.Search(context.Background(), Met, "", 1)
	if err != nil || total != 2079 || len(works) != 3 {
		t.Fatalf("met highlights: %d works, total %d, %v", len(works), total, err)
	}
	if q := f.seen[0].URL.Query(); q.Get("isHighlight") != "true" || q.Get("isPublicDomain") != "true" || q.Get("hasImages") != "true" {
		t.Fatalf("met browse query = %v", q)
	}
	if works[0].Key() != "met-10065" || works[2].Key() != "met-10154" {
		t.Fatalf("met order = %s … %s, want the search's", works[0].Key(), works[2].Key())
	}
	n := len(f.seen)
	if _, _, err := c.Search(context.Background(), Met, "", 1); err != nil {
		t.Fatal(err)
	}
	if len(f.seen) != n+1 {
		t.Fatalf("second page view made %d requests, want only the search (objects cached)", len(f.seen)-n)
	}
}

func TestImageFetchesOnlyTheMuseumsPictures(t *testing.T) {
	c, f := newFake()
	var b bytes.Buffer
	aic := Work{Source: AIC, ID: "1", ImageID: "6644829f-f292-c5c4-a73c-0356a6fdbf0d"}
	if err := c.Image(context.Background(), aic, &b, MaxImageBytes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "/iiif/2/6644829f-f292-c5c4-a73c-0356a6fdbf0d/full/1686,/0/default.jpg") {
		t.Fatalf("aic picture fetched %q", b.String())
	}
	if f.headerOf(0, "AIC-User-Agent") == "" {
		t.Fatal("IIIF request without the AIC-User-Agent header")
	}
	if err := c.Image(context.Background(), Work{Source: Met, ImageURL: "https://evil.example/x.jpg"}, &b, MaxImageBytes); err == nil {
		t.Fatal("fetched a Met picture off its host")
	}
	if err := c.Image(context.Background(), Work{Source: AIC, ImageID: "../../x"}, &b, MaxImageBytes); err == nil {
		t.Fatal("fetched an AIC picture with a bad id")
	}
	b.Reset()
	if err := c.Image(context.Background(), aic, &b, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the cap: %v", err)
	}
}

func TestRedirectsStayOnTheMuseums(t *testing.T) {
	for _, u := range []string{"https://images.metmuseum.org/a.jpg", "https://www.artic.edu/iiif/2/x", "https://api.artic.edu/x", "https://collectionapi.metmuseum.org/x"} {
		p, _ := url.Parse(u)
		if !Allowed(p) {
			t.Errorf("%s refused", u)
		}
	}
	for _, u := range []string{"http://images.metmuseum.org/a.jpg", "https://evil.example/", "https://user@api.artic.edu/", "https://api.artic.edu:8443/", "https://artic.edu.evil.example/"} {
		p, _ := url.Parse(u)
		if Allowed(p) {
			t.Errorf("%s allowed", u)
		}
	}
}

func TestNamesAndCaptions(t *testing.T) {
	w := Work{Source: AIC, ID: "28560", Title: "The Bedroom", Artist: "Vincent van Gogh", Date: "1889"}
	if got := w.FileName(); got != "Vincent van Gogh - The Bedroom (1889) [aic-28560].jpg" {
		t.Fatalf("file name = %q", got)
	}
	if got := w.Caption(); got != "Vincent van Gogh. The Bedroom, 1889. The Art Institute of Chicago." {
		t.Fatalf("caption = %q", got)
	}
	if got := (Work{Source: Met, ID: "1", Title: "Andiron"}).Caption(); got != "Andiron. The Metropolitan Museum of Art." {
		t.Fatalf("caption without artist or date = %q", got)
	}
	if got := (Work{Source: Met, ID: "5", Title: "a/b: c?"}).FileName(); strings.ContainsAny(got, "/:?") {
		t.Fatalf("unsafe file name %q", got)
	}
	key, rest := KeyInName("Vincent van Gogh - The Bedroom (1889) [aic-28560]")
	if key != "aic-28560" || rest != "Vincent van Gogh - The Bedroom (1889)" {
		t.Fatalf("KeyInName = %q %q", key, rest)
	}
	// Only a tag that ends the name is the museum's: a household photo that
	// merely mentions one is not a work.
	if key, _ := KeyInName("Trip [aic-1] copy"); key != "" {
		t.Fatal("a tag inside a name read as a museum work")
	}
	if key, _ := KeyInName("IMG_0001"); key != "" {
		t.Fatal("a family photo's name read as a museum work")
	}
	for k, want := range map[string]bool{"aic-28560": true, "met-1": true, "aic-0": false, "met-": false, "aic-1/../x": false, "xyz-1": false} {
		if _, _, ok := ParseKey(k); ok != want {
			t.Errorf("ParseKey(%q) = %v, want %v", k, ok, want)
		}
	}
}

func q0(f *fakeMuseums) string { return f.seen[0].URL.Query().Get("fields") }

// IIIF won't enlarge: a picture narrower than the width asked for is refused
// (403, measured on a 557-pixel work), so a narrow one is asked for at its own
// width, and a width never raises what is asked for.
func TestAICPicturesNeverAskForMoreThanTheirWidth(t *testing.T) {
	for _, c := range []struct{ want, full, got int }{
		{AICImageWidth, 557, 557}, {AICImageWidth, 3000, AICImageWidth}, {AICImageWidth, 0, AICImageWidth},
		{AICPreviewWidth, 398, 398}, {AICPreviewWidth, 400, 400}, {AICPreviewWidth, -5, AICPreviewWidth},
	} {
		if g := AICWidth(c.want, c.full); g != c.got {
			t.Errorf("AICWidth(%d, %d) = %d, want %d", c.want, c.full, g, c.got)
		}
	}
	c, _ := newFake()
	var b bytes.Buffer
	narrow := Work{Source: AIC, ID: "4", ImageID: "1753b638-d4fb-8e45-3db9-92dde7f053da", Width: 557}
	if err := c.Image(context.Background(), narrow, &b, MaxImageBytes); err != nil || !strings.Contains(b.String(), "/full/557,/0/default.jpg") {
		t.Fatalf("narrow picture fetched %q (%v)", b.String(), err)
	}
	for _, x := range []struct {
		width int
		path  string
	}{{398, "/full/398,/0/"}, {0, "/full/400,/0/"}, {99999, "/full/400,/0/"}} {
		b.Reset()
		if err := c.Preview(context.Background(), narrow.ImageID, x.width, &b, MaxPreviewBytes); err != nil || !strings.Contains(b.String(), x.path) {
			t.Fatalf("preview width %d fetched %q (%v)", x.width, b.String(), err)
		}
	}
}
