// Package organize works out the tidy name a matched media file takes inside
// its library, in the layout Plex documents (and Hespera's own scanners read
// back to the same show, episode or film): pure functions, no I/O. The web
// package plans and performs the moves.
package organize

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"hespera/internal/gutenberg"
)

// part makes one path component safe, falling back when nothing is left.
func part(s, fallback string) string { return gutenberg.SafeName(s, fallback) }

// maxName is the longest name SafeName keeps, in bytes.
const maxName = 120

// fit cuts a safe name to n bytes on a character boundary, dropping the
// trailing dots and spaces SafeName drops.
func fit(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimRight(s[:n], ". ")
}

// withYear is the safe "Name (Year)", or the bare name when the year is
// unknown. A long name is shortened, never the year: the year is what tells
// two films of one title apart, and a reader of the name looks for it last.
func withYear(name string, year int, fallback string) string {
	safe := part(name, fallback)
	if year <= 0 {
		return safe
	}
	suffix := fmt.Sprintf(" (%d)", year)
	return fit(safe, maxName-len(suffix)) + suffix
}

// TV is the path, relative to a TV library's root, of a matched episode
// file: "Show (Year)/Season 03/Show (Year) - S03E01 - Title.ext". Season 0
// goes in "Specials". A file holding several episodes names the first and
// last ("S01E01-E02"). An unknown episode title is left out.
func TV(show string, year, season int, episodes []int, title, ext string) string {
	showDir := withYear(show, year, "Unknown Show")
	seasonDir := "Specials"
	if season > 0 {
		seasonDir = fmt.Sprintf("Season %02d", season)
	}
	code := fmt.Sprintf("S%02dE%02d", season, episodes[0])
	if last := episodes[len(episodes)-1]; len(episodes) > 1 && last != episodes[0] {
		code += fmt.Sprintf("-E%02d", last)
	}
	// The episode code is never what a long name loses: the show is
	// shortened to leave room for it, and the title gets what is left.
	name := fit(showDir, maxName-len(" - "+code)) + " - " + code
	if t := part(title, ""); t != "" && len(name)+len(" - ") < maxName {
		name = fit(name+" - "+t, maxName)
	}
	return showDir + "/" + seasonDir + "/" + name + ext
}

// Movie is a matched film's path below the folder it is filed in:
// "Title (Year)/Title (Year).ext".
func Movie(title string, year int, ext string) string {
	name := withYear(title, year, "Unknown Film")
	return name + "/" + name + ext
}

// Music is a track's path relative to a music library's root:
// "Album Artist/Album (Year)/NN - Title.ext", with the disc in front of the
// track number ("2-05 - Title.ext") when the album has more than one disc,
// and no number when the track has none.
func Music(artist, album string, year, disc int, multiDisc bool, track int, title, ext string) string {
	name := part(title, "Unknown Title")
	switch {
	case track > 0 && multiDisc && disc > 0:
		name = fmt.Sprintf("%d-%02d - %s", disc, track, name)
	case track > 0:
		name = fmt.Sprintf("%02d - %s", track, name)
	}
	return part(artist, "Unknown Artist") + "/" + withYear(album, year, "Unknown Album") + "/" + name + ext
}

// leadingNumber is a track number a title taken from a file name starts
// with: "09 Shake A Leg", "10. Its A Game", "03 - Pink Houses".
var leadingNumber = regexp.MustCompile(`^(\d{1,3})(?:\s*[-._)]\s*|\s+)(.+)$`)

// StripTrackNumber splits a title that came from a file name into the track
// number it starts with and the rest. The number must be one the album can
// hold (1..maxTrack, the album's track count), so a song whose name starts
// with a number ("99 Problems" on a 13-track album) is left alone, and the
// rest must hold a letter.
func StripTrackNumber(title string, maxTrack int) (string, int, bool) {
	m := leadingNumber.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil {
		return "", 0, false
	}
	var n int
	fmt.Sscanf(m[1], "%d", &n)
	rest := strings.TrimSpace(m[2])
	if n < 1 || n > maxTrack || !strings.ContainsFunc(rest, unicode.IsLetter) {
		return "", 0, false
	}
	return rest, n, true
}
