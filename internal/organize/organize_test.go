package organize

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hespera/internal/moviescan"
	"hespera/internal/tvscan"
)

// Every tidy episode name reads back, through the TV scanner's own parser,
// as the same show, year, season and episodes.
func TestTVNamesReadBack(t *testing.T) {
	cases := []struct {
		show     string
		year     int
		season   int
		episodes []int
		title    string
		want     string
	}{
		{"Doctor Who", 2005, 3, []int{0}, "The Runaway Bride", "Doctor Who (2005)/Season 03/Doctor Who (2005) - S03E00 - The Runaway Bride.mkv"},
		{"Smack the Pony", 1999, 0, []int{2}, "Christmas Special 2", "Smack the Pony (1999)/Specials/Smack the Pony (1999) - S00E02 - Christmas Special 2.mkv"},
		{"Silo", 2023, 1, []int{1, 2}, "Freedom Day", "Silo (2023)/Season 01/Silo (2023) - S01E01-E02 - Freedom Day.mkv"},
		{"24", 2001, 1, []int{1}, "12:00 A.M. - 1:00 A.M.", "24 (2001)/Season 01/24 (2001) - S01E01 - 12 00 A.M. - 1 00 A.M.mkv"},
		{"Would I Lie to You?", 2007, 9, []int{8}, "", "Would I Lie to You (2007)/Season 09/Would I Lie to You (2007) - S09E08.mkv"},
		{"Big Brother", 2000, 14, []int{23}, "Episode 23", "Big Brother (2000)/Season 14/Big Brother (2000) - S14E23 - Episode 23.mkv"},
	}
	for _, c := range cases {
		got := TV(c.show, c.year, c.season, c.episodes, c.title, ".mkv")
		if got != c.want {
			t.Errorf("TV(%q) = %q, want %q", c.show, got, c.want)
		}
		id := tvscan.IdentifyFile(filepath.Join("/lib", got))
		if id == nil {
			t.Fatalf("%s: not identified", got)
		}
		wantShow := gutenbergSafe(c.show)
		if id.ShowTitle != wantShow || id.Year != c.year || id.SeasonNumber != c.season || !reflect.DeepEqual(id.EpisodeNumbers, c.episodes) {
			t.Errorf("%s read back as %+v", got, *id)
		}
	}
}

// Every tidy film name reads back as the same title and year, at the library
// root and inside a folder of the user's own.
func TestMovieNamesReadBack(t *testing.T) {
	for _, c := range []struct {
		title string
		year  int
	}{{"The Banshees of Inisherin", 2022}, {"Mickey 17", 2025}, {"Blade Runner 2049", 2017}, {"Life of Brian", 1979},
		{"Borat Subsequent Moviefilm: Delivery of Prodigious Bribe to American Regime for Make Benefit Once Glorious Nation of Kazakhstan", 2020}} {
		rel := Movie(c.title, c.year, ".mkv")
		for _, base := range []string{"/lib", "/lib/Monty Python"} {
			id := moviescan.ParseMovie(filepath.Join(base, rel), "/lib")
			want := c.title
			if len(c.title) > 100 { // a long title is shortened; its year never is
				want = id.Title
				if !strings.HasPrefix(strings.ReplaceAll(c.title, ":", ""), want) || len(rel) > 2*maxName+5 {
					t.Errorf("long title %q shortened to %q", c.title, want)
				}
			}
			if id == nil || id.Title != want || id.Year != c.year {
				t.Errorf("%s/%s read back as %+v", base, rel, id)
			}
		}
	}
}

func TestMusicNames(t *testing.T) {
	cases := []struct {
		artist, album string
		year, disc    int
		multi         bool
		track         int
		title, want   string
	}{
		{"Pink Floyd", "The Division Bell", 1994, 1, false, 7, "Take It Back", "Pink Floyd/The Division Bell (1994)/07 - Take It Back.mp3"},
		{"America", "50th Anniversary: The Collection", 2019, 3, true, 13, "Sarah", "America/50th Anniversary The Collection (2019)/3-13 - Sarah.mp3"},
		{"Blue Oyster Cult", "Agents of Fortune", 0, 0, false, 0, "Morning Final", "Blue Oyster Cult/Agents of Fortune/Morning Final.mp3"},
		{"AC/DC", "Back in Black", 1980, 1, false, 1, "Hells Bells", "AC DC/Back in Black (1980)/01 - Hells Bells.mp3"},
	}
	for _, c := range cases {
		if got := Music(c.artist, c.album, c.year, c.disc, c.multi, c.track, c.title, ".mp3"); got != c.want {
			t.Errorf("Music(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

func TestStripTrackNumber(t *testing.T) {
	cases := []struct {
		in    string
		max   int
		title string
		n     int
		ok    bool
	}{
		{"09 Shake A Leg", 12, "Shake A Leg", 9, true},
		{"10. Its A Game", 14, "Its A Game", 10, true},
		{"03 - Pink Houses - John Mellencamp", 10, "Pink Houses - John Mellencamp", 3, true},
		{"02.My Girl", 20, "My Girl", 2, true},
		{"99 Problems", 13, "", 0, false},
		{"17", 20, "", 0, false},
		{"Take It Back", 11, "", 0, false},
		{"1999", 12, "", 0, false},
		{"00 Intro", 12, "", 0, false},
	}
	for _, c := range cases {
		title, n, ok := StripTrackNumber(c.in, c.max)
		if title != c.title || n != c.n || ok != c.ok {
			t.Errorf("StripTrackNumber(%q, %d) = %q %d %v", c.in, c.max, title, n, ok)
		}
	}
}

// gutenbergSafe is how a show name reads back once made safe for a folder.
func gutenbergSafe(s string) string {
	return filepath.Base(part(s, ""))
}

// A long show name keeps its episode code in the file name.
func TestTVLongNameKeepsCode(t *testing.T) {
	show := strings.Repeat("Very Long Show Name ", 8)
	rel := TV(show, 2001, 2, []int{3}, "An Episode Title", ".mkv")
	parts := strings.Split(rel, "/")
	if !strings.HasSuffix(parts[0], " (2001)") || len(parts[0]) > maxName {
		t.Errorf("show folder = %q", parts[0])
	}
	if !strings.Contains(parts[2], "S02E03") || len(strings.TrimSuffix(parts[2], ".mkv")) > maxName {
		t.Errorf("episode file = %q", parts[2])
	}
}
