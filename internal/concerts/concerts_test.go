package concerts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"hespera/internal/iarchive"
)

// item reads a fixture: a real recording's metadata (fetched 2026-12-09), cut
// down, decoded the way iarchive.Item decodes the live answer.
func item(t *testing.T, name string) iarchive.Item {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	c := iarchive.NewClientAt(srv.URL, "test")
	c.Transport(srv.Client().Transport)
	it, err := c.Item(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// reversed is the files in the opposite order, so a test proves the sort
// rather than the fixture's own order.
func reversed(files []iarchive.File) []iarchive.File {
	out := make([]iarchive.File, 0, len(files))
	for i := len(files) - 1; i >= 0; i-- {
		out = append(out, files[i])
	}
	return out
}

// The Grateful Dead at Cornell, 1977: Shorten originals (no browser plays
// them) and the archive's VBR MP3 of each. The MP3s are the tracks, in the
// order of their track numbers, which run on across the three discs.
func TestTracksAreTheArchivesMP3sInSetOrder(t *testing.T) {
	it := item(t, "gd77-05-08.json")
	tracks, by := Tracks(reversed(it.Files))
	if by != "track" || len(tracks) != 20 {
		t.Fatalf("%d tracks ordered by %s, want 20 by track", len(tracks), by)
	}
	if tracks[0].Name != "gd77-05-08eaton-d1t01.mp3" || tracks[9].Name != "gd77-05-08eaton-d2t01.mp3" || tracks[19].Name != "gd77-05-08eaton-d3t07.mp3" {
		t.Fatalf("order = %s … %s … %s", tracks[0].Name, tracks[9].Name, tracks[19].Name)
	}
	for _, f := range tracks {
		if f.Format != "VBR MP3" {
			t.Fatalf("%s is %s, not the archive's MP3", f.Name, f.Format)
		}
	}
}

// Discs that each start at track 1 fall back to the names, which carry the
// disc.
func TestTracksWithRepeatedNumbersFollowTheirNames(t *testing.T) {
	files := []iarchive.File{
		{Name: "x-d2t01.mp3", Format: "VBR MP3", Track: "1"},
		{Name: "x-d1t02.mp3", Format: "VBR MP3", Track: "2"},
		{Name: "x-d1t01.mp3", Format: "VBR MP3", Track: "1"},
		{Name: "x-d1t10.mp3", Format: "VBR MP3", Track: "10"},
	}
	tracks, by := Tracks(files)
	var got []string
	for _, f := range tracks {
		got = append(got, f.Name)
	}
	if by != "name" || strings.Join(got, " ") != "x-d1t01.mp3 x-d1t02.mp3 x-d1t10.mp3 x-d2t01.mp3" {
		t.Fatalf("by %s: %v", by, got)
	}
}

// A recording uploaded as MP3, with no VBR MP3 copy, plays its original MP3s;
// nothing else ever plays (FLAC, Ogg, a derivative at another bit rate).
func TestTracksFallBackToOriginalMP3s(t *testing.T) {
	files := []iarchive.File{
		{Name: "a.flac", Format: "Flac", Source: "original", Track: "1"},
		{Name: "a.ogg", Format: "Ogg Vorbis", Source: "derivative", Track: "1"},
		{Name: "b.mp3", Format: "64Kbps MP3", Source: "derivative", Track: "2"},
		{Name: "a.mp3", Format: "MP3", Source: "original", Track: "1"},
	}
	tracks, _ := Tracks(files)
	if len(tracks) != 1 || tracks[0].Name != "a.mp3" {
		t.Fatalf("tracks = %+v", tracks)
	}
	if tracks, _ := Tracks(files[:3]); len(tracks) != 0 {
		t.Fatalf("played a file that isn't an original MP3: %+v", tracks)
	}
}

func TestBuildFeedIsTheConcert(t *testing.T) {
	it := item(t, "jj2008-06-14.json")
	f, by, err := BuildFeed("jj2008-06-14.mk4", it)
	if err != nil || by != "track" {
		t.Fatalf("BuildFeed: %v (by %s)", err, by)
	}
	if f.Title != "Jack Johnson Live at Bonnaroo Music Festival on 2008-06-14" || f.Author != "Jack Johnson" {
		t.Fatalf("show = %q by %q", f.Title, f.Author)
	}
	if f.Link != "https://archive.org/details/jj2008-06-14.mk4" || f.ImageURL != iarchive.CoverURL("jj2008-06-14.mk4") {
		t.Fatalf("link %q image %q", f.Link, f.ImageURL)
	}
	if len(f.Episodes) != 22 {
		t.Fatalf("%d episodes, want 22", len(f.Episodes))
	}
	first, last := f.Episodes[0], f.Episodes[21]
	night := time.Date(2008, 6, 14, 0, 0, 0, 0, time.UTC)
	if first.Title != "Intro" || first.EpisodeNo != 1 || !first.Published.Equal(night) || first.Duration != 23 ||
		first.AudioURL != "https://archive.org/download/jj2008-06-14.mk4/jj2008-06-14d1t01.mp3" || first.AudioType != "audio/mpeg" {
		t.Fatalf("first track = %+v", first)
	}
	if last.Title != "If I Had Eyes" || last.EpisodeNo != 22 || !last.Published.Equal(night) {
		t.Fatalf("last track = %+v", last)
	}
}

func TestBuildFeedRefusesARecordingWithNoTracks(t *testing.T) {
	it := iarchive.Item{Title: "x", Files: []iarchive.File{{Name: "a.flac", Format: "Flac", Source: "original"}}}
	if _, _, err := BuildFeed("x", it); err != ErrNoTracks {
		t.Fatalf("err = %v, want ErrNoTracks", err)
	}
}

func TestBuildFeedKeepsAtMostMaxTracks(t *testing.T) {
	var it iarchive.Item
	for i := 0; i < MaxTracks+3; i++ {
		it.Files = append(it.Files, iarchive.File{Name: strings.Repeat("a", i+1) + ".mp3", Format: "VBR MP3"})
	}
	f, _, err := BuildFeed("x", it)
	if err != nil || len(f.Episodes) != MaxTracks {
		t.Fatalf("%v, %d episodes", err, len(f.Episodes))
	}
}

func TestPlayedOn(t *testing.T) {
	for in, want := range map[string]string{
		"1977-05-08":           "1977-05-08",
		"1977-05-08T00:00:00Z": "1977-05-08",
		"1977-05":              "",
		"1977-13-08":           "",
		"":                     "",
	} {
		got := ""
		if d := PlayedOn(in); !d.IsZero() {
			got = d.Format("2006-01-02")
		}
		if got != want {
			t.Errorf("PlayedOn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIDFromFeedURL(t *testing.T) {
	if id, ok := IDFromFeedURL(FeedURL("gd77-05-08.sbd.hicks.4982.sbeok.shnf")); !ok || id != "gd77-05-08.sbd.hicks.4982.sbeok.shnf" {
		t.Fatalf("round trip = %q %v", id, ok)
	}
	for _, u := range []string{"https://example.com/details/x", "https://archive.org/download/x", "https://archive.org/details/a/b"} {
		if id, ok := IDFromFeedURL(u); ok {
			t.Errorf("IDFromFeedURL(%q) = %q", u, id)
		}
	}
}
