package tvscan

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// localFile inserts a TV file with an unmatched identity: guessed title,
// season and episodes as the scanner would have parsed them.
func localFile(t *testing.T, db *sql.DB, lib int64, path, title string, season int, eps string, extra bool) int64 {
	t.Helper()
	isExtra := 0
	if extra {
		isExtra = 1
	}
	res, err := db.Exec("INSERT INTO tv_series_files (library_id, abs_path, is_extra) VALUES (?, ?, ?)", lib, path, isExtra)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := db.Exec(`INSERT INTO tv_series_identities (file_id, status, guessed_title, season_number, episode_numbers_csv)
VALUES (?, 'unmatched', ?, ?, ?)`, id, title, season, eps); err != nil {
		t.Fatal(err)
	}
	return id
}

type identRow struct {
	status, provider, series, title, eps, method string
	season                                       int
}

func readIdent(t *testing.T, db *sql.DB, id int64) identRow {
	t.Helper()
	var r identRow
	if err := db.QueryRow(`SELECT status, provider, series_id, guessed_title, season_number, episode_numbers_csv, match_method
FROM tv_series_identities WHERE file_id=?`, id).Scan(&r.status, &r.provider, &r.series, &r.title, &r.season, &r.eps, &r.method); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKeepLocalNumbersAFolderInNaturalOrderAndJoinsLaterFiles(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	root := "/tv"
	lib := seedLibrary(t, db, "TV", "tv", root)
	dir := filepath.Join(root, "My Course")
	l10 := localFile(t, db, lib, filepath.Join(dir, "Lecture 10.mp4"), "", -1, "", false)
	l2 := localFile(t, db, lib, filepath.Join(dir, "Lecture 2.mp4"), "", -1, "", false)
	l1 := localFile(t, db, lib, filepath.Join(dir, "Lecture 1.mp4"), "", -1, "", false)

	sid, err := KeepLocal(ctx, db, "My Course", []int64{l10, l2, l1})
	if err != nil || sid != "local-1" {
		t.Fatalf("KeepLocal = %q, %v", sid, err)
	}
	for id, want := range map[int64]string{l1: "1", l2: "2", l10: "3"} {
		r := readIdent(t, db, id)
		if r.status != "matched" || r.provider != LocalProvider || r.series != sid || r.title != "My Course" || r.season != 1 || r.eps != want {
			t.Errorf("file %d = %+v, want matched local %s S1E%s", id, r, sid, want)
		}
	}

	// A lecture that arrives later joins the same show by name and the order
	// is redone: Lecture 3 goes before Lecture 10.
	l3 := localFile(t, db, lib, filepath.Join(dir, "Lecture 3.mp4"), "", -1, "", false)
	again, err := KeepLocal(ctx, db, "my course", []int64{l3})
	if err != nil || again != sid {
		t.Fatalf("second keep = %q, %v, want %q", again, err, sid)
	}
	if got := readIdent(t, db, l3).eps; got != "3" {
		t.Errorf("Lecture 3 is E%s, want E3", got)
	}
	if got := readIdent(t, db, l10).eps; got != "4" {
		t.Errorf("Lecture 10 is E%s after the join, want E4", got)
	}

	// A different name is a different show.
	other := localFile(t, db, lib, "/tv/Other/a.mp4", "", -1, "", false)
	if sid2, err := KeepLocal(ctx, db, "Other", []int64{other}); err != nil || sid2 != "local-2" {
		t.Fatalf("second show = %q, %v, want local-2", sid2, err)
	}
}

func TestKeepLocalKeepsParsedEpisodesAndNumbersTheRestAfterThem(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	lib := seedLibrary(t, db, "TV", "tv", "/tv")
	e1 := localFile(t, db, lib, "/tv/Web Show/Web Show S01E01.mp4", "Web Show", 1, "1", false)
	e2 := localFile(t, db, lib, "/tv/Web Show/Web Show S01E02.mp4", "Web Show", 1, "2", false)
	daily := localFile(t, db, lib, "/tv/Web Show/Web Show 2024-03-01.mp4", "Web Show", -1, "", false)
	s2 := localFile(t, db, lib, "/tv/Web Show/Season 2/intro.mp4", "Web Show", 2, "", false)

	if _, err := KeepLocal(ctx, db, "Web Show", []int64{e1, e2, daily, s2}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64][2]any{e1: {1, "1"}, e2: {1, "2"}, daily: {1, "3"}, s2: {2, "1"}} {
		r := readIdent(t, db, id)
		if r.season != want[0].(int) || r.eps != want[1].(string) {
			t.Errorf("file %d is S%dE%s, want S%dE%s", id, r.season, r.eps, want[0], want[1])
		}
	}
	if m := readIdent(t, db, e1).method; m != methodLocal {
		t.Errorf("a parsed episode's method = %q, want %q", m, methodLocal)
	}
	if m := readIdent(t, db, daily).method; m != methodLocalOrder {
		t.Errorf("an ordered episode's method = %q, want %q", m, methodLocalOrder)
	}
}

func TestKeepLocalNeverTakesAMatchASkipOrAnExtra(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	lib := seedLibrary(t, db, "TV", "tv", "/tv")
	matched := localFile(t, db, lib, "/tv/A/a.mp4", "A", 1, "1", false)
	skipped := localFile(t, db, lib, "/tv/A/b.mp4", "A", 1, "2", false)
	extra := localFile(t, db, lib, "/tv/A/Extras/c.mp4", "", -1, "", true)
	if _, err := db.Exec("UPDATE tv_series_identities SET status='matched', provider='tmdb', series_id='42' WHERE file_id=?", matched); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE tv_series_identities SET status='skipped' WHERE file_id=?", skipped); err != nil {
		t.Fatal(err)
	}
	if _, err := KeepLocal(ctx, db, "A", []int64{matched, skipped, extra}); !errors.Is(err, ErrNothingToKeep) {
		t.Fatalf("KeepLocal = %v, want ErrNothingToKeep", err)
	}
	if r := readIdent(t, db, matched); r.provider != "tmdb" || r.series != "42" {
		t.Errorf("the TMDB match was changed: %+v", r)
	}
	if r := readIdent(t, db, skipped); r.status != "skipped" {
		t.Errorf("the skip was changed: %+v", r)
	}
	if r := readIdent(t, db, extra); r.status != "unmatched" {
		t.Errorf("the extra was kept: %+v", r)
	}
	loose := localFile(t, db, lib, "/tv/B/d.mp4", "", -1, "", false)
	if _, err := KeepLocal(ctx, db, "  ", []int64{loose}); err == nil {
		t.Error("a blank name was accepted")
	}
	if r := readIdent(t, db, loose); r.status != "unmatched" {
		t.Errorf("a blank-named keep changed the file: %+v", r)
	}
}

// A rescan re-reads every file's identity; a kept file must stay kept.
func TestRescanLeavesALocalShowAlone(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	lib := seedLibrary(t, db, "TV", "tv", "/tv")
	id := localFile(t, db, lib, "/tv/Web Show/Web Show S01E05.mp4", "Web Show", 1, "5", false)
	if _, err := KeepLocal(ctx, db, "Web Show", []int64{id}); err != nil {
		t.Fatal(err)
	}
	s := &Scanner{DB: db}
	if err := s.upsertIdentity(ctx, db, id, IdentifyFile("/tv/Web Show/Web Show S01E05.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := s.upsertIdentity(ctx, db, id, nil); err != nil {
		t.Fatal(err)
	}
	if r := readIdent(t, db, id); r.status != "matched" || r.provider != LocalProvider || r.series != "local-1" {
		t.Fatalf("rescan changed the local show: %+v", r)
	}
}

// A local id is reused once its last show is gone; the new show must not
// inherit the old one's poster.
func TestKeepLocalNewIDStartsWithoutTheOldShowsArt(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	lib := seedLibrary(t, db, "TV", "tv", "/tv")
	if _, err := db.Exec(`INSERT INTO tv_series_art (art_type, tmdb_series_id, art_path) VALUES ('series_poster', 'local-1', '/thumbs/tv/local-1_poster.jpg'), ('series_poster', 42, '/thumbs/tv/show_42_poster.jpg')`); err != nil {
		t.Fatal(err)
	}
	count := func(id any) int {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM tv_series_art WHERE tmdb_series_id=?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f := localFile(t, db, lib, "/tv/Home Videos/a.mp4", "", -1, "", false)
	sid, err := KeepLocal(ctx, db, "Home Videos", []int64{f})
	if err != nil || sid != "local-1" {
		t.Fatalf("KeepLocal = %q, %v", sid, err)
	}
	if count("local-1") != 0 {
		t.Fatal("the new show inherited the old local-1's poster")
	}
	if count(42) != 1 {
		t.Fatal("a TMDB show's poster went too")
	}
	// Joining an existing show keeps its art.
	if _, err := db.Exec(`INSERT INTO tv_series_art (art_type, tmdb_series_id, art_path) VALUES ('series_poster', 'local-1', '/p.jpg')`); err != nil {
		t.Fatal(err)
	}
	g := localFile(t, db, lib, "/tv/Home Videos/b.mp4", "", -1, "", false)
	if _, err := KeepLocal(ctx, db, "Home Videos", []int64{g}); err != nil {
		t.Fatal(err)
	}
	if count("local-1") != 1 {
		t.Fatal("joining a show dropped its poster")
	}
}

func TestIsLocalSeries(t *testing.T) {
	for id, want := range map[string]bool{
		"local-1": true, "local-27": true,
		"local-": false, "local-0": false, "local-01": false, "local-x": false, "local--1": false,
		"1399": false, "": false, "LOCAL-1": false,
	} {
		if got := IsLocalSeries(id); got != want {
			t.Errorf("IsLocalSeries(%q) = %v, want %v", id, got, want)
		}
	}
	if got := LocalEpisodeTitle("/tv/My Course/Lecture_01 Intro.mp4"); got != "Lecture 01 Intro" {
		t.Errorf("LocalEpisodeTitle = %q", got)
	}
}
