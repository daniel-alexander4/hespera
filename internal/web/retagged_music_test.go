package web

import (
	"context"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"

	"hespera/internal/music"
	"hespera/internal/scan"
)

// Rescanning a compilation the scanner inferred keeps it whole; giving a track
// or the album its own album artist in an editor takes it off.
func TestInferredCompilationInTheEditors(t *testing.T) {
	setup := func(t *testing.T) (*Handler, []string, int64) {
		h := newOpenMediaHandler(t)
		lib, root := ownLibrary(t, h, "music", "music")
		var files []string
		for _, act := range []string{"Aa", "Bb", "Cc"} {
			p := filepath.Join(root, "Hits", act+".mp3")
			taglessMP3(t, p)
			if err := music.WriteTrackTags(p, music.TagWriteFields{Artist: act, Album: "Hits", Title: act}); err != nil {
				t.Fatal(err)
			}
			files = append(files, p)
		}
		if err := scan.New(h.cfg, h.db).ScanMusic(context.Background(), 0, lib); err != nil {
			t.Fatal(err)
		}
		var comp int64
		if err := h.db.QueryRow("SELECT id FROM music_albums WHERE is_compilation=1").Scan(&comp); err != nil {
			t.Fatal(err)
		}
		return h, files, comp
	}
	onComp := func(h *Handler, comp int64) (n int) {
		_ = h.db.QueryRow("SELECT COUNT(*) FROM music_tracks WHERE album_id=?", comp).Scan(&n)
		return n
	}
	t.Run("rescan", func(t *testing.T) {
		h, _, comp := setup(t)
		rec := postForm(t, h.Router(), "/music/album/rescan", url.Values{"album_id": {strconv.FormatInt(comp, 10)}})
		if n := onComp(h, comp); n != 3 || rec.Code != 303 {
			t.Errorf("status %d, %d of 3 tracks on the compilation", rec.Code, n)
		}
	})
	t.Run("track editor", func(t *testing.T) {
		h, files, comp := setup(t)
		var id int64
		_ = h.db.QueryRow("SELECT id FROM music_tracks WHERE abs_path=?", files[0]).Scan(&id)
		postForm(t, h.Router(), "/music/track/edit?id="+strconv.FormatInt(id, 10), url.Values{"title": {"Aa"}, "artist": {"Aa"}, "album": {"Hits"}, "album_artist": {"Aa"}})
		if n := onComp(h, comp); n != 2 {
			t.Errorf("%d tracks on the compilation, want the other 2", n)
		}
	})
	t.Run("album editor", func(t *testing.T) {
		h, _, comp := setup(t)
		postForm(t, h.Router(), "/music/album/edit?id="+strconv.FormatInt(comp, 10), url.Values{"title": {"Hits"}, "artist": {"Someone"}})
		if n := onComp(h, comp); n != 0 {
			t.Errorf("%d tracks still on the compilation", n)
		}
	})
}
