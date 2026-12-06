package ocw

import (
	"errors"
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

func deriv(name, format, original string, size int64) iarchive.File {
	return iarchive.File{Name: name, Format: format, Source: "derivative", Original: original, SHA1: "cd", Size: size}
}

func upl(name, format, title string, size int64) iarchive.File {
	return iarchive.File{Name: name, Format: format, Title: title, Source: "original", SHA1: "ab", Size: size}
}

// 5.74 Spring 2005 (measured 2026-12-06): MIT uploaded each lecture as a
// RealMedia file and an MP3 only; the archive made an H.264 and a 512 kb MP4
// of each .rm. Those copies are the lectures, one per lecture, H.264 first.
func TestLecturesFallBackToTheArchivesCopiesWhenMITUploadedNoMP4(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		deriv("ocw-5.74-lecture2-220k_512kb.mp4", "512Kb MPEG4", "ocw-5.74-lecture2-220k.rm", 300),
		deriv("ocw-5.74-lecture2-220k.mp4", "h.264", "ocw-5.74-lecture2-220k.rm", 400),
		upl("ocw-5.74-lecture2-220k.rm", "Real Media", "", 130),
		upl("ocw-5.74-lecture2.mp3", "VBR MP3", "", 17),
		deriv("ocw-5.74-lecture10-220k.mp4", "h.264", "ocw-5.74-lecture10-220k.rm", 400),
		deriv("ocw-5.74-lecture10-220k_512kb.mp4", "512Kb MPEG4", "ocw-5.74-lecture10-220k.rm", 300),
		upl("ocw-5.74-lecture10-220k.rm", "Real Media", "", 130),
		{Name: "ocw-5.74-lecture2-220k.srt", Source: "original", Format: "SubRip", SHA1: "12", Size: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "ocw-5.74-lecture2-220k.mp4 ocw-5.74-lecture10-220k.mp4" {
		t.Fatalf("lectures %s", got)
	}
	if ls[0].Captions.Name != "ocw-5.74-lecture2-220k.srt" || ls[1].Captions.Name != "" {
		t.Fatalf("captions %q %q", ls[0].Captions.Name, ls[1].Captions.Name)
	}
	if ls[0].Title != "lecture2" || ls[1].Title != "lecture10" {
		t.Fatalf("titles %q %q", ls[0].Title, ls[1].Title)
	}
}

// A course MIT uploaded any MP4 for takes its originals only, as before: an
// archive copy of an original or of another upload never joins it.
func TestLecturesTakeOriginalsWhenAnyExist(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		orig("lec01.mp4", ""),
		deriv("lec01_512kb.mp4", "512Kb MPEG4", "lec01.mp4", 90),
		deriv("lec02.mp4", "h.264", "lec02.rm", 400),
		upl("lec02.rm", "Real Media", "", 130),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "lec01.mp4" {
		t.Fatalf("lectures %s", got)
	}
}

// 18.03 Fall 2003 uploaded every lecture three times (56k, 80k, 220k .rm).
// The speaker course (MITHS.AudioSpeakerElectronics) uploaded each as an .rm
// and an .ogv; one MP4 copy is made through an .ogv copy of the .rm, the
// title is only on the .rm and the captions are named like the .ogv. Each
// lecture is one file — the copy of the largest upload — titled and
// captioned from its group.
func TestLecturesTakeOneCopyPerLecture(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		upl("mit-ocw-18.03-lec1-05feb2003-56k.rm", "Real Media", "", 12),
		upl("mit-ocw-18.03-lec1-05feb2003-220k.rm", "Real Media", "", 81),
		upl("mit-ocw-18.03-lec1-05feb2003-80k.rm", "Real Media", "", 30),
		deriv("mit-ocw-18.03-lec1-05feb2003-56k.mp4", "h.264", "mit-ocw-18.03-lec1-05feb2003-56k.rm", 305),
		deriv("mit-ocw-18.03-lec1-05feb2003-220k.mp4", "h.264", "mit-ocw-18.03-lec1-05feb2003-220k.rm", 302),
		deriv("mit-ocw-18.03-lec1-05feb2003-80k.mp4", "h.264", "mit-ocw-18.03-lec1-05feb2003-80k.rm", 301),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "mit-ocw-18.03-lec1-05feb2003-220k.mp4" {
		t.Fatalf("18.03 lectures %s", got)
	}

	ls, err = Lectures([]iarchive.File{
		upl("MP_3_of_12-220k.rm", "Real Media", "1. What is your aim?", 699),
		deriv("MP_3_of_12-220k.ogv", "Ogg Video", "MP_3_of_12-220k.rm", 1437),
		deriv("MP_3_of_12-220k.mp4", "h.264", "MP_3_of_12-220k.ogv", 2429), // the .rm's title is two steps back
		upl("MP_3_of_12_220k.ogv", "Ogg Video", "", 1775),
		deriv("MP_3_of_12_220k.mp4", "h.264", "MP_3_of_12_220k.ogv", 2467),
		{Name: "MP_3_of_12_220k.srt", Source: "original", Format: "SubRip", SHA1: "12", Size: 617},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 1 || ls[0].File.Name != "MP_3_of_12_220k.mp4" || ls[0].Title != "1. What is your aim?" || ls[0].Captions.Name != "MP_3_of_12_220k.srt" {
		t.Fatalf("MITHS lectures %+v", ls)
	}
}

// When the copies of the largest upload differ only in format, the H.264 one
// is taken over the 512 kb one, whichever the file list names first.
func TestLecturesPreferTheH264Copy(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		deriv("a_512kb.mp4", "512Kb MPEG4", "a.mov", 300),
		deriv("a.mp4", "h.264", "a.mov", 400),
		upl("a.mov", "QuickTime", "", 130),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "a.mp4" {
		t.Fatalf("lectures %s", got)
	}
}

// The title a copy's upload carries orders the lectures by number, as an
// original's does (6.046's copies are named by date).
func TestLecturesOrderCopiesByTheirUploadsTitles(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		upl("ocw-6.046-02nov2005-220k.rm", "Real Media", "Lecture 14: Competitive Analysis", 125),
		deriv("ocw-6.046-02nov2005-220k.mp4", "h.264", "ocw-6.046-02nov2005-220k.rm", 462),
		upl("ocw-6.046-07sep2005-220k.rm", "Real Media", "Lecture 01: Administrivia", 135),
		deriv("ocw-6.046-07sep2005-220k.mp4", "h.264", "ocw-6.046-07sep2005-220k.rm", 500),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "ocw-6.046-07sep2005-220k.mp4 ocw-6.046-02nov2005-220k.mp4" {
		t.Fatalf("order %s", got)
	}
}

// An item whose copies can't be checked, or that has no MP4 copy at all
// (MIT uploaded only MP3s or RealAudio), still can't be added.
func TestLecturesRefuseAnItemWithNothingPlayable(t *testing.T) {
	_, err := Lectures([]iarchive.File{
		upl("lec1.mp3", "VBR MP3", "", 17),
		upl("lec2.rm", "Real Media", "", 130),
		{Name: "lec2.mp4", Format: "h.264", Source: "derivative", Original: "lec2.rm", Size: 400},  // no checksum
		{Name: "lec3.mp4", Format: "h.264", Source: "derivative", Original: "lec3.rm", SHA1: "cd"}, // no size
		deriv("lec2.ogv", "Ogg Video", "lec2.rm", 300),
	})
	if !errors.Is(err, ErrNoLectures) {
		t.Fatalf("err = %v", err)
	}
}
