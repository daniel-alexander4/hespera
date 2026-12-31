package scan

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"hespera/internal/config"
)

// taglessMP3 writes an MP3 with audio frames and no tag. The path is worked
// into the audio so no two files share a checksum.
func taglessMP3(t *testing.T, path string) {
	t.Helper()
	frame := make([]byte, 417)
	copy(frame, []byte{0xFF, 0xFB, 0x90, 0x00})
	copy(frame[10:], path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat(frame, 4), 0o644); err != nil {
		t.Fatal(err)
	}
}

type pathLib struct {
	t    *testing.T
	db   *sql.DB
	s    *Scanner
	lib  int64
	root string
}

func newPathLib(t *testing.T) *pathLib {
	root := t.TempDir()
	db := openTestDB(t)
	return &pathLib{t: t, db: db, root: root, lib: seedLibrary(t, db, "M", "music", root),
		s: New(config.Config{MediaRoot: root, DataDir: t.TempDir()}, db)}
}

func (l *pathLib) tagless(rel ...string) {
	l.t.Helper()
	for _, r := range rel {
		taglessMP3(l.t, filepath.Join(l.root, r))
	}
}

func (l *pathLib) tagged(rel, artist, album string) {
	l.t.Helper()
	writeMinimalMP3(l.t, filepath.Join(l.root, rel), artist, album, "Tagged "+rel, 9)
}

func (l *pathLib) scan() {
	l.t.Helper()
	if err := l.s.ScanMusic(context.Background(), 0, l.lib); err != nil {
		l.t.Fatal(err)
	}
}

// row describes a track: "album artist / album (year) / disc-track title [track artist]".
func (l *pathLib) row(rel string) string {
	l.t.Helper()
	var aa, album, title, artist string
	var year, disc, track int
	err := l.db.QueryRow(`SELECT aa.name, al.title, al.year, t.disc_no, t.track_no, t.title, ar.name
FROM music_tracks t JOIN music_albums al ON al.id=t.album_id
JOIN music_artists aa ON aa.id=al.album_artist_id JOIN music_artists ar ON ar.id=t.artist_id
WHERE t.abs_path=?`, filepath.Join(l.root, rel)).Scan(&aa, &album, &year, &disc, &track, &title, &artist)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%s / %s (%d) / %d-%d %s [%s]", aa, album, year, disc, track, title, artist)
}

func (l *pathLib) want(rel, want string) {
	l.t.Helper()
	if got := l.row(rel); got != want {
		l.t.Errorf("%s\n  got  %s\n  want %s", rel, got, want)
	}
}

// Files with no tags are filed by their folders; what the folders do not
// establish stays unknown.
func TestScanFilesTaglessMP3ByFolder(t *testing.T) {
	l := newPathLib(t)
	// Artist/Album, with a track number the folder can hold and one it can't.
	l.tagless("The Shirelles/Greatest Hits (1963)/01 Baby.mp3", "The Shirelles/Greatest Hits (1963)/99 Tears.mp3")
	// A disc folder is part of the album above it.
	l.tagless("Adam/Kings/cd2/01 Dog.mp3")
	// Tidy names' own multi-disc names read back the same.
	l.tagless("Adam/Prince/2-05 - Stand.mp3")
	// One folder: an artist the library has, or an album by nobody known.
	l.tagged("Kool/Wild/a.mp3", "Kool", "Wild")
	l.tagless("kool/Loose.mp3", "Frankie Disc 1/03 - Why.mp3", "Frankie Disc 1/x.mp3", "Frankie Disc 1/y.mp3")
	// A folder of many acts is nobody's name, however deep it is.
	for i, act := range []string{"Aa", "Bb", "Cc"} {
		l.tagged(fmt.Sprintf("Z Soul/%s/%d.mp3", act, i), act, "Album "+act)
	}
	l.tagless("Z Soul/0 First walked/song.mp3", "Z Soul/Teenagers/song.mp3", "Z Soul/Elvis/My Aim/song.mp3")
	// An artist's own folder keeps its name beside a second billing.
	l.tagged("Costello/One/a.mp3", "Elvis Costello", "One")
	l.tagged("Costello/Two/a.mp3", "Elvis Costello & The Attractions", "Two")
	l.tagless("Costello/Three/song.mp3")
	// In the library's root there is no folder to go by.
	l.tagless("root song.mp3")
	// Various artists: the file name credits the track.
	l.tagless("Various Artists/Hits/Sam - Song.mp3")
	// Not audio at all.
	if err := os.WriteFile(filepath.Join(l.root, "Kool", "page.mp3"), bytes.Repeat([]byte("<html>"), 300), 0o644); err != nil {
		t.Fatal(err)
	}
	l.scan()

	l.want("The Shirelles/Greatest Hits (1963)/01 Baby.mp3", "The Shirelles / Greatest Hits (1963) / 0-1 Baby [The Shirelles]")
	l.want("The Shirelles/Greatest Hits (1963)/99 Tears.mp3", "The Shirelles / Greatest Hits (1963) / 0-0 99 Tears [The Shirelles]")
	l.want("Adam/Kings/cd2/01 Dog.mp3", "Adam / Kings (0) / 2-1 Dog [Adam]")
	l.want("Adam/Prince/2-05 - Stand.mp3", "Adam / Prince (0) / 2-5 Stand [Adam]")
	l.want("kool/Loose.mp3", "Kool / Unknown Album (0) / 0-0 Loose [Kool]")
	l.want("Frankie Disc 1/03 - Why.mp3", "Unknown Artist / Frankie Disc 1 (0) / 0-3 Why [Unknown Artist]")
	l.want("Z Soul/0 First walked/song.mp3", "Unknown Artist / 0 First walked (0) / 0-0 song [Unknown Artist]")
	l.want("Z Soul/Teenagers/song.mp3", "Unknown Artist / Teenagers (0) / 0-0 song [Unknown Artist]")
	l.want("Z Soul/Elvis/My Aim/song.mp3", "Elvis / My Aim (0) / 0-0 song [Elvis]")
	l.want("Costello/Three/song.mp3", "Costello / Three (0) / 0-0 song [Costello]")
	l.want("root song.mp3", "Unknown Artist / Unknown Album (0) / 0-0 root song [Unknown Artist]")
	l.want("Various Artists/Hits/Sam - Song.mp3", "Various Artists / Hits (0) / 0-0 Song [Sam]")
	l.want("Kool/page.mp3", sql.ErrNoRows.Error())
}

// A file without tags in a folder that is mostly one album is on that album,
// under the album's own names; in a folder of odds and ends it is not.
func TestTaglessFileJoinsItsFoldersAlbum(t *testing.T) {
	l := newPathLib(t)
	l.tagged("dl/aim/2.mp3", "Elvis Costello", "My Aim Is True")
	l.tagged("dl/aim/3.mp3", "Elvis Costello", "My Aim Is True")
	l.tagless("dl/aim/1 Alison.mp3")
	l.tagged("mixed/odd.mp3", "Somebody", "Some Album")
	l.tagless("mixed/a.mp3", "mixed/b.mp3")
	// Two albums side by side: neither is the folder's.
	l.tagged("two/a.mp3", "Somebody", "First")
	l.tagged("two/b.mp3", "Somebody", "Second")
	l.tagged("two/b2.mp3", "Somebody", "Second")
	l.tagged("two/b3.mp3", "Somebody", "Second")
	l.tagless("two/c.mp3")
	// An album in a folder below says nothing about the one above.
	l.tagged("deep/Sub/a.mp3", "Somebody", "Below")
	l.tagless("deep/x.mp3")
	l.scan()
	l.want("dl/aim/1 Alison.mp3", "Elvis Costello / My Aim Is True (0) / 0-1 Alison [Elvis Costello]")
	l.want("mixed/a.mp3", "Unknown Artist / mixed (0) / 0-0 a [Unknown Artist]")
	l.want("two/c.mp3", "Unknown Artist / two (0) / 0-0 c [Unknown Artist]")
	l.want("deep/x.mp3", "Unknown Artist / deep (0) / 0-0 x [Unknown Artist]")
}

// Reading a file again files it where it was: the same rows, with the match
// the album has since gained and a title MusicBrainz corrected.
func TestTaglessRescanKeepsItsAlbum(t *testing.T) {
	l := newPathLib(t)
	files := []string{"Shirelles/Hits/01 Baby.mp3", "Shirelles/Hits/02 Will.mp3", "Shirelles/Hits/03 You.mp3"}
	l.tagless(files...)
	l.scan()
	if _, err := l.db.Exec(`UPDATE music_albums SET title='The Hits', match_status='matched', musicbrainz_id='rg'`); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, filepath.Join(l.root, f))
	}
	for _, set := range [][]string{paths[:1], paths} {
		if err := l.s.ScanFiles(context.Background(), l.lib, set); err != nil {
			t.Fatal(err)
		}
		var n int
		var rg string
		if err := l.db.QueryRow(`SELECT COUNT(*), MAX(musicbrainz_id) FROM music_albums`).Scan(&n, &rg); err != nil {
			t.Fatal(err)
		}
		if n != 1 || rg != "rg" {
			t.Fatalf("rescanning %d files: %d albums, match %q; want the one matched album", len(set), n, rg)
		}
	}
	l.want(files[0], "Shirelles / The Hits (0) / 0-1 Baby [Shirelles]")
}

// A file whose tags name either the artist or the album is filed by its tags.
func TestTaggedArtistOrAlbumIsNotFiledByFolder(t *testing.T) {
	l := newPathLib(t)
	l.tagged("Folder/Sub/a.mp3", "Real Artist", "")
	l.tagged("Folder/Sub/b.mp3", "", "Real Album")
	l.scan()
	l.want("Folder/Sub/a.mp3", "Real Artist / Unknown Album (0) / 0-9 Tagged Folder/Sub/a.mp3 [Real Artist]")
	l.want("Folder/Sub/b.mp3", "Unknown Artist / Real Album (0) / 0-9 Tagged Folder/Sub/b.mp3 [Unknown Artist]")
}
