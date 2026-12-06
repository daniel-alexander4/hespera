package web

import (
	"context"
	"testing"
)

// SQLite's substr counts characters, Go's len counts bytes. Every
// "abs_path starts with this folder" query passes the prefix length into
// substr(abs_path, 1, ?), so a byte length over-reads on any non-ASCII folder
// name and the comparison never matches. These pin each call site to a folder
// whose name is not ASCII.

func TestUnidentifiedFoldersNonASCIIFolder(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	res, err := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('TV','tv','/tv')`)
	if err != nil {
		t.Fatal(err)
	}
	lib, _ := res.LastInsertId()
	dir := "/tv/Éric à la plage"
	fr, err := db.Exec(`INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)`, lib, dir+"/clip one.mkv")
	if err != nil {
		t.Fatal(err)
	}
	fid, _ := fr.LastInsertId()
	if _, err := db.Exec(`INSERT INTO tv_series_identities (file_id, status, guessed_title) VALUES (?, 'unmatched', '')`, fid); err != nil {
		t.Fatal(err)
	}

	folders, err := h.unidentifiedFolders(ctx, lib, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].FileCount != 1 {
		t.Fatalf("folders for %q = %+v, want one folder holding one file", dir, folders)
	}
}

func TestMovieExtraOwnerNonASCIIFolder(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	res, err := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('Movies','movies','/mv')`)
	if err != nil {
		t.Fatal(err)
	}
	lib, _ := res.LastInsertId()
	film := "/mv/Amélie (2001)"
	if _, err := db.Exec(`INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 194, 'matched')`,
		lib, film+"/Amélie.mkv"); err != nil {
		t.Fatal(err)
	}

	if got := h.movieExtraOwner(ctx, lib, film+"/Extras/Making of.mkv"); got != 194 {
		t.Fatalf("movieExtraOwner = %d, want 194 (the film in %q)", got, film)
	}
}

func TestTVExtraContextNonASCIIFolder(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	res, err := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('TV','tv','/tv')`)
	if err != nil {
		t.Fatal(err)
	}
	lib, _ := res.LastInsertId()
	show := "/tv/Señorita Café"
	fr, err := db.Exec(`INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)`, lib, show+"/Season 01/S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	fid, _ := fr.LastInsertId()
	if _, err := db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv)
		VALUES (?, 'matched', 'tmdb', '4242', 1, '1')`, fid); err != nil {
		t.Fatal(err)
	}

	seriesID, _, _ := h.tvExtraContext(ctx, lib, show+"/Extras/Bloopers.mkv", "Bloopers")
	if seriesID != "4242" {
		t.Fatalf("tvExtraContext series = %q, want 4242 (the show in %q)", seriesID, show)
	}
}
