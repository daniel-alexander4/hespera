package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// An album whose files carry no year is shown, sorted and picked by its matched
// release's year; a tagged year always wins; the tag editor's forms show the
// tag's own year, since saving them writes it to the file.
func TestYearlessAlbumUsesReleaseYear(t *testing.T) {
	db := openTestDB(t)
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: db})
	if err != nil {
		t.Fatal(err)
	}
	router := h.Router()
	libID, artistID, yearless, _ := seedMusicData(t, db)
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	addAlbum := func(title string, year, release, comp int) int64 {
		t.Helper()
		id := exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,release_year,is_compilation) VALUES (?,?,?,?,?,?,?)`,
			libID, artistID, artistID, title, year, release, comp)
		exec(`INSERT INTO music_tracks (library_id,artist_id,album_id,title,track_no,disc_no,abs_path) VALUES (?,?,?,?,1,1,?)`,
			libID, artistID, id, title+" song", fmt.Sprintf("/m/%d.mp3", id))
		return id
	}
	exec(`UPDATE music_albums SET title='Yearless', year=0, release_year=1984, match_status='matched' WHERE id=?`, yearless)
	exec(`UPDATE music_tracks SET title='Yearless song' WHERE album_id=?`, yearless)
	addAlbum("Older", 1975, 0, 0)
	addAlbum("Tagged", 1990, 1951, 0)
	addAlbum("Comp yearless", 0, 1986, 1)
	addAlbum("Comp newer", 1988, 1950, 1)

	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	inOrder := func(where, body string, want ...string) {
		t.Helper()
		at := 0
		for _, s := range want {
			i := strings.Index(body[at:], s)
			if i < 0 {
				t.Errorf("%s: %q missing or out of order (want %q)", where, s, want)
				return
			}
			at += i + len(s)
		}
	}

	artist := get(fmt.Sprintf("/music/artist/%d", artistID))
	inOrder("artist page albums, newest first", artist, ">Tagged<", "1990", ">Yearless<", "1984", ">Older<", "1975")
	inOrder("artist page compilations", artist, ">Comp yearless<", "1986", ">Comp newer<", "1988")
	inOrder("albums", get("/music/albums"), ">Older<", "1975", ">Yearless<", "1984", ">Tagged<", "1990")
	inOrder("compilations", get("/music/compilations"), ">Comp yearless<", "1986", ">Comp newer<", "1988")
	inOrder("album page", get(fmt.Sprintf("/music/album/%d", yearless)), "1984")
	home := get("/music")
	inOrder("music home compilations", home, ">Comp yearless<", "1986", ">Comp newer<", "1988")
	inOrder("search", get("/search?q=yearless"), "Test Artist · 1984")
	if n := strings.Count(home, "1984"); n == 0 {
		t.Error("music home: Recently Added shows no year for the yearless album")
	}
	inOrder("album edit form", get(fmt.Sprintf("/music/album/edit?id=%d", yearless)), `name="year" value="0"`)

	queue := func(query string) string {
		t.Helper()
		var q struct {
			Tracks []struct {
				Title string `json:"title"`
			} `json:"tracks"`
		}
		if err := json.Unmarshal([]byte(get("/music/queue?"+query)), &q); err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, tr := range q.Tracks {
			titles = append(titles, strings.TrimSuffix(tr.Title, " song"))
		}
		return strings.Join(titles, ",")
	}
	for query, want := range map[string]string{
		"source=era&from=1980&to=1987":                   "Yearless,Comp yearless",
		"source=era&from=1950&to=1960":                   "",
		"source=all":                                     "Older,Yearless,Comp yearless,Comp newer,Tagged",
		fmt.Sprintf("source=artist&artist=%d", artistID): "Older,Yearless,Comp yearless,Comp newer,Tagged",
	} {
		if got := queue(query); got != want {
			t.Errorf("queue %s = %q, want %q", query, got, want)
		}
	}

	exec(`DELETE FROM music_albums WHERE title<>'Yearless'`)
	if p := h.eraPicker(context.Background(), libID); p == nil || p.MinYear != 1984 || p.MaxYear != 1984 {
		t.Fatalf("era picker = %+v, want 1984–1984 from the release year alone", p)
	}
}

// Undoing a match takes its release year with it.
func TestUndoingAMatchClearsReleaseYear(t *testing.T) {
	for _, path := range []string{"/music/album/unmatch", "/music/match/rematch", "/music/match/reject"} {
		h, db := newTestHandler(t)
		_, _, albumID, _ := seedMusicData(t, db)
		if _, err := db.Exec(`UPDATE music_albums SET match_status='matched', musicbrainz_id='rg', release_year=1984, release_year_checked_at='2026-01-01T00:00:00Z' WHERE id=?`, albumID); err != nil {
			t.Fatal(err)
		}
		if rec := postForm(t, h.Router(), path, url.Values{"album_id": {strconv.FormatInt(albumID, 10)}}); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		var year int
		var stamp string
		if err := db.QueryRow(`SELECT release_year, release_year_checked_at FROM music_albums WHERE id=?`, albumID).Scan(&year, &stamp); err != nil {
			t.Fatal(err)
		}
		if year != 0 || stamp != "" {
			t.Errorf("%s left release_year=%d checked=%q", path, year, stamp)
		}
	}
}
