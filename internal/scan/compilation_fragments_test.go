package scan

import (
	"context"
	"database/sql"
	"testing"
)

// fragmentLib is a music library whose compilations arrive split: every track
// names its own artist as album artist, so each artist gets its own album row.
type fragmentLib struct {
	t     *testing.T
	db    *sql.DB
	lib   int64
	paths map[string]int64 // abs path -> track id
}

func newFragmentLib(t *testing.T) *fragmentLib {
	db := openTestDB(t)
	return &fragmentLib{t: t, db: db, lib: seedLibrary(t, db, "Music", "music", "/m"), paths: map[string]int64{}}
}

// piece adds one artist's album row of title+year holding the given files.
func (f *fragmentLib) piece(artist, title string, year int, paths ...string) {
	f.t.Helper()
	a := seedArtist(f.t, f.db, f.lib, artist)
	al := seedAlbum(f.t, f.db, f.lib, a, title, year, false)
	f.add(a, al, paths...)
}

func (f *fragmentLib) add(artist, album int64, paths ...string) {
	f.t.Helper()
	for i, p := range paths {
		seedTrack(f.t, f.db, f.lib, artist, album, p, i+1, p)
		var id int64
		if err := f.db.QueryRow("SELECT id FROM music_tracks WHERE abs_path=?", p).Scan(&id); err != nil {
			f.t.Fatalf("track id: %v", err)
		}
		f.paths[p] = id
	}
}

// artist is an existing artist's id. (seedArtist's LastInsertId is not one
// when the artist already exists.)
func (f *fragmentLib) artist(name string) int64 {
	f.t.Helper()
	var id int64
	if err := f.db.QueryRow("SELECT id FROM music_artists WHERE library_id=? AND name=?", f.lib, name).Scan(&id); err != nil {
		f.t.Fatalf("artist %s: %v", name, err)
	}
	return id
}

// moved records that tidy names moved the file now at path from old.
func (f *fragmentLib) moved(path, old string) {
	f.t.Helper()
	if _, err := f.db.Exec(`INSERT INTO organize_moves (batch, library_id, tbl, row_id, old_path, new_path)
VALUES (1, ?, 'music_tracks', ?, ?, ?)`, f.lib, f.paths[path], old, path); err != nil {
		f.t.Fatalf("organize_moves: %v", err)
	}
}

func (f *fragmentLib) finalize() {
	f.t.Helper()
	s := &Scanner{DB: f.db}
	if err := s.finalizeCompilations(context.Background(), f.lib); err != nil {
		f.t.Fatalf("finalizeCompilations: %v", err)
	}
	if err := s.cleanupEmptyAlbums(context.Background(), f.lib); err != nil {
		f.t.Fatalf("cleanupEmptyAlbums: %v", err)
	}
}

// album reports the album the file at path is on and whether it is a
// Various Artists compilation.
func (f *fragmentLib) album(path string) (id int64, va bool) {
	f.t.Helper()
	var comp int
	var artist string
	if err := f.db.QueryRow(`SELECT al.id, al.is_compilation, ar.name FROM music_tracks t
JOIN music_albums al ON al.id=t.album_id JOIN music_artists ar ON ar.id=al.album_artist_id
WHERE t.abs_path=?`, path).Scan(&id, &comp, &artist); err != nil {
		f.t.Fatalf("album of %s: %v", path, err)
	}
	return id, comp == 1 && artist == "Various Artists"
}

// together fails unless every path is on one Various Artists album.
func (f *fragmentLib) together(paths ...string) {
	f.t.Helper()
	first, va := f.album(paths[0])
	if !va {
		f.t.Fatalf("%s is not on a Various Artists compilation", paths[0])
	}
	for _, p := range paths[1:] {
		if id, _ := f.album(p); id != first {
			f.t.Fatalf("%s is on album %d, %s on %d: want one compilation", p, id, paths[0], first)
		}
	}
}

// apart fails if any path is on a compilation or two paths share an album.
func (f *fragmentLib) apart(paths ...string) {
	f.t.Helper()
	seen := map[int64]string{}
	for _, p := range paths {
		id, va := f.album(p)
		if va {
			f.t.Fatalf("%s was made a compilation", p)
		}
		if q, ok := seen[id]; ok {
			f.t.Fatalf("%s and %s were merged onto album %d", p, q, id)
		}
		seen[id] = p
	}
}

func TestFragmentsInOneFolderBecomeOneCompilation(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Toots", "Reggae Hits", 2020, "/m/Reggae Hits/01.mp3")
	f.piece("Culture", "Reggae Hits", 2020, "/m/Reggae Hits/02.mp3")
	f.piece("Big Youth", "Reggae Hits", 2020, "/m/Reggae Hits/03.mp3")
	// A play of a piece whose row the merge empties must survive the cleanup.
	frag, _ := f.album("/m/Reggae Hits/03.mp3")
	if _, err := f.db.Exec(`INSERT INTO play_history (track_id, library_id, artist_id, album_id)
SELECT id, library_id, artist_id, album_id FROM music_tracks WHERE album_id=?`, frag); err != nil {
		t.Fatal(err)
	}
	f.finalize()
	f.together("/m/Reggae Hits/01.mp3", "/m/Reggae Hits/02.mp3", "/m/Reggae Hits/03.mp3")
	target, _ := f.album("/m/Reggae Hits/03.mp3")
	var plays int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM play_history WHERE album_id=?", target).Scan(&plays); err != nil {
		t.Fatal(err)
	}
	if plays != 1 {
		t.Fatalf("plays on the compilation = %d, want 1 (the piece's play)", plays)
	}
}

// A two-act split is half and half: no strict majority, so it is promoted.
func TestEvenSplitIsPromoted(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Kyuss", "Split", 1997, "/m/Split/01.mp3")
	f.piece("QOTSA", "Split", 1997, "/m/Split/02.mp3")
	f.finalize()
	f.together("/m/Split/01.mp3", "/m/Split/02.mp3")
}

// A credit variant of one act in one folder stays that act's: 3 of 5 tracks.
func TestMajorityClusterStaysSplit(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("The Supremes", "Number Ones", 2003, "/m/No1/01.mp3", "/m/No1/02.mp3", "/m/No1/03.mp3")
	f.piece("Diana Ross & The Supremes", "Number Ones", 2003, "/m/No1/04.mp3", "/m/No1/05.mp3")
	f.finalize()
	f.apart("/m/No1/01.mp3", "/m/No1/04.mp3")
}

// Same title in each artist's own folder: different albums, never merged.
func TestSameTitleInSeparateFoldersStaysSplit(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Abba", "Greatest Hits", 0, "/m/Abba/Greatest Hits/01.mp3")
	f.piece("Queen", "Greatest Hits", 0, "/m/Queen/Greatest Hits/01.mp3")
	f.finalize()
	f.apart("/m/Abba/Greatest Hits/01.mp3", "/m/Queen/Greatest Hits/01.mp3")
}

// "<Album> - CD 01" is not a bare disc folder, but an artist with tracks on
// two discs links them, and each disc's pieces end up on one compilation.
func TestPiecesAcrossNamedDiscFoldersBecomeOne(t *testing.T) {
	f := newFragmentLib(t)
	cd1, cd2 := "/m/Box/Box - CD 01/", "/m/Box/Box - CD 02/"
	f.piece("Fela Kuti", "Box", 2005, cd1+"101.mp3", cd2+"201.mp3")
	f.piece("Girma Beyene", "Box", 2005, cd1+"102.mp3")
	f.piece("Mulatu", "Box", 2005, cd2+"202.mp3")
	f.finalize()
	f.together(cd1+"101.mp3", cd1+"102.mp3", cd2+"201.mp3", cd2+"202.mp3")
}

// Tidy names filed each piece under its artist; the folder before the first
// move says they were one album.
func TestTidiedPiecesAreJudgedByTheirFolderBeforeTidying(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Toots", "Reggae Hits", 2020, "/m/Toots/Reggae Hits (2020)/01 - A.mp3")
	f.piece("Culture", "Reggae Hits", 2020, "/m/Culture/Reggae Hits (2020)/02 - B.mp3")
	f.moved("/m/Toots/Reggae Hits (2020)/01 - A.mp3", "/m/Reggae Hits/01.mp3")
	f.moved("/m/Culture/Reggae Hits (2020)/02 - B.mp3", "/m/Reggae Hits/02.mp3")
	// A later move of the same file is not where it started.
	f.moved("/m/Culture/Reggae Hits (2020)/02 - B.mp3", "/m/Culture/Elsewhere/02.mp3")
	f.finalize()
	f.together("/m/Toots/Reggae Hits (2020)/01 - A.mp3", "/m/Culture/Reggae Hits (2020)/02 - B.mp3")
}

// Loose untagged tracks sharing a folder are not a compilation.
func TestUnknownAlbumPiecesStaySplit(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Bobby Helms", "Unknown Album", 0, "/m/Misc/a.mp3")
	f.piece("Brenda Lee", "Unknown Album", 0, "/m/Misc/b.mp3")
	f.finalize()
	f.apart("/m/Misc/a.mp3", "/m/Misc/b.mp3")
}

// A tagged VA album spanning two artists' folders does not link those
// artists' own albums of the same title into one cluster.
func TestExistingCompilationDoesNotLinkFolders(t *testing.T) {
	f := newFragmentLib(t)
	f.piece("Allman Brothers", "Essentials", 2020, "/m/Allman/Essentials/01.mp3", "/m/Allman/Essentials/02.mp3", "/m/Allman/Essentials/03.mp3")
	f.piece("RATM", "Essentials", 2020, "/m/RATM/Essentials/01.mp3", "/m/RATM/Essentials/02.mp3", "/m/RATM/Essentials/03.mp3")
	va := seedArtist(t, f.db, f.lib, "Various Artists")
	comp := seedAlbum(t, f.db, f.lib, va, "Essentials", 2020, true)
	f.add(f.artist("Allman Brothers"), comp, "/m/Allman/Essentials/09.mp3")
	f.add(f.artist("RATM"), comp, "/m/RATM/Essentials/09.mp3")
	f.finalize()
	f.apart("/m/Allman/Essentials/01.mp3", "/m/RATM/Essentials/01.mp3")
}
