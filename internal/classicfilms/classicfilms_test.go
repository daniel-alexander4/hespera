package classicfilms

import (
	"errors"
	"path/filepath"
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

func TestPickFileTakesTheBestPlayableCopy(t *testing.T) {
	f, err := PickFile(hisGirlFriday)
	if err != nil || f.Name != "his_girl_friday.mp4" {
		t.Fatalf("PickFile = %+v, %v", f, err)
	}
	// An uploaded MPEG-4 (house_on_haunted_hill_ipod) beats the 512 kb copy.
	f, err = PickFile([]iarchive.File{
		{Name: "house_on_haunted_hill_512kb.mp4", Format: "512Kb MPEG4", SHA1: "a", Size: 3},
		{Name: "house_on_haunted_hill.mp4", Format: "MPEG4", Source: "original", SHA1: "b", Size: 8},
	})
	if err != nil || f.Name != "house_on_haunted_hill.mp4" {
		t.Fatalf("MPEG4 original: %+v, %v", f, err)
	}
	// Only the 512 kb copy (BattleshipPotemkin): that one.
	f, err = PickFile(hisGirlFriday[1:])
	if err != nil || f.Name != "his_girl_friday_512kb.mp4" {
		t.Fatalf("512 kb only: %+v, %v", f, err)
	}
}

func TestPickFileRefusesWhatIsNotOnePlayableFilm(t *testing.T) {
	// No checksum, no size, or not an .mp4: never picked.
	_, err := PickFile([]iarchive.File{
		hisGirlFriday[1], hisGirlFriday[2],
		{Name: "a.mp4", Format: "h.264", Size: 9},
		{Name: "b.mp4", Format: "h.264", SHA1: "ab"},
		{Name: "c.mkv", Format: "h.264", SHA1: "ab", Size: 9},
	})
	if !errors.Is(err, ErrNoVideo) {
		t.Fatalf("err = %v", err)
	}
	// Two at the best format (3stooges: four shorts) is not one film, even
	// with a single file at a lower one.
	_, err = PickFile([]iarchive.File{
		{Name: "one.mp4", Format: "h.264", SHA1: "a", Size: 9},
		{Name: "two.mp4", Format: "h.264", SHA1: "b", Size: 9},
		{Name: "one_512kb.mp4", Format: "512Kb MPEG4", SHA1: "c", Size: 9},
	})
	if !errors.Is(err, ErrSeveralParts) {
		t.Fatalf("err = %v", err)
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
