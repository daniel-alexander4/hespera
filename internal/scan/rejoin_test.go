package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogem/id3v2/v2"

	"hespera/internal/music"
)

// inferredComp scans a folder of one track each by Aa, Bb and Cc, which the
// scanner makes a compilation, then gives it a match and each track a play. It
// returns the album and the files.
func (l *pathLib) inferredComp() (album int64, files []string) {
	l.t.Helper()
	for _, act := range []string{"Aa", "Bb", "Cc"} {
		rel := "Hits/" + act + ".mp3"
		l.tagged(rel, act, "Hits")
		files = append(files, filepath.Join(l.root, rel))
	}
	l.scan()
	album = l.album(files[0])
	l.exec(`UPDATE music_albums SET match_status='matched', musicbrainz_id='rg' WHERE id=?`, album)
	l.exec(`INSERT INTO play_history (track_id, library_id, artist_id, album_id) SELECT id, library_id, artist_id, album_id FROM music_tracks`)
	return album, files
}

func (l *pathLib) exec(q string, args ...any) {
	l.t.Helper()
	if _, err := l.db.Exec(q, args...); err != nil {
		l.t.Fatal(err)
	}
}

func (l *pathLib) album(path string) int64 {
	l.t.Helper()
	var id int64
	if err := l.db.QueryRow(`SELECT album_id FROM music_tracks WHERE abs_path=?`, path).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	return id
}

// plays counts the plays that follow the tracks they are of.
func (l *pathLib) plays() (n int) {
	l.t.Helper()
	if err := l.db.QueryRow(`SELECT COUNT(*) FROM play_history p JOIN music_tracks t ON t.id=p.track_id
WHERE p.album_id=t.album_id AND p.artist_id=t.artist_id`).Scan(&n); err != nil {
		l.t.Fatal(err)
	}
	return n
}

func (l *pathLib) retag(path string, f music.TagWriteFields) {
	l.t.Helper()
	if err := music.WriteTrackTags(path, f); err != nil {
		l.t.Fatal(err)
	}
}

// Reading files of an inferred compilation again keeps them on it, with its
// match and every play: one file, all of them, or a changed one on a walk.
func TestInferredCompilationSurvivesRescan(t *testing.T) {
	for name, rescan := range map[string]func(l *pathLib, files []string) error{
		"one file":  func(l *pathLib, files []string) error { return l.s.ScanFiles(context.Background(), l.lib, files[:1]) },
		"all files": func(l *pathLib, files []string) error { return l.s.ScanFiles(context.Background(), l.lib, files) },
		"changed file on a walk": func(l *pathLib, files []string) error {
			l.retag(files[1], music.TagWriteFields{Title: "New title"})
			return l.s.ScanMusic(context.Background(), 0, l.lib)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newPathLib(t)
			comp, files := l.inferredComp()
			if err := rescan(l, files); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if got := l.album(f); got != comp {
					t.Errorf("%s is on album %d, want the compilation %d", filepath.Base(f), got, comp)
				}
			}
			var rg string
			_ = l.db.QueryRow(`SELECT musicbrainz_id FROM music_albums WHERE id=?`, comp).Scan(&rg)
			if rg != "rg" {
				t.Errorf("the compilation's match = %q, want rg", rg)
			}
			if n := l.plays(); n != 3 {
				t.Errorf("plays = %d, want 3", n)
			}
		})
	}
}

// What leaves a compilation on purpose stays off it, and takes its plays along.
func TestDepartureFromCompilation(t *testing.T) {
	ctx := context.Background()
	t.Run("album artist set by a person", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		l.retag(files[0], music.TagWriteFields{AlbumArtist: "Aa"})
		if err := l.s.ScanRetagged(ctx, l.lib, files[:1]); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp {
			t.Error("the retagged track is still on the compilation")
		}
		if n := l.plays(); n != 3 {
			t.Errorf("plays = %d, want 3", n)
		}
	})
	t.Run("album title changed", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		l.retag(files[0], music.TagWriteFields{Album: "Other"})
		if err := l.s.ScanFiles(ctx, l.lib, files[:1]); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp {
			t.Error("a track of another album was put back on the compilation")
		}
	})
	t.Run("year changed", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		l.retag(files[0], music.TagWriteFields{Year: 1999})
		if err := l.s.ScanFiles(ctx, l.lib, files[:1]); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp {
			t.Error("a track of another year was put back on the compilation")
		}
	})
	t.Run("the files say it is a compilation", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		for _, f := range files {
			l.retag(f, music.TagWriteFields{AlbumArtist: "Various Artists"})
		}
		if err := l.s.ScanFiles(ctx, l.lib, files); err != nil {
			t.Fatal(err)
		}
		l.retag(files[0], music.TagWriteFields{AlbumArtist: "Aa"})
		if err := l.s.ScanFiles(ctx, l.lib, files[:1]); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp || l.album(files[1]) != comp {
			t.Error("a track that lost its compilation tag was put back among tracks that have it")
		}
	})
	t.Run("the file says it is not a compilation", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		f, err := id3v2.Open(files[0], id3v2.Options{Parse: true})
		if err != nil {
			t.Fatal(err)
		}
		f.AddTextFrame("TCMP", id3v2.EncodingISO, "0")
		if err := f.Save(); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		if err := l.s.ScanFiles(ctx, l.lib, files[:1]); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp {
			t.Error("a track marked as no compilation was put back on one")
		}
	})
	t.Run("an artist's album is no compilation", func(t *testing.T) {
		l := newPathLib(t)
		l.tagged("Aa/a.mp3", "Aa", "Duets")
		l.tagged("Bb/b.mp3", "Aa", "Duets") // apart, so no folder makes them one
		l.scan()
		p := filepath.Join(l.root, "Bb/b.mp3")
		album := l.album(p)
		l.retag(p, music.TagWriteFields{Artist: "Bb", AlbumArtist: "Bb"})
		if err := l.s.ScanFiles(ctx, l.lib, []string{p}); err != nil {
			t.Fatal(err)
		}
		if l.album(p) == album {
			t.Error("a track retagged off an artist's album was put back on it")
		}
	})
	t.Run("the last two pieces, one at a time", func(t *testing.T) {
		l := newPathLib(t)
		_, files := l.inferredComp()
		if err := os.Remove(files[2]); err != nil {
			t.Fatal(err)
		}
		l.scan()
		for i, act := range []string{"Aa", "Bb"} {
			l.retag(files[i], music.TagWriteFields{AlbumArtist: act})
			if err := l.s.ScanRetagged(ctx, l.lib, files[i:i+1]); err != nil {
				t.Fatal(err)
			}
		}
		if n := l.plays(); n != 2 {
			t.Errorf("plays = %d, want 2", n)
		}
	})
	t.Run("retagged as one act's album", func(t *testing.T) {
		l := newPathLib(t)
		comp, files := l.inferredComp()
		for _, f := range files[:2] {
			l.retag(f, music.TagWriteFields{Artist: "Aa"})
		}
		if err := l.s.ScanFiles(ctx, l.lib, files); err != nil {
			t.Fatal(err)
		}
		if l.album(files[0]) == comp || l.album(files[0]) != l.album(files[1]) {
			t.Error("two of three tracks by one act went back on the compilation")
		}
		if n := l.plays(); n != 3 {
			t.Errorf("plays = %d, want 3", n)
		}
	})
}

// A track that moves to another album or artist keeps its plays when the row
// it left is cleaned up.
func TestPlaysFollowATrackToItsNewAlbumAndArtist(t *testing.T) {
	for name, f := range map[string]music.TagWriteFields{
		"album": {Album: "Second"}, "album artist": {AlbumArtist: "Someone Else"}, "artist": {Artist: "Someone Else", AlbumArtist: "First Artist"},
	} {
		l := newPathLib(t)
		l.tagged("a.mp3", "First Artist", "First")
		l.scan()
		l.exec(`INSERT INTO play_history (track_id, library_id, artist_id, album_id) SELECT id, library_id, artist_id, album_id FROM music_tracks`)
		p := filepath.Join(l.root, "a.mp3")
		l.retag(p, f)
		if err := l.s.ScanRetagged(context.Background(), l.lib, []string{p}); err != nil {
			t.Fatal(err)
		}
		if n := l.plays(); n != 1 {
			t.Errorf("%s changed: plays = %d, want 1", name, n)
		}
	}
}

// A file without tags moved to another folder is on another album; its plays
// go with it.
func TestPlaysFollowAMovedTaglessFile(t *testing.T) {
	l := newPathLib(t)
	l.tagless("Aa/One/x.mp3")
	l.scan()
	l.exec(`INSERT INTO play_history (track_id, library_id, artist_id, album_id) SELECT id, library_id, artist_id, album_id FROM music_tracks`)
	if err := os.MkdirAll(filepath.Join(l.root, "Bb", "Two"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(l.root, "Aa/One/x.mp3"), filepath.Join(l.root, "Bb/Two/x.mp3")); err != nil {
		t.Fatal(err)
	}
	l.scan()
	l.want("Bb/Two/x.mp3", "Bb / Two (0) / 0-0 x [Bb]")
	if n := l.plays(); n != 1 {
		t.Fatalf("plays = %d, want 1", n)
	}
}
