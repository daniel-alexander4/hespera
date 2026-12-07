package opencourses

import (
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

// The audio list holds only what an add may fetch: every lecture and cover
// pinned by name, size and SHA-1, lectures in number order, titles without
// the archive's "Open Yale Courses: " prefix.
func TestYaleAudioListIsPinned(t *testing.T) {
	if len(YaleAudio) != 42 {
		t.Fatalf("%d audio courses, want the archive's 42", len(YaleAudio))
	}
	seen := map[string]bool{}
	for _, c := range YaleAudio {
		if !strings.HasPrefix(c.ID, "oyc_") || !iarchive.ValidID(c.ID) || seen[c.ID] {
			t.Fatalf("course id %q", c.ID)
		}
		seen[c.ID] = true
		if c.Title == "" || strings.HasPrefix(c.Title, "Open Yale") {
			t.Fatalf("%s: title %q", c.ID, c.Title)
		}
		if c.Cover.Name == "" || !sha1Hex.MatchString(c.Cover.SHA1) || c.Cover.Size <= 0 || c.Cover.Size > MaxAudioCoverBytes {
			t.Fatalf("%s: cover %+v", c.ID, c.Cover)
		}
		if len(c.Lectures) < 20 {
			t.Fatalf("%s: %d lectures", c.ID, len(c.Lectures))
		}
		for i, l := range c.Lectures {
			if !strings.HasSuffix(l.File, ".mp3") || !sha1Hex.MatchString(l.SHA1) || l.Size <= 0 || l.Size > MaxAudioLectureBytes || l.Title == "" {
				t.Fatalf("%s: lecture %+v", c.ID, l)
			}
			if i > 0 && l.N <= c.Lectures[i-1].N {
				t.Fatalf("%s: lecture %d follows %d", c.ID, l.N, c.Lectures[i-1].N)
			}
		}
		if got, ok := AudioByID(c.ID); !ok || got.ID != c.ID {
			t.Fatalf("AudioByID(%s) = %v", c.ID, ok)
		}
	}
	if _, ok := AudioByID("OpenYaleCoursePhilosophyOfDeath"); ok {
		t.Fatal("a video course's item is in the audio list")
	}
}

// Every course names its professor (from Open Yale's own list, since the
// archive's items name none), and the book is filed under them.
func TestYaleAudioCoursesNameTheirLecturer(t *testing.T) {
	for _, c := range YaleAudio {
		if strings.TrimSpace(c.Lecturer) == "" || c.Author() != c.Lecturer {
			t.Errorf("%s: lecturer %q, author %q", c.ID, c.Lecturer, c.Author())
		}
	}
	if c, _ := AudioByID("oyc_Game_Theory"); c.Lecturer != "Ben Polak" {
		t.Errorf("Game Theory's lecturer = %q", c.Lecturer)
	}
}

func TestAudioCourseCardText(t *testing.T) {
	c := AudioCourse{Seconds: 32*3600 + 5*60 + 59, Lectures: []Lecture{{Size: 2}, {Size: 3}}}
	if c.RuntimeText() != "32h 5m" || c.Size() != 5 || c.Author() != AudioAuthor {
		t.Fatalf("%q %d %q", c.RuntimeText(), c.Size(), c.Author())
	}
	if (AudioCourse{Seconds: 59 * 60}).RuntimeText() != "59m" || (AudioCourse{}).RuntimeText() != "" {
		t.Fatal("short runtimes")
	}
	if (AudioCourse{Lecturer: "Ben Polak"}).Author() != "Ben Polak" {
		t.Fatal("a named lecturer isn't the author")
	}
}
