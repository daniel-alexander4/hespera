package iarchive

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	c := NewClientAt(srv.URL, "Hespera/test")
	c.Transport(srv.Client().Transport)
	return c
}

func TestRedirectAllowedOnlyUnderArchiveOrgOverHTTPS(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://archive.org/download/x/y.m4b":            true,
		"https://dn710308.ca.archive.org/0/items/x/y.m4b": true,
		"https://IA800300.US.ARCHIVE.ORG/0/items/x/y.m4b": true,
		"http://dn710308.ca.archive.org/0/items/x/y.m4b":  false,
		"https://evilarchive.org/x":                       false,
		"https://archive.org.evil.com/x":                  false,
		"https://user@dn1.archive.org/x":                  false,
		"https://example.com/?archive.org":                false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := redirectAllowed(u); got != want {
			t.Errorf("redirectAllowed(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestTermsDropsSearchSyntax(t *testing.T) {
	for in, want := range map[string]string{
		`title:x OR *`:          "title x OR",
		`"():*`:                 "",
		`Jane Austen's Emma`:    "Jane Austen's Emma",
		`Fïsica  universitaria`: "Fïsica universitaria",
	} {
		if got := Terms(in); got != want {
			t.Errorf("Terms(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchBuildsTheQueryAndReadsEveryFieldShape(t *testing.T) {
	var got url.Values
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/advancedsearch.php" {
			t.Errorf("path = %s", r.URL.Path)
		}
		got = r.URL.Query()
		w.Write([]byte(`{"response":{"docs":[
		  {"identifier":"art_of_war_librivox","title":"The Art of War","creator":["Sun Tzu","Lionel Giles"],"language":"eng","runtime":"1:12:14","downloads":24495013},
		  {"identifier":"bare"},
		  {"identifier":"../../evil","title":"evil"}
		]}}`))
	})
	docs, err := c.Search(context.Background(), "collection:(x)", "Pride -austen NOT", 7)
	if err != nil {
		t.Fatal(err)
	}
	// One clause per word, so the words may be split between title and
	// author; lowercased so NOT is a word; no leading "-" to negate with.
	if q := got.Get("q"); q != "(title:(pride) OR creator:(pride)) AND (title:(austen) OR creator:(austen)) AND (title:(not) OR creator:(not)) AND collection:(x)" {
		t.Fatalf("q = %q", q)
	}
	if got.Get("rows") != "7" || got.Get("sort[]") != "downloads desc" {
		t.Fatalf("params = %v", got)
	}
	want := Doc{ID: "art_of_war_librivox", Title: "The Art of War", Creator: "Sun Tzu", Language: "eng", Runtime: "1:12:14", Downloads: 24495013}
	if len(docs) != 2 || docs[0] != want || docs[1].Title != "bare" {
		t.Fatalf("docs = %+v", docs)
	}
	if _, err := c.Search(context.Background(), "collection:(x)", "", 3); err != nil || got.Get("q") != "collection:(x)" {
		t.Fatalf("no terms: q = %q, err %v", got.Get("q"), err)
	}
}

func TestSearchPageAsksForThePageAndReportsTheTotal(t *testing.T) {
	var got url.Values
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Write([]byte(`{"response":{"numFound":1876,"docs":[{"identifier":"Doctorin1946","title":"Doctor in Industry"}]}}`))
	})
	docs, total, err := c.SearchPage(context.Background(), "collection:(x)", "", 60, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("page") != "3" || got.Get("rows") != "60" {
		t.Fatalf("params = %v", got)
	}
	if total != 1876 || len(docs) != 1 || docs[0].ID != "Doctorin1946" {
		t.Fatalf("total %d, docs %+v", total, docs)
	}
	if _, _, err := c.SearchPage(context.Background(), "collection:(x)", "", 60, 0); err != nil || got.Get("page") != "1" {
		t.Fatalf("page 0 asked for page %q (err %v), want 1", got.Get("page"), err)
	}
}

func TestFilesSkipsUnsafeNames(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metadata/some_item" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"files":[
		  {"name":"Part1.m4b","format":"Apple Audiobook","source":"original","title":"Part One","sha1":"ABCDEF","size":"1234"},
		  {"name":"../etc/passwd","size":"1"},
		  {"name":"/abs","size":"1"},
		  {"name":"cover.jpg","format":"JPEG","source":"derivative","original":"Part1.m4b","size":99}
		]}`))
	})
	files, err := c.Files(context.Background(), "some_item")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0] != (File{Name: "Part1.m4b", Format: "Apple Audiobook", Source: "original", Title: "Part One", SHA1: "abcdef", Size: 1234}) || files[1].Size != 99 || files[1].Original != "Part1.m4b" {
		t.Fatalf("files = %+v", files)
	}
	if _, err := c.Files(context.Background(), "a/b"); err == nil {
		t.Fatal("a bad identifier was fetched")
	}
}

func TestDownloadEscapesTheNameAndHonoursTheCap(t *testing.T) {
	var gotPath string
	body := strings.Repeat("x", 100)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		w.Write([]byte(body))
	})
	var buf bytes.Buffer
	if err := c.Download(context.Background(), "item", "sub dir/A #1.m4b", &buf, 100); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/download/item/sub%20dir/A%20%231.m4b" || buf.Len() != 100 {
		t.Fatalf("path %q, %d bytes", gotPath, buf.Len())
	}
	if err := c.Download(context.Background(), "item", "a.m4b", &bytes.Buffer{}, 99); err != ErrTooLarge {
		t.Fatalf("over the cap = %v", err)
	}
	if err := c.Download(context.Background(), "item", "../x", &bytes.Buffer{}, 99); err == nil {
		t.Fatal("a dot-dot name was fetched")
	}
}

func TestCoverAsksForTheItemsPictureAndHonoursTheCap(t *testing.T) {
	var gotPath string
	requests := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		gotPath = r.URL.EscapedPath()
		w.Write([]byte(strings.Repeat("x", 100)))
	})
	var buf bytes.Buffer
	if err := c.Cover(context.Background(), "MIT18.06S05_MP4", &buf, 100); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/services/img/MIT18.06S05_MP4" || buf.Len() != 100 {
		t.Fatalf("path %q, %d bytes", gotPath, buf.Len())
	}
	if err := c.Cover(context.Background(), "item", &bytes.Buffer{}, 99); err != ErrTooLarge {
		t.Fatalf("over the cap = %v", err)
	}
	n := requests
	if err := c.Cover(context.Background(), "a/../b", &bytes.Buffer{}, 99); err == nil || requests != n {
		t.Fatalf("a bad identifier was fetched: %v", err)
	}
}

func TestARedirectOffArchiveOrgIsRefused(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/stolen.m4b", http.StatusFound)
	})
	err := c.Download(context.Background(), "item", "a.m4b", &bytes.Buffer{}, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("err = %v", err)
	}
}

func TestLookupFindsOnlyThatItemInsideTheFilter(t *testing.T) {
	var asked []string
	answer := `{"response":{"numFound":1,"docs":[{"identifier":"Doctorin1946","title":"Doctor in Industry"}]}}`
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("q"))
		w.Write([]byte(answer))
	})
	d, ok, err := c.Lookup(context.Background(), "collection:(prelinger)", "Doctorin1946")
	if err != nil || !ok || d.Title != "Doctor in Industry" {
		t.Fatalf("lookup = %+v %v %v", d, ok, err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `collection:(prelinger) AND identifier:"Doctorin1946"`) {
		t.Fatalf("asked %q", asked)
	}
	// The archive answering with some other item is not a match.
	if _, ok, _ := c.Lookup(context.Background(), "collection:(prelinger)", "Other1950"); ok {
		t.Fatal("matched an item the archive didn't return")
	}
	// An id that could leave the quoted phrase is refused before any request.
	n := len(asked)
	if _, ok, err := c.Lookup(context.Background(), "collection:(prelinger)", `x" OR identifier:"y`); ok || err != nil || len(asked) != n {
		t.Fatalf("a bad id was looked up: ok %v err %v requests %d", ok, err, len(asked)-n)
	}
}

func TestSearchSortedOrdersByAKnownFieldOnly(t *testing.T) {
	var got url.Values
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Write([]byte(`{"response":{"numFound":0,"docs":[]}}`))
	})
	cases := []struct {
		key  string
		desc bool
		want []string
	}{
		{"year", true, []string{"year desc", "downloads desc"}},
		{"title", false, []string{"titleSorter asc", "downloads desc"}},
		{"creator", false, []string{"creatorSorter asc", "downloads desc"}},
		{"downloads", false, []string{"downloads asc"}},
		{"", false, []string{"downloads desc"}},
		{"identifier desc, title", true, []string{"downloads desc"}},
	}
	for _, tc := range cases {
		if _, _, err := c.SearchSorted(context.Background(), "collection:(x)", "", SortParam(tc.key, tc.desc), 10, 1); err != nil {
			t.Fatal(err)
		}
		if s := got["sort[]"]; strings.Join(s, "|") != strings.Join(tc.want, "|") {
			t.Errorf("key %q desc %v: sort[] = %q, want %q", tc.key, tc.desc, s, tc.want)
		}
	}
}

func TestItemReadsMetadataAndAudioTags(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metadata/OTRR_Escape_Singles" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"metadata":{"title":"Escape - Single Episodes","creator":["Old Time Radio Researchers Group","x"],
		  "description":"<p>Tales of high adventure</p>","licenseurl":"http://creativecommons.org/licenses/by-nc-nd/3.0/us/"},
		 "files":[
		  {"name":"Escape_47-07-07_-001-_Trees.mp3","source":"original","title":"Trees","track":"02","album":"07/07/47, episode 1","length":"1785.68","size":"2000"},
		  {"name":"../x.mp3","source":"original"},
		  {"name":"b.mp3","source":"original","track":3,"length":"29:45"}
		 ]}`))
	})
	it, err := c.Item(context.Background(), "OTRR_Escape_Singles")
	if err != nil {
		t.Fatal(err)
	}
	if it.Title != "Escape - Single Episodes" || it.Creator != "Old Time Radio Researchers Group" ||
		it.Description != "<p>Tales of high adventure</p>" || it.LicenseURL != "http://creativecommons.org/licenses/by-nc-nd/3.0/us/" {
		t.Fatalf("item = %+v", it)
	}
	want := File{Name: "Escape_47-07-07_-001-_Trees.mp3", Source: "original", Title: "Trees", Track: "02",
		Album: "07/07/47, episode 1", Length: "1785.68", Size: 2000}
	if len(it.Files) != 2 || it.Files[0] != want || it.Files[1].Track != "3" || it.Files[1].Length != "29:45" {
		t.Fatalf("files = %+v", it.Files)
	}
	if _, err := c.Item(context.Background(), "a/b"); err == nil {
		t.Fatal("a bad identifier was fetched")
	}
}

func TestFileURLEscapesEachSegment(t *testing.T) {
	for _, tc := range []struct{ id, name, want string }{
		{"OTRR_X", "Ep #1 & 2?.mp3", "https://archive.org/download/OTRR_X/Ep%20%231%20&%202%3F.mp3"},
		{"OTRR_X", "dir/a b.mp3", "https://archive.org/download/OTRR_X/dir/a%20b.mp3"},
		{"OTRR_X", "../etc/passwd", ""},
		{"OTRR_X", "/abs.mp3", ""},
		{"OTRR_X", "", ""},
		{"a/b", "x.mp3", ""},
	} {
		if got := FileURL(tc.id, tc.name); got != tc.want {
			t.Errorf("FileURL(%q, %q) = %q, want %q", tc.id, tc.name, got, tc.want)
		}
	}
}
