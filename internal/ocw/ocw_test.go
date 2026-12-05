package ocw

import (
	"errors"
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

func orig(name, title string) iarchive.File {
	return iarchive.File{Name: name, Title: title, Source: "original", Format: "MPEG4", SHA1: "ab", Size: 100}
}

func names(ls []Lecture) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.File.Name)
	}
	return out
}

func TestFilterIsMITsOwnVideoUploads(t *testing.T) {
	if Filter != `uploader:"ocw-prod@mit.edu" AND mediatype:(movies)` {
		t.Fatalf("Filter = %s", Filter)
	}
}

// 18.06 Spring 2005: numbered titles, numbered names, an .srt beside each,
// and the archive's own copies (.ia.mp4, .ogv) that must never be picked.
func TestLecturesTakesMITsMP4sWithTheirCaptions(t *testing.T) {
	files := []iarchive.File{
		orig("10.mp4", "10. The Four Fundamental Subspaces"),
		orig("02.mp4", "2. Elimination with Matrices"),
		orig("01.mp4", "1. The Geometry of Linear Equations"),
		{Name: "01.ia.mp4", Source: "derivative", Format: "h.264 IA", SHA1: "cd", Size: 90},
		{Name: "01.ogv", Source: "derivative", Format: "Ogg Video", SHA1: "ef", Size: 90},
		{Name: "01.srt", Source: "original", Format: "SubRip", SHA1: "12", Size: 30},
		{Name: "02.srt", Source: "original", Format: "SubRip", SHA1: "34", Size: 0},
		{Name: "03.mp4", Source: "original", Format: "MPEG4", Size: 100}, // no checksum: can't be checked
	}
	ls, err := Lectures(files)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "01.mp4 02.mp4 10.mp4" {
		t.Fatalf("order %s", got)
	}
	if ls[0].Captions.Name != "01.srt" || ls[1].Captions.Name != "" || ls[2].Captions.Name != "" {
		t.Fatalf("captions %+v", ls)
	}
	if ls[0].Title != "1. The Geometry of Linear Equations" {
		t.Fatalf("title %q", ls[0].Title)
	}
}

// 6.046 Fall 2005 names its files by date, so the file names alone put
// lecture 14 first; the titles' numbers put it right.
func TestLecturesFollowTheTitlesNumbersOverDatedFileNames(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		orig("ocw-6.046-02nov2005-220k.mp4", "Lecture 14: Competitive Analysis"),
		orig("ocw-6.046-07sep2005-220k.mp4", "Lecture 01: Administrivia"),
		orig("ocw-6.046-12sep2005-220k.mp4", "Lecture 2: Asymptotic Notation"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "ocw-6.046-07sep2005-220k.mp4 ocw-6.046-12sep2005-220k.mp4 ocw-6.046-02nov2005-220k.mp4" {
		t.Fatalf("order %s", got)
	}
}

// 8.04 Spring 2016 numbers its clips L1.1, L1.2 … L10.1.
func TestLecturesOrderDottedNumbers(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		orig("c.mp4", "L10.1 Scattering"),
		orig("b.mp4", "L1.2 Superposition"),
		orig("d.mp4", "L2.1 Wavefunctions"),
		orig("a.mp4", "L1.1 Quantum mechanics as a framework"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "a.mp4 b.mp4 d.mp4 c.mp4" {
		t.Fatalf("order %s", got)
	}
}

// 18.06SC's titles carry no numbers, so the file names decide; one
// unnumbered title is enough to fall back.
func TestLecturesFallBackToNaturalFileOrder(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		orig("MIT18_06SC_110531_A2_300k.mp4", "Properties of Determinants"),
		orig("MIT18_06SC_110526_B2_300k.mp4", "Computing the Four Fundamental Subspaces"),
		orig("MIT18_06SC_110526_A1_300k.mp4", "Inverse Matrices"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ls), " "); got != "MIT18_06SC_110526_A1_300k.mp4 MIT18_06SC_110526_B2_300k.mp4 MIT18_06SC_110531_A2_300k.mp4" {
		t.Fatalf("order %s", got)
	}
	mixed, err := Lectures([]iarchive.File{
		orig("lec2.mp4", "Lecture 1: Intro"), // a title that disagrees with its file name
		orig("lec1.mp4", "Course overview"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(mixed), " "); got != "lec1.mp4 lec2.mp4" {
		t.Fatalf("one unnumbered title should fall back to file order: %s", got)
	}
}

// 6.00SC Spring 2011 uploads have no titles at all.
func TestLecturesNameUntitledVideosFromTheFile(t *testing.T) {
	ls, err := Lectures([]iarchive.File{
		orig("MIT6_00SCS11_lec10_300k.mp4", ""),
		orig("MIT6_00SCS11_lec01_300k.mp4", ""),
		orig("MIT6_00SCS11_lec02_300k.mp4", ""),
	})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, l := range ls {
		titles = append(titles, l.Title)
	}
	if got := strings.Join(titles, "|"); got != "lec01|lec02|lec10" {
		t.Fatalf("titles %s", got)
	}
}

func TestLecturesRefuseAnItemWithNoLecture(t *testing.T) {
	_, err := Lectures([]iarchive.File{
		{Name: "a.ogv", Source: "derivative", Format: "Ogg Video", SHA1: "ab", Size: 9},
		{Name: "a.mov", Source: "original", Format: "QuickTime", SHA1: "ab", Size: 9},
	})
	if !errors.Is(err, ErrNoLectures) {
		t.Fatalf("err = %v", err)
	}
	var many []iarchive.File
	for i := 0; i <= MaxLectures; i++ {
		many = append(many, orig(strings.Repeat("x", i+1)+".mp4", ""))
	}
	if _, err := Lectures(many); err == nil {
		t.Fatal("an item past MaxLectures was taken for a course")
	}
}

func TestFileNameKeepsCourseOrderAndASafeName(t *testing.T) {
	l := Lecture{Title: "Lecture 1: What is Computation?"}
	if got := l.FileName(0, 9); got != "01 - Lecture 1 What is Computation.mp4" {
		t.Fatalf("FileName = %q", got)
	}
	if got := l.FileName(6, 215); got != "007 - Lecture 1 What is Computation.mp4" {
		t.Fatalf("FileName = %q", got)
	}
	if got := (Lecture{Title: "/"}).FileName(2, 5); got != "03 - Lecture 3.mp4" {
		t.Fatalf("FileName = %q", got)
	}
	c := Course{ID: "MIT18.06S05_MP4", Title: "MIT 18.06 Linear Algebra, Spring 2005"}
	if got := c.FolderName(); got != "MIT 18.06 Linear Algebra, Spring 2005 [MIT18.06S05_MP4]" {
		t.Fatalf("FolderName = %q", got)
	}
}
