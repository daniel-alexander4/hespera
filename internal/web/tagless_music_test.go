package web

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/dhowden/tag"

	"hespera/internal/music"
	"hespera/internal/scan"
)

func taglessMP3(t *testing.T, path string) {
	t.Helper()
	frame := make([]byte, 417)
	copy(frame, []byte{0xFF, 0xFB, 0x90, 0x00})
	copy(frame[10:], filepath.Base(path))
	writeFile(t, path, string(bytes.Repeat(frame, 4)))
}

// Tidy names keeps a file without tags among the folders its album came from,
// leaves one whose artist the folders don't establish where it is, and the
// names it writes read back as the same album.
func TestOrganizeTaglessMusic(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "music", "music")
	known := []string{filepath.Join(root, "Kings", "Prince", "cd2", "01 Stand.mp3"), filepath.Join(root, "Kings", "Prince", "cd1", "01 Dog.mp3")}
	loose := filepath.Join(root, "Frankie Disc 1", "01 Why.mp3")
	for _, p := range append(known, loose) {
		taglessMP3(t, p)
	}
	s := scan.New(h.cfg, h.db)
	if err := s.ScanMusic(ctx, 0, lib); err != nil {
		t.Fatal(err)
	}
	var id int64
	_ = h.db.QueryRow("SELECT id FROM music_tracks WHERE abs_path=?", known[0]).Scan(&id)
	p, err := h.planOrganize(ctx, lib, false)
	if err != nil {
		t.Fatal(err)
	}
	if res := h.runOrganize(ctx, p, 1); res.Moved != 2 || res.Failed != 0 || res.Filled != 0 {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, loose)
	moved := filepath.Join(root, "Kings", "Prince", "2-01 - Stand.mp3")
	if got := pathOfRow(t, h, "music_tracks", id); got != moved {
		t.Fatalf("moved to %s, want %s", got, moved)
	}
	describe := func() (album int64, title string, disc, track int) {
		t.Helper()
		if err := h.db.QueryRow("SELECT album_id, title, disc_no, track_no FROM music_tracks WHERE id=?", id).Scan(&album, &title, &disc, &track); err != nil {
			t.Fatal(err)
		}
		return
	}
	album, _, _, _ := describe()
	if err := s.ScanFiles(ctx, lib, []string{moved}); err != nil {
		t.Fatal(err)
	}
	if a, title, disc, track := describe(); a != album || title != "Stand" || disc != 2 || track != 1 {
		t.Fatalf("read back as album %d %d-%d %q, want album %d 2-1 Stand", a, disc, track, title, album)
	}
}

// The album form gives files without tags their first ones: the title and track
// number the library shows go in with the album, and a placeholder artist
// doesn't.
func TestAlbumEditWritesTaglessFiles(t *testing.T) {
	h := newOpenMediaHandler(t)
	lib, root := ownLibrary(t, h, "music", "music")
	p := filepath.Join(root, "Frankie Disc 1", "01 Why.mp3")
	taglessMP3(t, p)
	if err := scan.New(h.cfg, h.db).ScanMusic(context.Background(), 0, lib); err != nil {
		t.Fatal(err)
	}
	var album int64
	if err := h.db.QueryRow("SELECT album_id FROM music_tracks WHERE abs_path=?", p).Scan(&album); err != nil {
		t.Fatal(err)
	}
	rec := postForm(t, h.Router(), "/music/album/edit?id="+strconv.FormatInt(album, 10), url.Values{"title": {"Best Of"}, "artist": {"Frankie Lymon"}, "year": {"1957"}})
	if rec.Code != 303 {
		t.Fatalf("status %d", rec.Code)
	}
	m, err := music.ReadTrackMeta(p)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "Why" || m.Track != 1 || m.Artist != "Frankie Lymon" || m.Album != "Best Of" || m.Year != 1957 {
		t.Fatalf("tags written = %+v", m)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw, err := tag.ReadFrom(f)
	if err != nil {
		t.Fatal(err)
	}
	if raw.Artist() != "" {
		t.Errorf("artist tag = %q, want none written", raw.Artist())
	}
}
