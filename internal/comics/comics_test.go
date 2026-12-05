package comics

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var jpegBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 'p', 'a', 'g', 'e'}

// testClient points the package at srv for the test's length.
func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	oldP, oldA := pepperCarrotBase, archiveBase
	pepperCarrotBase, archiveBase = srv.URL, srv.URL
	t.Cleanup(func() { pepperCarrotBase, archiveBase = oldP, oldA })
	c := NewClient("Hespera/test")
	c.hc.Transport = srv.Client().Transport
	c.ia.Transport(srv.Client().Transport)
	return c
}

func TestParseEpisodesKeepsEnglishAndRefusesOddNames(t *testing.T) {
	eps, err := ParseEpisodes([]byte(`[
	 {"name":"ep02_Rainbow-potions","total_pages":6,"translated_languages":["en"]},
	 {"name":"ep01_Potion-of-Flight","total_pages":3,"translated_languages":["fr","en"]},
	 {"name":"ep01_Duplicate","total_pages":3,"translated_languages":["en"]},
	 {"name":"ep03_French-only","total_pages":3,"translated_languages":["fr"]},
	 {"name":"ep04_../../etc","total_pages":3,"translated_languages":["en"]},
	 {"name":"ep05_No-pages","total_pages":0,"translated_languages":["en"]},
	 {"name":"ep06_Too-many","total_pages":100000,"translated_languages":["en"]}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 || eps[0].Number != 1 || eps[0].Title != "Potion of Flight" || eps[1].Number != 2 {
		t.Fatalf("episodes = %+v", eps)
	}
	if _, err := ParseEpisodes([]byte(`[{"name":"ep03_French","total_pages":3,"translated_languages":["fr"]}]`)); err == nil {
		t.Fatal("a list with no English episode was accepted")
	}
	if _, err := ParseEpisodes([]byte(`<html>`)); err == nil {
		t.Fatal("not JSON was accepted")
	}
	if got := eps[0].pageURL("B", 0); got != "B/0_sources/ep01_Potion-of-Flight/low-res/en_Pepper-and-Carrot_by-David-Revoy_E01P00.jpg" {
		t.Fatalf("page url = %s", got)
	}
}

func TestEpisodeCBZPacksEveryPageWithTheCredit(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("User-Agent") != "Hespera/test" {
			http.Error(w, "ua", 400)
			return
		}
		w.Write(jpegBytes)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	e := Episode{Name: "ep01_Potion-of-Flight", Number: 1, Title: "Potion of Flight", Pages: 2}
	var buf bytes.Buffer
	if err := c.EpisodeCBZ(context.Background(), e, &buf); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 3 || !strings.HasSuffix(paths[0], "E01P00.jpg") || !strings.HasSuffix(paths[2], "E01P02.jpg") {
		t.Fatalf("fetched %v", paths)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name == "ComicInfo.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			if !strings.Contains(string(b), "David Revoy") || !strings.Contains(string(b), "CC BY 4.0") {
				t.Fatalf("ComicInfo lacks the credit: %s", b)
			}
		}
	}
	if strings.Join(names, ",") != "000.jpg,001.jpg,002.jpg,ComicInfo.xml" {
		t.Fatalf("entries = %v", names)
	}
}

func TestEpisodeCBZRefusals(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "P01.jpg") {
			w.Write([]byte("<html>not a page</html>"))
			return
		}
		w.Write(jpegBytes)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	e := Episode{Name: "ep01_Potion-of-Flight", Number: 1, Title: "x", Pages: 2}
	if err := c.EpisodeCBZ(context.Background(), e, io.Discard); err == nil || !strings.Contains(err.Error(), "page 1") {
		t.Fatalf("a non-JPEG page = %v", err)
	}
	e.Name = "../../etc"
	if err := c.EpisodeCBZ(context.Background(), e, io.Discard); err == nil {
		t.Fatal("an episode name that isn't one was fetched")
	}
}

func TestClientRefusesRedirectsOffHost(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	if err := c.EpisodeList(context.Background(), io.Discard); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Fatalf("followed a redirect off the host: %v", err)
	}
}

func TestEpisodeListIsCapped(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte(" "), MaxEpisodeListBytes+1))
	}))
	defer srv.Close()
	c := testClient(t, srv)
	if err := c.EpisodeList(context.Background(), io.Discard); err != ErrTooLarge {
		t.Fatalf("oversize list = %v", err)
	}
}

func TestArchiveSearchQueryAndFields(t *testing.T) {
	var gotQ string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQ = r.URL.Query().Get("q")
		w.Write([]byte(`{"response":{"docs":[
		  {"identifier":"TheSpirit1940","title":"The Spirit","creator":["Will Eisner","Quality"],"year":1940},
		  {"identifier":"NoTitle"},
		  {"identifier":"../../evil","title":"evil"}
		]}}`))
	}))
	defer srv.Close()
	c := testClient(t, srv)
	items, err := c.ArchiveSearch(context.Background(), `spirit" OR collection:(x) *`, 5)
	if err != nil {
		t.Fatal(err)
	}
	if gotQ != "(title:(spirit) OR creator:(spirit)) AND (title:(or) OR creator:(or)) AND (title:(collection) OR creator:(collection)) AND "+
		"(title:(x) OR creator:(x)) AND collection:(comics) AND mediatype:(texts)" {
		t.Fatalf("query = %q", gotQ)
	}
	if len(items) != 2 || items[0] != (ArchiveItem{ID: "TheSpirit1940", Title: "The Spirit", Creator: "Will Eisner", Year: "1940"}) || items[1].Title != "NoTitle" {
		t.Fatalf("items = %+v", items)
	}
	if items[0].DetailsURL() != "https://archive.org/details/TheSpirit1940" || (ArchiveItem{ID: "a/b"}).DetailsURL() != "" {
		t.Fatal("details url")
	}
	if items, err := c.ArchiveSearch(context.Background(), `"():*`, 5); err != nil || items != nil {
		t.Fatalf("a query of only syntax searched: %v %v", items, err)
	}
}

func TestStoreReplaceKeepsTheOldListOnABadOne(t *testing.T) {
	p := filepath.Join(t.TempDir(), "eps.json")
	s := OpenStore(p)
	if s.Ready() {
		t.Fatal("ready with no file")
	}
	good := []byte(`[{"name":"ep01_A","total_pages":1,"translated_languages":["en"]}]`)
	if n, err := s.Replace(good); err != nil || n != 1 {
		t.Fatalf("replace = %d %v", n, err)
	}
	if _, err := s.Replace([]byte(`garbage`)); err == nil {
		t.Fatal("a bad list replaced a good one")
	}
	if e, ok := OpenStore(p).Episode(1); !ok || e.Title != "A" {
		t.Fatal("the saved list didn't survive a reopen")
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("leftovers: %d files", len(entries))
	}
}
