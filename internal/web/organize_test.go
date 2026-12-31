package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hespera/internal/music"
	"hespera/internal/scan"
	"hespera/internal/video"
)

func onDisk(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Lstat(p)
	return err == nil
}

func mustExist(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if !onDisk(t, p) {
			t.Errorf("missing: %s", p)
		}
	}
}

func mustBeGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if onDisk(t, p) {
			t.Errorf("still there: %s", p)
		}
	}
}

func pathOfRow(t *testing.T, h *Handler, table string, id int64) string {
	t.Helper()
	var p string
	if err := h.db.QueryRow("SELECT abs_path FROM "+table+" WHERE id=?", id).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func insertID(t *testing.T, h *Handler, q string, args ...any) int64 {
	t.Helper()
	res, err := h.db.Exec(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func cache(t *testing.T, h *Handler, table, key, payload string) {
	t.Helper()
	if _, err := h.db.Exec("INSERT INTO "+table+" (entity_key, lang, payload_json, fetched_at) VALUES (?, 'en', ?, datetime('now'))", key, payload); err != nil {
		t.Fatal(err)
	}
}

// tvFixture: a matched Doctor Who episode with its subtitles, commercial-skip
// file, seek-bar sprites, watch progress, a poster in the show folder and an
// Extras folder holding an extra; plus an unmatched show of its own.
type tvFixture struct {
	h                    *Handler
	lib                  int64
	root                 string
	ep, extra, unmatched int64
	epPath, extraPath    string
	unmatchedPath        string
	sprites              string
}

func newTVFixture(t *testing.T) *tvFixture {
	t.Helper()
	h := newOpenMediaHandler(t)
	f := &tvFixture{h: h}
	f.lib, f.root = ownLibrary(t, h, "tv", "tv")
	show := filepath.Join(f.root, "doctor who")
	f.epPath = filepath.Join(show, "s3", "3x00.The Runaway Bride.mkv")
	f.extraPath = filepath.Join(show, "Extras", "Making Of.mkv")
	f.unmatchedPath = filepath.Join(f.root, "Mystery", "Mystery.S01E01.mkv")
	for _, p := range []string{f.epPath, f.extraPath, f.unmatchedPath,
		filepath.Join(show, "s3", "3x00.The Runaway Bride.en.srt"),
		filepath.Join(show, "s3", "3x00.The Runaway Bride.edl"),
		filepath.Join(show, "s3", "3x00.The Runaway Bride commentary.srt"),
		filepath.Join(show, "poster.jpg")} {
		writeFile(t, p, "x")
	}
	f.ep = insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path, mtime_unix, file_size_bytes) VALUES (?, ?, 1700000000, 1)", f.lib, f.epPath)
	f.extra = insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path, is_extra) VALUES (?, ?, 1)", f.lib, f.extraPath)
	f.unmatched = insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", f.lib, f.unmatchedPath)
	if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv)
VALUES (?, 'matched', 'tmdb', '57243', 3, '0'), (?, 'unmatched', '', '', 1, '1')`, f.ep, f.unmatched); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("INSERT INTO tv_playback_progress (file_id, position_seconds, duration_seconds) VALUES (?, 42, 600)", f.ep); err != nil {
		t.Fatal(err)
	}
	cache(t, h, "tv_series_metadata_cache", "show:57243", `{"name":"Doctor Who","first_air_date":"2005-03-26"}`)
	cache(t, h, "tv_series_metadata_cache", "show:57243:season:3", `{"season_number":3,"episodes":[{"episode_number":0,"name":"The Runaway Bride"}]}`)
	f.sprites = filepath.Join(h.trickplayCacheRoot(), video.TrickplayKey(f.epPath, time.Unix(1700000000, 0), 1))
	writeFile(t, filepath.Join(f.sprites, "manifest.json"), "{}")
	return f
}

// A matched episode moves to its tidy name with everything that belongs to
// it, its row and progress follow, the show folder's leftovers follow, and
// undo puts every bit of it back.
func TestOrganizeTVMovesAndUndoes(t *testing.T) {
	f := newTVFixture(t)
	h, ctx := f.h, context.Background()
	newShow := filepath.Join(f.root, "Doctor Who (2005)")
	want := filepath.Join(newShow, "Season 03", "Doctor Who (2005) - S03E00 - The Runaway Bride.mkv")

	p, err := h.planOrganize(ctx, f.lib, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Moves != 1 || p.Skipped[skipExtra] != 1 || p.Skipped[skipUnmatched] != 1 {
		t.Fatalf("plan = moves %d skipped %v", p.Moves, p.Skipped)
	}
	if onDisk(t, want) {
		t.Fatal("the dry run moved something")
	}

	const batch = 9001
	res := h.runOrganize(ctx, p, batch)
	if res.Moved != 1 || res.Failed != 0 || res.Sidecars != 2 || res.Sprites != 1 {
		t.Fatalf("result = %+v", res)
	}
	stem := strings.TrimSuffix(want, ".mkv")
	newExtra := filepath.Join(newShow, "Extras", "Making Of.mkv")
	mustExist(t, want, stem+".en.srt", stem+".edl", filepath.Join(newShow, "poster.jpg"), newExtra, f.unmatchedPath)
	mustBeGone(t, filepath.Join(f.root, "doctor who", "s3", "3x00.The Runaway Bride.mkv"), f.sprites)
	// A file that merely starts with the episode's name is not its sidecar:
	// it keeps its name, and follows the season's media as a leftover.
	mustExist(t, filepath.Join(newShow, "Season 03", "3x00.The Runaway Bride commentary.srt"))
	mustBeGone(t, filepath.Join(f.root, "doctor who"))
	if got := pathOfRow(t, h, "tv_series_files", f.ep); got != want {
		t.Errorf("episode row = %s", got)
	}
	if got := pathOfRow(t, h, "tv_series_files", f.extra); got != newExtra {
		t.Errorf("extra row = %s", got)
	}
	if got := pathOfRow(t, h, "tv_series_files", f.unmatched); got != f.unmatchedPath {
		t.Errorf("unmatched row moved: %s", got)
	}
	var pos float64
	if err := h.db.QueryRow("SELECT position_seconds FROM tv_playback_progress WHERE file_id=?", f.ep).Scan(&pos); err != nil || pos != 42 {
		t.Errorf("progress = %v %v", pos, err)
	}
	mustExist(t, filepath.Join(h.trickplayCacheRoot(), video.TrickplayKey(want, time.Unix(1700000000, 0), 1), "manifest.json"))

	restored, failed, err := h.undoOrganize(ctx, batch)
	if err != nil || failed != 0 || restored == 0 {
		t.Fatalf("undo = %d %d %v", restored, failed, err)
	}
	mustExist(t, f.epPath, f.extraPath, filepath.Join(f.root, "doctor who", "poster.jpg"),
		filepath.Join(f.root, "doctor who", "s3", "3x00.The Runaway Bride commentary.srt"),
		filepath.Join(f.root, "doctor who", "s3", "3x00.The Runaway Bride.en.srt"),
		filepath.Join(f.root, "doctor who", "s3", "3x00.The Runaway Bride.edl"),
		filepath.Join(f.sprites, "manifest.json"))
	mustBeGone(t, newShow)
	if got := pathOfRow(t, h, "tv_series_files", f.ep); got != f.epPath {
		t.Errorf("episode row after undo = %s", got)
	}
	if got := pathOfRow(t, h, "tv_series_files", f.extra); got != f.extraPath {
		t.Errorf("extra row after undo = %s", got)
	}
	var left int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM organize_moves").Scan(&left)
	if left != 0 {
		t.Errorf("%d move records left after undo", left)
	}
}

// Films: one at the root gets a folder of its own, a folder holding one film
// is renamed with its pictures, a folder of the user's own holding two films
// is kept, an unmatched film stays put.
func TestOrganizeMovies(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "movies", "movies")
	add := func(rel string, tmdbID int, status string) int64 {
		p := filepath.Join(root, rel)
		writeFile(t, p, "x")
		return insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, ?, ?)", lib, p, tmdbID, status)
	}
	loose := add("The.Banshees.of.Inisherin.2022.720p.mkv", 1, "matched")
	own := add("Mickey 17 2025 1080p/Mickey 17 2025 1080p.mkv", 2, "matched")
	writeFile(t, filepath.Join(root, "Mickey 17 2025 1080p", "poster.jpg"), "x")
	brian := add("Monty Python/Life of Brian.mkv", 3, "matched")
	_ = add("Monty Python/Holy Grail.mkv", 4, "matched")
	odd := add("Unknown.Thing.mkv", 0, "unmatched")
	for id, js := range map[int]string{
		1: `{"title":"The Banshees of Inisherin","release_date":"2022-10-21"}`,
		2: `{"title":"Mickey 17","release_date":"2025-03-07"}`,
		3: `{"title":"Life of Brian","release_date":"1979-08-17"}`,
		4: `{"title":"Monty Python and the Holy Grail","release_date":"1975-04-03"}`,
	} {
		if _, err := h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES (?, ?)", "movie:"+itoa(int64(id)), js); err != nil {
			t.Fatal(err)
		}
	}
	p, err := h.planOrganize(ctx, lib, false)
	if err != nil {
		t.Fatal(err)
	}
	h.runOrganize(ctx, p, 1)
	for id, want := range map[int64]string{
		loose: "The Banshees of Inisherin (2022)/The Banshees of Inisherin (2022).mkv",
		own:   "Mickey 17 (2025)/Mickey 17 (2025).mkv",
		brian: "Monty Python/Life of Brian (1979)/Life of Brian (1979).mkv",
		odd:   "Unknown.Thing.mkv",
	} {
		if got := pathOfRow(t, h, "movie_files", id); got != filepath.Join(root, want) {
			t.Errorf("row %d = %s, want %s", id, got, want)
		}
	}
	mustExist(t, filepath.Join(root, "Mickey 17 (2025)", "poster.jpg"))
	mustBeGone(t, filepath.Join(root, "Mickey 17 2025 1080p"))
}

// id3File writes a minimal ID3v2.3 file; an empty title writes no title frame.
func id3File(t *testing.T, path, title, artist, album string) {
	t.Helper()
	frame := func(id, val string) []byte {
		payload := append([]byte{0}, []byte(val)...)
		sz := len(payload)
		return append(append([]byte(id), byte(sz>>24), byte(sz>>16), byte(sz>>8), byte(sz), 0, 0), payload...)
	}
	var body []byte
	if title != "" {
		body = append(body, frame("TIT2", title)...)
	}
	body = append(body, frame("TPE1", artist)...)
	body = append(body, frame("TPE2", artist)...)
	body = append(body, frame("TALB", album)...)
	sz := len(body)
	blob := append([]byte{'I', 'D', '3', 3, 0, 0, byte((sz >> 21) & 0x7F), byte((sz >> 14) & 0x7F), byte((sz >> 7) & 0x7F), byte(sz & 0x7F)}, body...)
	writeFile(t, path, string(blob))
}

// Music: tracks move to Artist/Album/NN - Title; a title the file name gave
// loses its track number in the file's tags and its name; a title the file's
// tags carry is never touched; a play stays with its track.
func TestOrganizeMusic(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "music", "music")
	dir := filepath.Join(root, "Temptations", "Ultimate")
	derived := filepath.Join(dir, "02 My Girl.mp3")
	tagged := filepath.Join(dir, "05 whatever.mp3")
	id3File(t, derived, "", "The Temptations", "The Ultimate Collection")
	id3File(t, tagged, "Get Ready", "The Temptations", "The Ultimate Collection")
	// A tag that says the same as the file name is still the file's own tag.
	ownTag := filepath.Join(dir, "03 Cloud Nine.mp3")
	id3File(t, ownTag, "03 Cloud Nine", "The Temptations", "The Ultimate Collection")
	writeFile(t, filepath.Join(dir, "folder.jpg"), "x")
	if err := scan.New(h.cfg, h.db).ScanFiles(ctx, lib, []string{derived, tagged, ownTag}); err != nil {
		t.Fatal(err)
	}
	var derivedID, taggedID int64
	_ = h.db.QueryRow("SELECT id FROM music_tracks WHERE abs_path=?", derived).Scan(&derivedID)
	_ = h.db.QueryRow("SELECT id FROM music_tracks WHERE abs_path=?", tagged).Scan(&taggedID)
	if derivedID == 0 || taggedID == 0 {
		t.Fatal("scan made no rows")
	}
	if _, err := h.db.Exec("INSERT INTO play_history (track_id, library_id, album_id, artist_id) SELECT id, library_id, album_id, artist_id FROM music_tracks WHERE id=?", derivedID); err != nil {
		t.Fatal(err)
	}
	p, err := h.planOrganize(ctx, lib, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Fills != 1 {
		t.Fatalf("fills = %d (items %+v)", p.Fills, p.Items)
	}
	res := h.runOrganize(ctx, p, 1)
	if res.Filled != 1 || res.Moved != 3 {
		t.Fatalf("result = %+v", res)
	}
	album := filepath.Join(root, "The Temptations", "The Ultimate Collection")
	wantDerived := filepath.Join(album, "02 - My Girl.mp3")
	wantTagged := filepath.Join(album, "Get Ready.mp3")
	if got := pathOfRow(t, h, "music_tracks", derivedID); got != wantDerived {
		t.Errorf("derived = %s", got)
	}
	if got := pathOfRow(t, h, "music_tracks", taggedID); got != wantTagged {
		t.Errorf("tagged = %s", got)
	}
	if title, err := music.TitleTag(filepath.Join(album, "03 Cloud Nine.mp3")); err != nil || title != "03 Cloud Nine" {
		t.Errorf("a title tag the file had was changed: %q %v", title, err)
	}
	if title, err := music.TitleTag(wantDerived); err != nil || title != "My Girl" {
		t.Errorf("title tag = %q %v", title, err)
	}
	var title string
	_ = h.db.QueryRow("SELECT title FROM music_tracks WHERE id=?", derivedID).Scan(&title)
	if title != "My Girl" {
		t.Errorf("row title = %q", title)
	}
	var plays int
	_ = h.db.QueryRow("SELECT COUNT(*) FROM play_history WHERE track_id=?", derivedID).Scan(&plays)
	if plays != 1 {
		t.Errorf("plays = %d", plays)
	}
	mustExist(t, filepath.Join(album, "folder.jpg"))
	mustBeGone(t, filepath.Join(root, "Temptations"))
}

// Two files wanting one name: the first takes it, the second stays. A name
// already on disk is never overwritten. Two albums wanting one folder: the
// second stays.
func TestOrganizeNeverClobbers(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "movies", "movies")
	a := filepath.Join(root, "Film.2020.720p.mkv")
	b := filepath.Join(root, "Film.2020.1080p.mkv")
	writeFile(t, a, "a")
	writeFile(t, b, "b")
	ida := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, a)
	idb := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, b)
	if _, err := h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES ('movie:7', ?)", `{"title":"Film","release_date":"2020-01-01"}`); err != nil {
		t.Fatal(err)
	}
	p, err := h.planOrganize(ctx, lib, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Moves != 1 || p.Skipped[skipCollision] != 1 {
		t.Fatalf("plan = %d %v", p.Moves, p.Skipped)
	}
	h.runOrganize(ctx, p, 1)
	if got := pathOfRow(t, h, "movie_files", ida); got != filepath.Join(root, "Film (2020)", "Film (2020).mkv") {
		t.Errorf("first = %s", got)
	}
	if got := pathOfRow(t, h, "movie_files", idb); got != b {
		t.Errorf("second moved: %s", got)
	}

	// The name is now taken on disk: a third copy stays, and the file there
	// keeps its bytes.
	c := filepath.Join(root, "Film.2020.mkv")
	writeFile(t, c, "c")
	insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, c)
	p, _ = h.planOrganize(ctx, lib, false)
	if p.Skipped[skipExists] < 1 {
		t.Fatalf("taken name not refused: %v", p.Skipped)
	}
	h.runOrganize(ctx, p, 2)
	if b, _ := os.ReadFile(filepath.Join(root, "Film (2020)", "Film (2020).mkv")); string(b) != "a" {
		t.Errorf("overwritten: %q", b)
	}

	// Music: two albums with one title and year by Various Artists want one
	// folder; the lower album id takes it.
	mp := &orgPlan{Type: "music", Items: []orgItem{
		{RowID: 1, album: 10, From: "/m/x/1.mp3", To: "/m/Various Artists/Hits/01 - A.mp3"},
		{RowID: 2, album: 11, From: "/m/y/1.mp3", To: "/m/Various Artists/Hits/01 - B.mp3"},
	}}
	checkTargets(mp)
	if mp.Items[0].Skip != "" || mp.Items[1].Skip != skipCollision {
		t.Errorf("folder clash = %q %q", mp.Items[0].Skip, mp.Items[1].Skip)
	}
}

// A row that can't be updated puts its file back.
func TestOrganizePutsFileBackWhenRowFails(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "movies", "movies")
	a := filepath.Join(root, "Film.2020.mkv")
	writeFile(t, a, "a")
	id := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, a)
	_, _ = h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES ('movie:7', ?)", `{"title":"Film","release_date":"2020-01-01"}`)
	if _, err := h.db.Exec(`CREATE TRIGGER no_moves BEFORE UPDATE OF abs_path ON movie_files BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	p, _ := h.planOrganize(ctx, lib, false)
	if res := h.runOrganize(ctx, p, 1); res.Failed != 1 || res.Moved != 0 {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, a)
	mustBeGone(t, filepath.Join(root, "Film (2020)", "Film (2020).mkv"))
	if got := pathOfRow(t, h, "movie_files", id); got != a {
		t.Errorf("row = %s", got)
	}
}

// Off: the chain queues nothing. Switched on: the files already there are
// left alone and a file added afterwards is tidied.
func TestOrganizeNewOnlyAfterSwitchingOn(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "movies", "movies")
	_, _ = h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES ('movie:7', ?), ('movie:8', ?)",
		`{"title":"Old","release_date":"2001-01-01"}`, `{"title":"New","release_date":"2002-01-01"}`)
	old := filepath.Join(root, "Old.2001.mkv")
	writeFile(t, old, "x")
	oldID := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, old)

	jobsOf := func() int {
		var n int
		_ = h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='organize_new'").Scan(&n)
		return n
	}
	h.enqueueOrganizeNew(ctx, lib)
	if jobsOf() != 0 {
		t.Fatal("queued while off")
	}
	if p, _ := h.planOrganize(ctx, lib, true); p.Moves != 0 {
		t.Fatal("a new-files plan with no baseline moved something")
	}
	if err := h.saveAPIKey(ctx, organizeEnabledKey, "1"); err != nil {
		t.Fatal(err)
	}
	niu := filepath.Join(root, "New.2002.mkv")
	writeFile(t, niu, "x")
	newID := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 8, 'matched')", lib, niu)
	if err := h.organizeLibrary(ctx, lib, 1, true, nil); err != nil {
		t.Fatal(err)
	}
	if got := pathOfRow(t, h, "movie_files", oldID); got != old {
		t.Errorf("an old file was renamed: %s", got)
	}
	if got := pathOfRow(t, h, "movie_files", newID); got != filepath.Join(root, "New (2002)", "New (2002).mkv") {
		t.Errorf("new file = %s", got)
	}
	h.enqueueOrganizeNew(ctx, lib)
	if jobsOf() != 1 {
		t.Errorf("queued %d jobs while on", jobsOf())
	}
	// Saving "on" again keeps the first baseline.
	var before string
	_ = h.db.QueryRow("SELECT value FROM app_settings WHERE key=?", organizeSinceKey).Scan(&before)
	_ = h.saveAPIKey(ctx, organizeEnabledKey, "1")
	var after string
	_ = h.db.QueryRow("SELECT value FROM app_settings WHERE key=?", organizeSinceKey).Scan(&after)
	if before != after {
		t.Errorf("baseline moved: %s → %s", before, after)
	}
}

// A Free Resources library and a books library are refused; the dry run is
// served over the management socket.
func TestOrganizeRefusalsAndDryRunEndpoint(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	books, _ := ownLibrary(t, h, "books", "books")
	if _, err := h.planOrganize(ctx, books, false); err != errOrganizeUnsupported {
		t.Errorf("books = %v", err)
	}
	free, err := h.ensureOpenLibrary(ctx, "classic", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.planOrganize(ctx, free.ID, false); err != errOrganizeFree {
		t.Errorf("free = %v", err)
	}
	if _, err := h.planOrganize(ctx, 999, false); err != sql.ErrNoRows {
		t.Errorf("missing = %v", err)
	}
	movies, root := ownLibrary(t, h, "movies", "movies")
	writeFile(t, filepath.Join(root, "Film.2020.mkv"), "x")
	insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", movies, filepath.Join(root, "Film.2020.mkv"))
	_, _ = h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES ('movie:7', ?)", `{"title":"Film","release_date":"2020-01-01"}`)
	rec := httptest.NewRecorder()
	h.ManagementRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/organize?id="+itoa(movies), nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"moves":1`) || !strings.Contains(rec.Body.String(), "Film (2020).mkv") {
		t.Errorf("dry run = %d %s", rec.Code, rec.Body.String())
	}
	mustExist(t, filepath.Join(root, "Film.2020.mkv"))
	rec = httptest.NewRecorder()
	h.ManagementRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/organize?id="+itoa(books), nil))
	if rec.Code != 400 {
		t.Errorf("books dry run = %d", rec.Code)
	}
}

// A folder whose media did not all move keeps everything else it holds.
func TestOrganizeLeavesAFolderWithMediaThatStayed(t *testing.T) {
	f := newTVFixture(t)
	h, ctx := f.h, context.Background()
	season := filepath.Join(f.root, "silo", "s1")
	ep := filepath.Join(season, "Silo.S01E01.mkv")
	odd := filepath.Join(season, "Silo.S01E09.mkv")
	thumb := filepath.Join(season, "thumb.jpg")
	for _, p := range []string{ep, odd, thumb} {
		writeFile(t, p, "x")
	}
	epID := insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", f.lib, ep)
	oddID := insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", f.lib, odd)
	if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv)
VALUES (?, 'matched', 'tmdb', '125988', 1, '1'), (?, 'unmatched', '', '', 1, '9')`, epID, oddID); err != nil {
		t.Fatal(err)
	}
	cache(t, h, "tv_series_metadata_cache", "show:125988", `{"name":"Silo","first_air_date":"2023-05-04"}`)
	p, err := h.planOrganize(ctx, f.lib, false)
	if err != nil {
		t.Fatal(err)
	}
	res := h.runOrganize(ctx, p, 5)
	mustExist(t, filepath.Join(f.root, "Silo (2023)", "Season 01", "Silo (2023) - S01E01.mkv"), odd, thumb)
	if res.LeftBehind < 1 {
		t.Errorf("left behind = %d", res.LeftBehind)
	}
}

// A show numbered differently from TMDB keeps every name; an episode TMDB's
// saved season doesn't list keeps its own; a loose special counts only
// against itself.
func TestOrganizeTVTrustsOnlyTMDBNumbering(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "tv", "tv")
	add := func(rel, series string, season int, eps string) int64 {
		p := filepath.Join(root, rel)
		writeFile(t, p, "x")
		id := insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", lib, p)
		if _, err := h.db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv)
VALUES (?, 'matched', 'tmdb', ?, ?, ?)`, id, series, season, eps); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Bake Off: TMDB lists seasons 1-2; the files run to series 10.
	bake1 := add("Bake Off/s1/1x01.mkv", "87012", 1, "1")
	bake10 := add("Bake Off/s10/10x01.mkv", "87012", 10, "1")
	cache(t, h, "tv_series_metadata_cache", "show:87012", `{"name":"Bake Off","first_air_date":"2017-08-29","seasons":[{"season_number":1},{"season_number":2}]}`)
	// Taskmaster: season 1 saved with episodes 1-2; a file says E07; a
	// special TMDB doesn't list.
	ok := add("Taskmaster/s1/1x01.mkv", "63404", 1, "1")
	odd := add("Taskmaster/s1/1x07.mkv", "63404", 1, "7")
	special := add("Taskmaster/s0/0x01.mkv", "63404", 0, "1")
	cache(t, h, "tv_series_metadata_cache", "show:63404", `{"name":"Taskmaster","first_air_date":"2015-07-28","seasons":[{"season_number":1}]}`)
	cache(t, h, "tv_series_metadata_cache", "show:63404:season:1", `{"season_number":1,"episodes":[{"episode_number":1,"name":"Melon Buffet"},{"episode_number":2,"name":"The Pie Whisperer"}]}`)

	p, err := h.planOrganize(ctx, lib, false)
	if err != nil {
		t.Fatal(err)
	}
	h.runOrganize(ctx, p, 1)
	for id, want := range map[int64]string{
		bake1:   "Bake Off/s1/1x01.mkv",
		bake10:  "Bake Off/s10/10x01.mkv",
		ok:      "Taskmaster (2015)/Season 01/Taskmaster (2015) - S01E01 - Melon Buffet.mkv",
		odd:     "Taskmaster/s1/1x07.mkv",
		special: "Taskmaster/s0/0x01.mkv",
	} {
		if got := pathOfRow(t, h, "tv_series_files", id); got != filepath.Join(root, want) {
			t.Errorf("row %d = %s, want %s", id, got, want)
		}
	}
	if p.Skipped[skipNumbering] != 2 || p.Skipped[skipEpisode] != 2 {
		t.Errorf("skipped = %v", p.Skipped)
	}
	// The automatic run, which sees only new rows, leaves a file that was
	// there before alone and still knows the show's numbering is off.
	before := add("Taskmaster/s1/1x02.mkv", "63404", 1, "2")
	if err := h.saveAPIKey(ctx, organizeEnabledKey, "1"); err != nil {
		t.Fatal(err)
	}
	bake2 := add("Bake Off/s2/2x01.mkv", "87012", 2, "1")
	if err := h.organizeLibrary(ctx, lib, 2, true, nil); err != nil {
		t.Fatal(err)
	}
	if got := pathOfRow(t, h, "tv_series_files", bake2); got != filepath.Join(root, "Bake Off/s2/2x01.mkv") {
		t.Errorf("new Bake Off file moved: %s", got)
	}
	if got := pathOfRow(t, h, "tv_series_files", before); got != filepath.Join(root, "Taskmaster/s1/1x02.mkv") {
		t.Errorf("a file from before the setting moved: %s", got)
	}
}

// Files listed to keep don't move, in the dry run or the run.
func TestOrganizeKeepList(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	lib, root := ownLibrary(t, h, "movies", "movies")
	_, _ = h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, payload_json) VALUES ('movie:7', ?), ('movie:8', ?)",
		`{"title":"Kept","release_date":"2001-01-01"}`, `{"title":"Moved","release_date":"2002-01-01"}`)
	kept := filepath.Join(root, "Kept.2001.mkv")
	moved := filepath.Join(root, "Moved.2002.mkv")
	writeFile(t, kept, "x")
	writeFile(t, moved, "x")
	keptID := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 7, 'matched')", lib, kept)
	movedID := insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status) VALUES (?, ?, 8, 'matched')", lib, moved)
	rec := httptest.NewRecorder()
	h.ManagementRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/organize?id="+itoa(lib)+"&keep="+url.QueryEscape(kept)+"&keep=relative.mkv", nil))
	if !strings.Contains(rec.Body.String(), `"moves":1`) || !strings.Contains(rec.Body.String(), skipKept) {
		t.Errorf("dry run = %s", rec.Body.String())
	}
	if err := h.organizeLibrary(ctx, lib, 1, false, map[string]bool{kept: true}); err != nil {
		t.Fatal(err)
	}
	if got := pathOfRow(t, h, "movie_files", keptID); got != kept {
		t.Errorf("kept file moved: %s", got)
	}
	if got := pathOfRow(t, h, "movie_files", movedID); got != filepath.Join(root, "Moved (2002)", "Moved (2002).mkv") {
		t.Errorf("other file = %s", got)
	}
}

// A match made by title alone can be the wrong film or show; when the file's
// own year says so, it keeps its name. A year either side is not a
// disagreement, and a match the user picked is not doubted.
func TestOrganizeKeepsANameWhoseYearDisagrees(t *testing.T) {
	h := newOpenMediaHandler(t)
	ctx := context.Background()
	movies, mroot := ownLibrary(t, h, "movies", "movies")
	tv, troot := ownLibrary(t, h, "tv", "tv")
	cache(t, h, "movie_metadata_cache", "movie:1", `{"title":"The Meaning of Life","release_date":"2009-01-01"}`)
	cache(t, h, "tv_series_metadata_cache", "show:7", `{"name":"One Piece","first_air_date":"1999-10-20"}`)
	want := map[string]string{}
	film := func(name string, year int, source, skip string) {
		p := filepath.Join(mroot, name)
		writeFile(t, p, "x")
		insertID(t, h, "INSERT INTO movie_files (library_id, abs_path, tmdb_id, match_status, year, match_source) VALUES (?, ?, 1, 'matched', ?, ?)", movies, p, year, source)
		want[p] = skip
	}
	// Each in a folder of its own, so no two want one name.
	film("a/x.1983.mkv", 1983, "tmdb", skipYear)
	film("b/x.2011.mkv", 2011, "tmdb", skipYear)
	film("near/x.2010.mkv", 2010, "tmdb", "")
	film("unknown/x.mkv", 0, "tmdb", "")
	film("picked/x.1983.mkv", 1983, "manual", "")
	episode := func(name, method, skip string) {
		p := filepath.Join(troot, name)
		writeFile(t, p, "x")
		id := insertID(t, h, "INSERT INTO tv_series_files (library_id, abs_path) VALUES (?, ?)", tv, p)
		insertID(t, h, `INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv, match_method)
VALUES (?, 'matched', 'tmdb', '7', 1, ?, ?)`, id, itoa(id), method)
		want[p] = skip
	}
	episode("One Piece (2023)/One.Piece.S01E01.mkv", "sxe", skipYear)
	episode("One Piece/One.Piece.S01E02.mkv", "sxe", "")
	episode("One Piece (2022)/One.Piece.S01E03.mkv", "manual", "")
	for _, lib := range []int64{movies, tv} {
		p, err := h.planOrganize(ctx, lib, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Items {
			skip := it.Skip
			if skip == skipCollision || skip == skipExists {
				skip = "" // the films share one name; only the year is asked about
			}
			if skip != want[it.From] {
				t.Errorf("%s: skip %q, want %q", it.From, it.Skip, want[it.From])
			}
			delete(want, it.From)
		}
	}
	if len(want) != 0 {
		t.Errorf("never planned: %v", want)
	}
}
