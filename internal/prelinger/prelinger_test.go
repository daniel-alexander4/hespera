package prelinger

import (
	"errors"
	"testing"

	"hespera/internal/iarchive"
)

func TestFilterIsTheCollectionsPublicDomainFilms(t *testing.T) {
	if Filter != `collection:(prelinger) AND licenseurl:*publicdomain* AND mediatype:(movies)` {
		t.Fatalf("Filter = %s", Filter)
	}
}

// The file list of Doctorin1946 (2026-12-05), less its thumbnails.
var doctorIn1946 = []iarchive.File{
	{Name: "Doctorin1946.avi", Format: "Cinepack", Source: "original", SHA1: "a1", Size: 59e6},
	{Name: "Doctorin1946.mp4", Format: "h.264", Source: "derivative", SHA1: "b2", Size: 117249712},
	{Name: "Doctorin1946.mpeg", Format: "MPEG2", Source: "original", SHA1: "c3", Size: 520e6},
	{Name: "Doctorin1946.ogv", Format: "Ogg Video", Source: "derivative", SHA1: "d4", Size: 80e6},
	{Name: "Doctorin1946_512kb.mp4", Format: "512Kb MPEG4", Source: "derivative", SHA1: "e5", Size: 79e6},
	{Name: "Doctorin1946_edit.mp4", Format: "HiRes MPEG4", Source: "original", SHA1: "f6", Size: 249e6},
}

func TestPickFileTakesTheH264Copy(t *testing.T) {
	f, err := PickFile("Doctorin1946", doctorIn1946)
	if err != nil || f.Name != "Doctorin1946.mp4" {
		t.Fatalf("PickFile = %+v, %v", f, err)
	}
	// Without it, the 512 kb copy.
	f, err = PickFile("Doctorin1946", append([]iarchive.File{}, doctorIn1946[2:]...))
	if err != nil || f.Name != "Doctorin1946_512kb.mp4" {
		t.Fatalf("PickFile without the h.264 copy = %+v, %v", f, err)
	}
	// Never the MPEG-2 or the MPEG-4 Part 2 "HiRes" original, never a copy
	// with no checksum, and never another item's file.
	_, err = PickFile("Doctorin1946", []iarchive.File{
		doctorIn1946[2], doctorIn1946[5],
		{Name: "Doctorin1946.mp4", Format: "h.264", Size: 9},
		{Name: "Other1950.mp4", Format: "h.264", SHA1: "ab", Size: 9},
	})
	if !errors.Is(err, ErrNoVideo) {
		t.Fatalf("err = %v", err)
	}
}

func TestFileNamePutsTheYearFirstAndKeepsTheID(t *testing.T) {
	f := fromDoc(iarchive.Doc{ID: "Doctorin1946", Title: "Doctor in Industry", Year: "1946"})
	if got := f.FileName(); got != "1946 - Doctor in Industry [Doctorin1946].mp4" {
		t.Fatalf("FileName = %q", got)
	}
	f = fromDoc(iarchive.Doc{ID: "babies_and_breadwinners_2", Title: "Babies and Breadwinners: Part 2", Year: "n.d."})
	if f.Year != "" || f.FileName() != "Babies and Breadwinners Part 2 [babies_and_breadwinners_2].mp4" {
		t.Fatalf("no year: %q / %q", f.Year, f.FileName())
	}
	if got := fromDoc(iarchive.Doc{ID: "x", Title: "X", Year: "1953-05-01"}).Year; got != "1953" {
		t.Fatalf("Year = %q", got)
	}
}
