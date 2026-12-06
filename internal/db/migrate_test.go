package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// migratedTestDB opens a fresh temp DB with the full schema applied.
func migratedTestDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return conn
}

// TestMigrateIntegrityDegraded pins the one-time reclassification: a flagged
// row whose only finding was an audio gap becomes 'degraded' (with the
// playable-residue suffix), while decode-error and repair-failed rows stay
// 'flagged'. Idempotent on re-run.
func TestMigrateIntegrityDegraded(t *testing.T) {
	db := migratedTestDB(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	mustExec(`INSERT INTO libraries (name, type, root_path) VALUES ('tv','tv','/m/tv')`)
	seed := func(path, status, detail string) {
		mustExec(`INSERT INTO tv_series_files (library_id, abs_path, integrity_status, integrity_detail) VALUES (1, ?, ?, ?)`,
			path, status, detail)
	}
	// The real Doctor Who shape: repaired container + gap, previously flagged.
	seed("/m/tv/e2.mkv", "flagged", "container remuxed (6 errors dropped); audio gap 3.9s (missing audio)")
	seed("/m/tv/bad.mkv", "flagged", "bitstream corruption (4 decode errors); audio gap 2.0s (missing audio) — data loss, not auto-repairable")
	seed("/m/tv/failed.mkv", "flagged", "container corruption (repair failed verification); audio gap 1.0s (missing audio)")
	seed("/m/tv/ok.mkv", "repaired", "container remuxed (2 errors dropped)")

	if err := migrateIntegrityDegraded(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	get := func(path string) (status, detail string) {
		t.Helper()
		if err := db.QueryRow(`SELECT integrity_status, integrity_detail FROM tv_series_files WHERE abs_path=?`, path).
			Scan(&status, &detail); err != nil {
			t.Fatalf("query %s: %v", path, err)
		}
		return
	}
	if s, d := get("/m/tv/e2.mkv"); s != "degraded" || !strings.Contains(d, "silence-fills") {
		t.Fatalf("gap-only row: status=%q detail=%q, want degraded + suffix", s, d)
	}
	if s, _ := get("/m/tv/bad.mkv"); s != "flagged" {
		t.Fatalf("decode-error row downgraded to %q", s)
	}
	if s, _ := get("/m/tv/failed.mkv"); s != "flagged" {
		t.Fatalf("repair-failed row downgraded to %q", s)
	}
	if s, _ := get("/m/tv/ok.mkv"); s != "repaired" {
		t.Fatalf("repaired row changed to %q", s)
	}

	// Idempotent: re-running must not double-append the suffix.
	if err := migrateIntegrityDegraded(db); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if _, d := get("/m/tv/e2.mkv"); strings.Count(d, "silence-fills") != 1 {
		t.Fatalf("suffix duplicated on re-run: %q", d)
	}
}

// TestMigrateJobTypeRename renames legacy scan_jobs.job_type values to the
// consistent <media>_<action> scheme (idempotent on re-run).
func TestMigrateJobTypeRename(t *testing.T) {
	db := migratedTestDB(t)
	// Seed rows with the OLD names an upgraded DB would carry, then re-run
	// Migrate to exercise the rename.
	old := []string{"scan", "tvscan", "moviescan", "photoscan", "intro_detect", "tag_writeback", "tv_backdrop_refresh"}
	for _, jt := range old {
		if _, err := db.Exec(`INSERT INTO scan_jobs (library_id, job_type, status, created_at) VALUES (1, ?, 'done', '')`, jt); err != nil {
			t.Fatalf("seed %s: %v", jt, err)
		}
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}

	var stale int
	if err := db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE job_type IN
		('scan','tvscan','moviescan','photoscan','intro_detect','tag_writeback','tv_backdrop_refresh')`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Fatalf("want 0 legacy job_type rows after migrate, got %d", stale)
	}
	for _, jt := range []string{"music_scan", "tv_scan", "movie_scan", "photo_scan", "tv_intro_detect", "music_tag_writeback", "tv_backdrop_fetch"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE job_type=?`, jt).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("want 1 %q row, got %d", jt, n)
		}
	}

	// Idempotent: a second re-run neither changes counts nor errors.
	if err := Migrate(db); err != nil {
		t.Fatalf("third migrate: %v", err)
	}
	var total int
	if err := db.QueryRow(`SELECT COUNT(*) FROM scan_jobs`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != len(old) {
		t.Fatalf("row count changed on re-run: want %d, got %d", len(old), total)
	}
}

// TestMigrateRereadMisdecodedPDFTitles: a PDF stored with a title from before
// octal-escape decoding ("376377000V…") is queued for re-reading; a good
// title, and a non-PDF, are not. Idempotent.
func TestMigrateRereadMisdecodedPDFTitles(t *testing.T) {
	db := migratedTestDB(t)
	if _, err := db.Exec(`INSERT INTO libraries (name, type, root_path) VALUES ('b','books','/b')`); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ path, format, title string }{
		{"/b/bad.pdf", "pdf", "376377000V000o000c000a000l"},
		{"/b/good.pdf", "pdf", "Vocalise"},
		{"/b/odd.epub", "epub", "376377 not a pdf"},
	} {
		if _, err := db.Exec(`INSERT INTO books (library_id, abs_path, format, title, mtime_unix) VALUES (1, ?, ?, ?, 99)`, r.path, r.format, r.title); err != nil {
			t.Fatal(err)
		}
	}
	for run := 0; run < 2; run++ {
		if err := migrateRereadMisdecodedPDFTitles(db); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]int64{}
	rows, err := db.Query(`SELECT abs_path, mtime_unix FROM books`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var m int64
		_ = rows.Scan(&p, &m)
		got[p] = m
	}
	if got["/b/bad.pdf"] != 0 || got["/b/good.pdf"] != 99 || got["/b/odd.epub"] != 99 {
		t.Fatalf("mtimes after migrate: %v", got)
	}
}

// TestMigrateRereadCBRs: a CBR listed before CBR was readable (no pages) is
// queued for re-reading; one already read, and a CBZ with no pages, are not.
func TestMigrateRereadCBRs(t *testing.T) {
	db := migratedTestDB(t)
	if _, err := db.Exec(`INSERT INTO libraries (name, type, root_path) VALUES ('b','books','/b')`); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		path, format string
		pages        int
	}{
		{"/b/old.cbr", "cbr", 0},
		{"/b/read.cbr", "cbr", 24},
		{"/b/zip.cbz", "cbz", 0},
	} {
		if _, err := db.Exec(`INSERT INTO books (library_id, abs_path, format, page_count, mtime_unix) VALUES (1, ?, ?, ?, 99)`, r.path, r.format, r.pages); err != nil {
			t.Fatal(err)
		}
	}
	for run := 0; run < 2; run++ {
		if err := migrateRereadCBRs(db); err != nil {
			t.Fatal(err)
		}
	}
	var old, read, zip int64
	_ = db.QueryRow(`SELECT mtime_unix FROM books WHERE abs_path='/b/old.cbr'`).Scan(&old)
	_ = db.QueryRow(`SELECT mtime_unix FROM books WHERE abs_path='/b/read.cbr'`).Scan(&read)
	_ = db.QueryRow(`SELECT mtime_unix FROM books WHERE abs_path='/b/zip.cbz'`).Scan(&zip)
	if old != 0 || read != 99 || zip != 99 {
		t.Fatalf("mtimes old=%d read=%d zip=%d", old, read, zip)
	}
}

// TestMigrateLibraryTypeHomeMedia proves the libraries-table rebuild renames
// 'photos' → 'home_media' (dropping the dead 'home_videos') while preserving row
// ids and child FKs, and enforces the new CHECK afterward.
func TestMigrateLibraryTypeHomeMedia(t *testing.T) {
	conn, err := Open(filepath.Join(t.TempDir(), "hm.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// The OLD schema an upgraded DB carries: the pre-rename CHECK + a child table
	// with an ON DELETE CASCADE FK; seed a 'photos' library with a child row.
	for _, s := range []string{
		`CREATE TABLE libraries (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL,
		   type TEXT NOT NULL CHECK(type IN ('music','movies','tv','photos','home_videos')),
		   root_path TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT (datetime('now')))`,
		`CREATE TABLE photos (id INTEGER PRIMARY KEY, library_id INTEGER NOT NULL REFERENCES libraries(id) ON DELETE CASCADE)`,
		`INSERT INTO libraries (id, name, type, root_path) VALUES (7, 'Home', 'photos', '/m')`,
		`INSERT INTO photos (id, library_id) VALUES (100, 7)`,
	} {
		if _, err := conn.Exec(s); err != nil {
			t.Fatalf("setup %q: %v", s, err)
		}
	}

	if err := migrateLibraryTypeHomeMedia(conn); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var typ string
	if err := conn.QueryRow("SELECT type FROM libraries WHERE id=7").Scan(&typ); err != nil {
		t.Fatalf("library gone / id not preserved: %v", err)
	}
	if typ != "home_media" {
		t.Fatalf("type=%q, want home_media", typ)
	}
	var libID int64
	if err := conn.QueryRow("SELECT library_id FROM photos WHERE id=100").Scan(&libID); err != nil || libID != 7 {
		t.Fatalf("child row lost its FK: library_id=%d err=%v", libID, err)
	}
	// No FK violation after the rebuild.
	rows, err := conn.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		rows.Close()
		t.Fatal("foreign_key_check reported a violation after migration")
	}
	rows.Close()
	// New CHECK enforced: 'photos' rejected, 'home_media' accepted.
	if _, err := conn.Exec("INSERT INTO libraries (name,type,root_path) VALUES ('x','photos','/x')"); err == nil {
		t.Fatal("old 'photos' type should now be rejected by the CHECK")
	}
	if _, err := conn.Exec("INSERT INTO libraries (name,type,root_path) VALUES ('y','home_media','/y')"); err != nil {
		t.Fatalf("home_media should be accepted: %v", err)
	}
	// Idempotent: a second run is a no-op and doesn't error.
	if err := migrateLibraryTypeHomeMedia(conn); err != nil {
		t.Fatalf("idempotent re-run: %v", err)
	}
}

// TestMigrateRebuildsOldIdentities: a DB whose tv_series_identities predates
// both 'skipped' and the resolved/needs_fix → matched/unmatched rename must
// still migrate (the skipped rebuild runs first and its CHECK refuses the old
// values), with statuses mapped and every column — air_date and year included —
// carried across the rebuild (pending #44).
func TestMigrateRebuildsOldIdentities(t *testing.T) {
	db := migratedTestDB(t)

	// The rebuild's column list must match what a fresh DB has (schemaSQL plus
	// Migrate's ensureColumn adds), or a rebuild drops whatever it omits.
	fresh := map[string]bool{}
	rows, err := db.Query("PRAGMA table_info(tv_series_identities)")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		fresh[name] = true
	}
	rows.Close()
	if len(fresh) != len(identitiesColumns) {
		t.Fatalf("fresh table has %d columns, rebuild list has %d", len(fresh), len(identitiesColumns))
	}
	for _, c := range identitiesColumns {
		if !fresh[c.name] {
			t.Fatalf("rebuild column %q is not in the fresh table", c.name)
		}
	}

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO libraries (name, type, root_path) VALUES ('tv','tv','/m/tv')`)
	mustExec(`INSERT INTO tv_series_files (id, library_id, abs_path) VALUES (1, 1, '/m/tv/a.mkv'), (2, 1, '/m/tv/b.mkv')`)
	// The oldest shape: CHECK without 'skipped', old status names, and the
	// columns ensureColumn added since.
	mustExec(`DROP TABLE tv_series_identities`)
	mustExec(`CREATE TABLE tv_series_identities (
  file_id INTEGER PRIMARY KEY REFERENCES tv_series_files(id) ON DELETE CASCADE,
  status TEXT NOT NULL DEFAULT 'needs_fix' CHECK(status IN ('resolved','needs_fix')),
  provider TEXT NOT NULL DEFAULT '',
  series_id TEXT NOT NULL DEFAULT '',
  season_number INTEGER NOT NULL DEFAULT -1,
  episode_numbers_csv TEXT NOT NULL DEFAULT '',
  match_confidence REAL NOT NULL DEFAULT 0.0,
  match_method TEXT NOT NULL DEFAULT '',
  matched_at TEXT NOT NULL DEFAULT '',
  guessed_title TEXT NOT NULL DEFAULT '',
  air_date TEXT NOT NULL DEFAULT '',
  year INTEGER NOT NULL DEFAULT 0
)`)
	mustExec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, guessed_title, air_date, year)
VALUES (1, 'resolved', 'tmdb', '57243', 3, 'Doctor Who', '2023-11-25', 2023),
       (2, 'needs_fix', '', '', -1, 'Unknown Show', '1999-01-02', 1999)`)

	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate on an old identities table: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	type row struct {
		status, provider, seriesID, title, airDate string
		season, year                               int
	}
	get := func(id int) row {
		t.Helper()
		var r row
		if err := db.QueryRow(`SELECT status, provider, series_id, season_number, guessed_title, air_date, year
FROM tv_series_identities WHERE file_id=?`, id).Scan(&r.status, &r.provider, &r.seriesID, &r.season, &r.title, &r.airDate, &r.year); err != nil {
			t.Fatalf("read identity %d: %v", id, err)
		}
		return r
	}
	if got, want := get(1), (row{"matched", "tmdb", "57243", "Doctor Who", "2023-11-25", 3, 2023}); got != want {
		t.Fatalf("resolved row = %+v, want %+v", got, want)
	}
	if got, want := get(2), (row{"unmatched", "", "", "Unknown Show", "1999-01-02", -1, 1999}); got != want {
		t.Fatalf("needs_fix row = %+v, want %+v", got, want)
	}
	var createSQL string
	if err := db.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name='tv_series_identities'").Scan(&createSQL); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(createSQL, "'skipped'") || strings.Contains(createSQL, "'resolved'") {
		t.Fatalf("rebuilt table has the wrong CHECK: %s", createSQL)
	}
}
