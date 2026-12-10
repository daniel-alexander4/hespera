package soundies

import (
	"errors"
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

// The words are matched in the title or subject only, inside the
// public-domain mark, and the OR stays inside its parentheses: a filter
// whose OR leaked would let iarchive.Lookup's "AND identifier:" bind to one
// side and accept any item.
func TestFilterIsTitleOrSubjectInsideThePublicDomainMark(t *testing.T) {
	if !strings.HasPrefix(Filter, "(title:(") || !strings.Contains(Filter, ") OR subject:(") ||
		!strings.HasSuffix(Filter, `)) AND licenseurl:*publicdomain* AND mediatype:(movies)`) {
		t.Fatalf("Filter = %s", Filter)
	}
	depth := 0
	for i, r := range Filter {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 && strings.HasPrefix(Filter[i:], " OR ") {
			t.Fatalf("an OR outside the parentheses at %d", i)
		}
	}
}

// soundieN is SoundieN's file list (2026-12-09), less its thumbnails.
var soundieN = []iarchive.File{
	{Name: "SoundieN.mp4", Format: "h.264", SHA1: "a1", Size: 15441156},
	{Name: "SoundieN.mpeg", Format: "MPEG2", SHA1: "b2", Size: 70515097},
	{Name: "SoundieN.ogv", Format: "Ogg Video", SHA1: "c3", Size: 10524930},
	{Name: "SoundieN_512kb.mp4", Format: "512Kb MPEG4", SHA1: "d4", Size: 10816794},
	{Name: "SoundieN_edit.mp4", Format: "HiRes MPEG4", SHA1: "e5", Size: 67275916},
}

func TestPickFileGoesByFormatNotName(t *testing.T) {
	if f, err := PickFile(soundieN); err != nil || f.Name != "SoundieN.mp4" {
		t.Fatalf("SoundieN: %+v, %v", f, err)
	}
	// Without the h.264 copy, the 512 kb one — never the larger HiRes edit.
	if f, err := PickFile(soundieN[1:]); err != nil || f.Name != "SoundieN_512kb.mp4" {
		t.Fatalf("without h.264: %+v, %v", f, err)
	}
	// ja-da: the archive's "h.264 IA" copy before the 352 MB upload.
	jada := []iarchive.File{
		{Name: "Ja-Da.ia.mp4", Format: "h.264 IA", SHA1: "a", Size: 17723563},
		{Name: "Ja-Da.mp4", Format: "MPEG4", SHA1: "b", Size: 352336174},
	}
	if f, err := PickFile(jada); err != nil || f.Name != "Ja-Da.ia.mp4" {
		t.Fatalf("ja-da: %+v, %v", f, err)
	}
	// hut_sut_song: only its uploaded MPEG4.
	hut := []iarchive.File{
		{Name: "hut_sut_song.mp4", Format: "MPEG4", SHA1: "a", Size: 30675115},
		{Name: "hut_sut_song.ogv", Format: "Ogg Video", SHA1: "b", Size: 11931527},
	}
	if f, err := PickFile(hut); err != nil || f.Name != "hut_sut_song.mp4" {
		t.Fatalf("hut_sut_song: %+v, %v", f, err)
	}
	// Two of one format: the larger.
	two := []iarchive.File{
		{Name: "trailer.mp4", Format: "h.264", SHA1: "a", Size: 9},
		{Name: "film.mp4", Format: "h.264", SHA1: "b", Size: 90},
	}
	if f, err := PickFile(two); err != nil || f.Name != "film.mp4" {
		t.Fatalf("two: %+v, %v", f, err)
	}
}

func TestPickFileRefusesWhatABrowserCantPlayOrTheArchiveCantVouchFor(t *testing.T) {
	for name, files := range map[string][]iarchive.File{
		"originals only": {soundieN[1], soundieN[2], soundieN[4]},
		"no checksum":    {{Name: "a.mp4", Format: "h.264", Size: 9}},
		"no size":        {{Name: "a.mp4", Format: "h.264", SHA1: "a"}},
		"not an mp4":     {{Name: "a.m4v", Format: "h.264", SHA1: "a", Size: 9}},
	} {
		if _, err := PickFile(files); !errors.Is(err, ErrNoVideo) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestFileNamePutsTheYearFirst(t *testing.T) {
	f := fromDoc(iarchive.Doc{ID: "soundie_8", Title: `Snader Telescription - "Daddy"`, Year: "1951"})
	if got := f.FileName(); !strings.HasPrefix(got, "1951 - ") || !strings.HasSuffix(got, " [soundie_8].mp4") {
		t.Fatalf("FileName = %q", got)
	}
	if f := fromDoc(iarchive.Doc{ID: "SoundieJ", Title: "Soundie - Stardust"}); f.Year != "" || !strings.HasPrefix(f.FileName(), "Soundie") {
		t.Fatalf("no year: %+v %q", f, f.FileName())
	}
}
