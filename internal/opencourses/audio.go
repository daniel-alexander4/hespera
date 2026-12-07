package opencourses

import (
	"strconv"

	"hespera/internal/iarchive"
)

// Open Yale's audio-only courses, for Audiobooks → Free audiobooks. The
// Internet Archive holds 42 of Yale's courses as MP3 lectures only (items an
// individual uploaded in 2016, named oyc_<Course>); the add joins a course
// into one m4b with a chapter per lecture. Like the video courses, every file
// is pinned by size and SHA-1 in a generated list (gen/yale_audio.py).

const (
	// MaxAudioLectureBytes caps one MP3 lecture. The largest listed is 94 MB.
	MaxAudioLectureBytes int64 = 512 << 20
	// MaxAudioCoverBytes caps the item tile (about 3 KB).
	MaxAudioCoverBytes int64 = 4 << 20
	// AudioFolder is where the courses go in the Audiobooks library.
	AudioFolder = "Open Yale Courses"
	// AudioAuthor is the book's author when no lecturer is known. The
	// archive's items name none; the generator fills them from Open Yale's
	// own course list.
	AudioAuthor = "Yale University"
)

// CoverFile is an archive file pinned by size and SHA-1.
type CoverFile struct {
	Name, SHA1 string
	Size       int64
}

// AudioCourse is one of Open Yale's audio courses on the Internet Archive.
type AudioCourse struct {
	// ID is the archive item; Title the course's name without the
	// "Open Yale Courses: " every item title starts with.
	ID, Title string
	// Lecturer is the item's creator or, when it names none (all 42 items),
	// the professor Open Yale's site gives (gen/yale_audio.py's LECTURERS);
	// "" when neither does.
	Lecturer string
	// Cover is the item tile, Name "" when the item has none.
	Cover CoverFile
	// Seconds is the whole course's running time, from the archive's list.
	Seconds int
	// Lectures are in number order: N, Title, File, SHA1 and Size.
	Lectures []Lecture
}

// YaleAudio is the list the tab shows, sorted by title. A variable only so a
// test can swap in its own.
var YaleAudio = yaleAudioCourses

// AudioByID is the audio course whose archive item is id.
func AudioByID(id string) (AudioCourse, bool) {
	for _, c := range YaleAudio {
		if c.ID == id {
			return c, true
		}
	}
	return AudioCourse{}, false
}

// Size is the whole course's MP3s.
func (c AudioCourse) Size() int64 {
	var n int64
	for _, l := range c.Lectures {
		n += l.Size
	}
	return n
}

// CoverURL is the archive's picture of the item, for the page to hotlink.
func (c AudioCourse) CoverURL() string { return iarchive.CoverURL(c.ID) }

// Author is the name the book is filed under.
func (c AudioCourse) Author() string {
	if c.Lecturer != "" {
		return c.Lecturer
	}
	return AudioAuthor
}

// RuntimeText is the course's length for a card: "32h 5m".
func (c AudioCourse) RuntimeText() string {
	if c.Seconds <= 0 {
		return ""
	}
	h, m := c.Seconds/3600, c.Seconds%3600/60
	if h == 0 {
		return strconv.Itoa(m) + "m"
	}
	return strconv.Itoa(h) + "h " + strconv.Itoa(m) + "m"
}
