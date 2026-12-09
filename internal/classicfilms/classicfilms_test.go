package classicfilms

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/moviescan"
)

func TestFilterIsTheCollectionsPublicDomainFilms(t *testing.T) {
	if Filter != `collection:(feature_films) AND licenseurl:*publicdomain* AND mediatype:(movies)` {
		t.Fatalf("Filter = %s", Filter)
	}
}

// his_girl_friday's video files (2026-12-08).
var hisGirlFriday = []iarchive.File{
	{Name: "his_girl_friday.mp4", Format: "h.264", Source: "derivative", SHA1: "a1", Size: 575274912},
	{Name: "his_girl_friday.mpeg", Format: "MPEG2", Source: "original", SHA1: "b2", Size: 3292094468},
	{Name: "his_girl_friday.ogv", Format: "Ogg Video", Source: "derivative", SHA1: "c3", Size: 390213679},
	{Name: "his_girl_friday_512kb.mp4", Format: "512Kb MPEG4", Source: "derivative", SHA1: "d4", Size: 401207987},
}

// film is Pick's answer when it must be one film.
func film(t *testing.T, files []iarchive.File) iarchive.File {
	t.Helper()
	c, err := Pick(files)
	if err != nil || c.Parts != nil {
		t.Fatalf("Pick = %+v, %v; want one film", c, err)
	}
	return c.Film
}

func TestPickTakesTheBestPlayableCopy(t *testing.T) {
	if f := film(t, hisGirlFriday); f.Name != "his_girl_friday.mp4" {
		t.Fatalf("Pick = %+v", f)
	}
	// An uploaded MPEG-4 (house_on_haunted_hill_ipod) beats the 512 kb copy.
	f := film(t, []iarchive.File{
		{Name: "house_on_haunted_hill_512kb.mp4", Format: "512Kb MPEG4", SHA1: "a", Size: 3},
		{Name: "house_on_haunted_hill.mp4", Format: "MPEG4", Source: "original", SHA1: "b", Size: 8},
	})
	if f.Name != "house_on_haunted_hill.mp4" {
		t.Fatalf("MPEG4 original: %+v", f)
	}
	// Only the 512 kb copy (BattleshipPotemkin): that one.
	if f := film(t, hisGirlFriday[1:]); f.Name != "his_girl_friday_512kb.mp4" {
		t.Fatalf("512 kb only: %+v", f)
	}
}

func TestPickRefusesWhatIsNotPlayable(t *testing.T) {
	// No checksum, no size, or not an .mp4: never picked.
	_, err := Pick([]iarchive.File{
		hisGirlFriday[1], hisGirlFriday[2],
		{Name: "a.mp4", Format: "h.264", Size: 9},
		{Name: "b.mp4", Format: "h.264", SHA1: "ab"},
		{Name: "c.mkv", Format: "h.264", SHA1: "ab", Size: 9},
	})
	if !errors.Is(err, ErrNoVideo) {
		t.Fatalf("err = %v", err)
	}
	// Two files whose lengths the archive doesn't give can't be told apart.
	_, err = Pick([]iarchive.File{
		{Name: "a.mp4", Format: "h.264", SHA1: "a", Size: 9, Length: "5000"},
		{Name: "b.mp4", Format: "h.264", SHA1: "b", Size: 9},
	})
	if !errors.Is(err, ErrSeveralParts) {
		t.Fatalf("unknown length: err = %v", err)
	}
}

// The five several-file items among the 300 most-downloaded, as the archive
// listed their best format on 2026-12-08 (sizes in MB).
func mb(n float64) int64 { return int64(n * (1 << 20)) }

var (
	stooges = []iarchive.File{
		{Name: "3stooges_NewApants2.mp4", Format: "h.264", SHA1: "a", Size: mb(100), Length: "1014.36"},
		{Name: "3stooges_NewDisorder2.mp4", Format: "h.264", SHA1: "b", Size: mb(98), Length: "994.02"},
		{Name: "3stooges_NewGroom.mp4", Format: "h.264", SHA1: "c", Size: mb(98), Length: "996.89"},
		{Name: "3stooges_NewMalice1.mp4", Format: "h.264", SHA1: "d", Size: mb(93), Length: "939.49"},
		{Name: "one_512kb.mp4", Format: "512Kb MPEG4", SHA1: "e", Size: 9, Length: "1014.33"},
	}
	nosferatu = []iarchive.File{
		{Name: "nosferatu-1of5_512kb.mp4", Format: "512Kb MPEG4", SHA1: "a", Size: mb(82), Length: "1190.49"},
		{Name: "nosferatu-2of5_512kb.mp4", Format: "512Kb MPEG4", SHA1: "b", Size: mb(82), Length: "1190.65"},
		{Name: "nosferatu-3of5_512kb.mp4", Format: "512Kb MPEG4", SHA1: "c", Size: mb(82), Length: "1190.62"},
		{Name: "nosferatu-4of5_512kb.mp4", Format: "512Kb MPEG4", SHA1: "d", Size: mb(82), Length: "1190.59"},
		{Name: "nosferatu-5of5_512kb.mp4", Format: "512Kb MPEG4", SHA1: "e", Size: mb(20), Length: "297.53"},
	}
	sita = []iarchive.File{
		{Name: "SITA_SINGS_MOVIE_ONLY.mp4", Format: "h.264", SHA1: "a", Size: mb(484.2), Length: "4891.26"},
		{Name: "SSTB_1080_FINAL_2009_02.mp4", Format: "h.264", SHA1: "b", Size: mb(484.6), Length: "4909.93"},
		{Name: "SSTB_2009_02_1920x1080.mp4", Format: "h.264", SHA1: "c", Size: mb(483), Length: "4909.93"},
		{Name: "Sita_Sings_the_Blues.mp4", Format: "h.264", SHA1: "d", Size: mb(484.1), Length: "4891.24"},
		{Name: "Sita_Sings_the_Blues_DVD_NTSC.mp4", Format: "h.264", SHA1: "e", Size: mb(484), Length: "4894.77"},
		{Name: "Sita_Sings_the_Blues_DVD_NTSC1.mp4", Format: "h.264", SHA1: "f", Size: mb(147), Length: "1487.19"},
		{Name: "Sita_Sings_the_Blues_DVD_NTSC3.mp4", Format: "h.264", SHA1: "g", Size: mb(27), Length: "279.19"},
		{Name: "Sita_Sings_the_Blues_DVD_NTSC4.mp4", Format: "h.264", SHA1: "h", Size: mb(10), Length: "105.26"},
	}
	nightDVD = []iarchive.File{
		{Name: "Night.mp4", Format: "h.264", SHA1: "a", Size: mb(568), Length: "5731.83"},
		{Name: "VIDEO_TS.mp4", Format: "h.264", SHA1: "b", Size: mb(0.3), Length: "10.01"},
		{Name: "VTS_01_1.mp4", Format: "h.264", SHA1: "c", Size: mb(250), Length: "2519.89"},
		{Name: "VTS_01_2.mp4", Format: "h.264", SHA1: "d", Size: mb(252), Length: "2535.54"},
		{Name: "VTS_01_3.mp4", Format: "h.264", SHA1: "e", Size: mb(65), Length: "661.76"},
	}
)

// Shorts and reels are parts: every file at the best format, for a show.
func TestPickMakesPartsOfShortsAndReels(t *testing.T) {
	for name, files := range map[string][]iarchive.File{"3stooges": stooges, "nosferatu": nosferatu} {
		c, err := Pick(files)
		if err != nil || len(c.Parts) == 0 {
			t.Fatalf("%s: Pick = %+v, %v", name, c, err)
		}
		want := 4
		if name == "nosferatu" {
			want = 5 // reels 1–4 agree in length and still aren't copies
		}
		if len(c.Parts) != want {
			t.Errorf("%s: %d parts, want %d", name, len(c.Parts), want)
		}
	}
}

// A film beside its extras, or beside itself in DVD chapters, is the film.
func TestPickTakesTheFilmOverItsExtrasAndPieces(t *testing.T) {
	if f := film(t, sita); f.Name != "SSTB_1080_FINAL_2009_02.mp4" {
		t.Errorf("sita: %s, want the largest feature-length copy", f.Name)
	}
	if f := film(t, nightDVD); f.Name != "Night.mp4" {
		t.Errorf("night dvd: %s", f.Name)
	}
}

// Copies — lengths that all agree — are one film, the largest copy taken
// (Night.Of.The.Living.Dead_1080p, Santa_Fe_Trail_movie; one length in h:m:s).
func TestPickTakesTheLargestOfSeveralCopies(t *testing.T) {
	f := film(t, []iarchive.File{
		{Name: "NightOfTheLivingDead.mp4", Format: "h.264", SHA1: "a", Size: 596e6, Length: "5753.46"},
		{Name: "NightOfTheLivingDead_1080p.mp4", Format: "h.264", SHA1: "b", Size: 597e6, Length: "5752.8"},
		{Name: "NightOfTheLivingDead_DVD5.mp4", Format: "h.264", SHA1: "c", Size: 596.5e6, Length: "1:35:52.21"},
	})
	if f.Name != "NightOfTheLivingDead_1080p.mp4" {
		t.Fatalf("Pick = %+v", f)
	}
	f = film(t, []iarchive.File{
		{Name: "Santa_Fe_Trail.mp4", Format: "h.264", SHA1: "a", Size: 684e6, Length: "6575.77"},
		{Name: "Santa_Fe_Trail_x264.mp4", Format: "h.264", SHA1: "b", Size: 683e6, Length: "6575.83"},
	})
	if f.Name != "Santa_Fe_Trail.mp4" {
		t.Fatalf("Pick = %+v", f)
	}
}

// Two shorts of nearly one length are two films, not a film and its extra.
func TestPickMakesPartsOfTwoShorts(t *testing.T) {
	c, err := Pick(stooges[2:4])
	if err != nil || len(c.Parts) != 2 {
		t.Fatalf("Pick = %+v, %v", c, err)
	}
}

// publicmovies212 is 981 films: past MaxParts. So are parts past MaxFilmBytes.
func TestPickRefusesTooManyParts(t *testing.T) {
	var many []iarchive.File
	for i := 0; i <= MaxParts; i++ {
		many = append(many, iarchive.File{Name: fmt.Sprintf("f%d.mp4", i), Format: "h.264", SHA1: "a", Size: 9, Length: strconv.Itoa(3000 + 200*i)})
	}
	if _, err := Pick(many); !errors.Is(err, ErrTooManyParts) {
		t.Errorf("%d parts: err = %v", len(many), err)
	}
	if _, err := Pick(many[:MaxParts]); err != nil {
		t.Errorf("%d parts: err = %v", MaxParts, err)
	}
	big := append([]iarchive.File{}, stooges[:4]...)
	big[0].Size = MaxFilmBytes
	if _, err := Pick(big); !errors.Is(err, ErrTooManyParts) {
		t.Errorf("past MaxFilmBytes: err = %v", err)
	}
}

func TestSecondsReadsBothForms(t *testing.T) {
	for in, want := range map[string]float64{"1014.36": 1014.36, "29:45": 1785, "1:35:52.5": 5752.5} {
		if got, ok := seconds(in); !ok || got != want {
			t.Errorf("seconds(%q) = %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "abc", "1:x", "0", "-5"} {
		if _, ok := seconds(in); ok {
			t.Errorf("seconds(%q) accepted", in)
		}
	}
}

func TestFileNameIsWhatTheMovieScannerReadsBack(t *testing.T) {
	cases := []struct {
		doc   iarchive.Doc
		name  string
		title string
		year  int
	}{
		{iarchive.Doc{ID: "his_girl_friday", Title: "His Girl Friday", Year: "1940"}, "His Girl Friday (1940).mp4", "His Girl Friday", 1940},
		// A title carrying its own year doesn't get it twice.
		{iarchive.Doc{ID: "x", Title: "Scarlet Street (1945)", Year: "1945"}, "Scarlet Street (1945).mp4", "Scarlet Street", 1945},
		// A colon becomes a space; the date's first four digits are the year.
		{iarchive.Doc{ID: "y", Title: "Nosferatu: A Symphony of Horror", Year: "1922-03-04"}, "Nosferatu A Symphony of Horror (1922).mp4", "Nosferatu A Symphony of Horror", 1922},
		{iarchive.Doc{ID: "z", Title: "Undated", Year: "n.d."}, "Undated.mp4", "Undated", 0},
	}
	root := "/lib"
	for _, c := range cases {
		f := fromDoc(c.doc)
		if got := f.FileName(); got != c.name {
			t.Errorf("FileName(%q) = %q, want %q", c.doc.Title, got, c.name)
			continue
		}
		id := moviescan.ParseMovie(filepath.Join(root, Folder, f.FileName()), root)
		if id == nil || id.Title != c.title || id.Year != c.year {
			t.Errorf("%q parses as %+v, want %q (%d)", f.FileName(), id, c.title, c.year)
		}
	}
}
