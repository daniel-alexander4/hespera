package match

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// yearsMB answers release-group searches and lookups from years (MBID → first-
// release-date). An MBID in merged is unknown to the search and answered only
// by its own lookup. It records every request's path.
func yearsMB(t *testing.T, years, merged map[string]string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		if id, ok := strings.CutPrefix(r.URL.Path, "/release-group/"); ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "first-release-date": merged[id]})
			return
		}
		var rgs []map[string]any
		for id, date := range years {
			if strings.Contains(r.URL.Query().Get("query"), id) {
				rgs = append(rgs, map[string]any{"id": id, "first-release-date": date})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"release-groups": rgs})
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func seedAlbumRow(t *testing.T, db *sql.DB, libID, artistID int64, title string, year int, status, rgID, checkedAt string) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,match_status,musicbrainz_id,release_year_checked_at) VALUES (?,?,?,?,?,?,?,?)`,
		libID, artistID, artistID, title, year, status, rgID, checkedAt)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func seedLibArtist(t *testing.T, db *sql.DB, artist string) (libID, artistID int64) {
	t.Helper()
	res, err := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	if err != nil {
		t.Fatal(err)
	}
	libID, _ = res.LastInsertId()
	res, err = db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,?)`, libID, artist)
	if err != nil {
		t.Fatal(err)
	}
	artistID, _ = res.LastInsertId()
	return libID, artistID
}

func albumYears(t *testing.T, db *sql.DB, id int64) (year, release int, stamp string) {
	t.Helper()
	if err := db.QueryRow(`SELECT year, release_year, release_year_checked_at FROM music_albums WHERE id=?`, id).Scan(&year, &release, &stamp); err != nil {
		t.Fatal(err)
	}
	return
}

// Albums matched before release years were stored get theirs from one search
// for all of them; a tagged year, an unmatched album and a recent check are
// left alone, and the tag's year column is never written.
func TestFillReleaseYears(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	years := map[string]string{"rg-a": "1980-07-25", "rg-b": "1981", "rg-undated": "", "rg-tagged": "1973-03-01", "rg-unmatched": "1990", "rg-fresh": "1991", "rg-known": "1955"}
	srv, seen := yearsMB(t, years, map[string]string{"rg-merged": "1979-07-27"})
	m := &Matcher{db: db, mb: testMBClient(srv)}
	libID, arID := seedLibArtist(t, db, "AC/DC")

	a := seedAlbumRow(t, db, libID, arID, "Back in Black", 0, "matched", "rg-a", "")
	b := seedAlbumRow(t, db, libID, arID, "For Those", 0, "matched", "RG-B", oldStamp)
	merged := seedAlbumRow(t, db, libID, arID, "Highway", 0, "matched", "rg-merged", "")
	undated := seedAlbumRow(t, db, libID, arID, "Undated", 0, "matched", "rg-undated", "")
	tagged := seedAlbumRow(t, db, libID, arID, "Tagged", 1999, "matched", "rg-tagged", "")
	unmatched := seedAlbumRow(t, db, libID, arID, "Unmatched", 0, "unmatched", "rg-unmatched", "")
	fresh := seedAlbumRow(t, db, libID, arID, "Fresh", 0, "matched", "rg-fresh", freshStamp)

	known := seedAlbumRow(t, db, libID, arID, "Known from the match", 0, "matched", "rg-known", "")
	if _, err := db.Exec(`UPDATE music_albums SET release_year=1977 WHERE id=?`, known); err != nil {
		t.Fatal(err)
	}

	// The fake matches ids by substring, so the uppercase one needs its own key.
	years["RG-B"] = years["rg-b"]
	delete(years, "rg-b")

	if err := m.fillReleaseYears(ctx, 0, libID, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		id            int64
		year, release int
		stamped       bool
	}{
		{"matched", a, 0, 1980, true},
		{"uppercase MBID", b, 0, 1981, true},
		{"merged release group", merged, 0, 1979, true},
		{"no date at MusicBrainz", undated, 0, 0, true},
		{"tagged year", tagged, 1999, 0, false},
		{"unmatched", unmatched, 0, 0, false},
		{"known from the match", known, 0, 1977, false},
		{"checked recently", fresh, 0, 0, true},
	} {
		year, release, stamp := albumYears(t, db, tc.id)
		if year != tc.year || release != tc.release || (stamp != "") != tc.stamped {
			t.Errorf("%s: year=%d release_year=%d stamp=%q, want %d, %d, stamped=%v", tc.name, year, release, stamp, tc.year, tc.release, tc.stamped)
		}
	}
	if got := strings.Join(seen(), " "); got != "/release-group /release-group/rg-merged" {
		t.Fatalf("requests = %q, want one search and the merged id's lookup", got)
	}
	// Everything is filled or stamped: the next automatic run asks nothing.
	if err := m.fillReleaseYears(ctx, 0, libID, false); err != nil {
		t.Fatal(err)
	}
	if n := len(seen()); n != 2 {
		t.Fatalf("a second run made %d more requests, want 0", n-2)
	}
}

// A big backlog goes out releaseYearBatch at a time.
func TestFillReleaseYearsBatches(t *testing.T) {
	db := openTestDB(t)
	years := map[string]string{}
	libID, arID := seedLibArtist(t, db, "Somebody")
	n := 2*releaseYearBatch + 1
	for i := range n {
		id := fmt.Sprintf("rg-%04d", i)
		years[id] = "1984"
		seedAlbumRow(t, db, libID, arID, id, 0, "matched", id, "")
	}
	srv, seen := yearsMB(t, years, nil)
	m := &Matcher{db: db, mb: testMBClient(srv)}
	if err := m.fillReleaseYears(context.Background(), 0, libID, false); err != nil {
		t.Fatal(err)
	}
	var filled int
	_ = db.QueryRow(`SELECT COUNT(*) FROM music_albums WHERE release_year=1984`).Scan(&filled)
	if filled != n || len(seen()) != 3 {
		t.Fatalf("filled %d of %d albums in %d requests, want all in 3", filled, n, len(seen()))
	}
}

// A refusal is not a check, for the search and for a lookup alike.
func TestFillReleaseYearsRefusalIsNotACheck(t *testing.T) {
	db := openTestDB(t)
	libID, arID := seedLibArtist(t, db, "Somebody")
	id := seedAlbumRow(t, db, libID, arID, "Album", 0, "matched", "rg-x", "")
	for _, refuseSearch := range []bool{true, false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !refuseSearch && r.URL.Path == "/release-group" {
				_, _ = w.Write([]byte(`{"release-groups":[]}`))
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		m := &Matcher{db: db, mb: testMBClient(srv)}
		if err := m.fillReleaseYears(context.Background(), 0, libID, false); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if _, _, stamp := albumYears(t, db, id); stamp != "" {
			t.Fatalf("refuseSearch=%v: a refused lookup was stamped %q", refuseSearch, stamp)
		}
		if m.mbRefusals != 1 {
			t.Fatalf("refuseSearch=%v: refusals counted = %d, want 1", refuseSearch, m.mbRefusals)
		}
	}
}

// The match itself brings the release year; the tag's year stays what it was.
func TestMatchAlbumStoresReleaseYear(t *testing.T) {
	db := openTestDB(t)
	srv := newMockMusicServer(t)
	defer srv.Close()
	m := newTestMatcher(t, db, srv)
	_, _, albumID, _ := seedTestData(t, db)
	if _, err := db.Exec(`UPDATE music_albums SET year=0 WHERE id=?`, albumID); err != nil {
		t.Fatal(err)
	}
	if err := m.matchAlbum(context.Background(), albumID, "Dark Side of the Moon", "Pink Floyd", 0); err != nil {
		t.Fatal(err)
	}
	if year, release, _ := albumYears(t, db, albumID); year != 0 || release != 1973 {
		t.Fatalf("year=%d release_year=%d after the match, want 0 and 1973", year, release)
	}
}

// A release found on its own carries its edition's year, which may be a
// reissue's: it is not taken for the album's first release.
func TestReleaseCandidateHasNoFirstReleaseYear(t *testing.T) {
	c := releaseToCandidate(MBRelease{ID: "r", Title: "T", Date: "2011-09-26"})
	if c.Year != 2011 || c.FirstReleaseYear != 0 {
		t.Fatalf("Year=%d FirstReleaseYear=%d, want 2011 and 0", c.Year, c.FirstReleaseYear)
	}
}

// Reassigning an album re-fetches its cover through a search; the chosen
// release group's year comes with it.
func TestRefetchAlbumArtStoresReleaseYear(t *testing.T) {
	db := openTestDB(t)
	srv := newMockMusicServer(t)
	defer srv.Close()
	m := newTestMatcher(t, db, srv)
	_, _, albumID, _ := seedTestData(t, db)
	if _, err := db.Exec(`UPDATE music_albums SET year=0, match_status='matched', musicbrainz_id='test-rg-id' WHERE id=?`, albumID); err != nil {
		t.Fatal(err)
	}
	if err := m.RefetchAlbumArt(context.Background(), albumID); err != nil {
		t.Fatal(err)
	}
	if _, release, _ := albumYears(t, db, albumID); release != 1973 {
		t.Fatalf("release_year = %d after a reassignment's re-fetch, want 1973", release)
	}
}

// RunMusicMatch runs the backfill.
func TestRunMusicMatchFillsReleaseYears(t *testing.T) {
	db := openTestDB(t)
	srv := newMockMusicServer(t)
	defer srv.Close()
	m := newTestMatcher(t, db, srv)
	libID, _, albumID, jobID := seedTestData(t, db)
	if _, err := db.Exec(`UPDATE music_albums SET year=0, match_status='matched', musicbrainz_id='test-rg-id', art_path='/x.jpg' WHERE id=?`, albumID); err != nil {
		t.Fatal(err)
	}
	if err := m.RunMusicMatch(context.Background(), jobID, libID, false); err != nil {
		t.Fatal(err)
	}
	if _, release, _ := albumYears(t, db, albumID); release != 1973 {
		t.Fatalf("release_year = %d after a match run, want 1973", release)
	}
}
