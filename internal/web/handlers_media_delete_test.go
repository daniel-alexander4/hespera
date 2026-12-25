package web

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mediaLib makes a library of kind under the handler's media root.
func mediaLib(t *testing.T, h *Handler, kind string) (int64, string) {
	t.Helper()
	root := filepath.Join(h.cfg.MediaRoot, kind)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := h.db.Exec("INSERT INTO libraries(name,type,root_path) VALUES(?,?,?)", kind, kind, root)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id, root
}

func touch(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func postMediaDelete(t *testing.T, h *Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, req)
	return rec
}

func rowCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A film goes with its subtitle files and its emptied folder; a file merely
// starting with the same words stays, and so does the library root.
func TestMovieDeleteRemovesFileSidecarsAndRows(t *testing.T) {
	h, db := newTestHandler(t)
	lib, root := mediaLib(t, h, "movies")
	dir := filepath.Join(root, "Blender")
	film := touch(t, filepath.Join(dir, "Sintel (2010).mp4"))
	srt := touch(t, filepath.Join(dir, "Sintel (2010).en.srt"))
	edl := touch(t, filepath.Join(dir, "Sintel (2010).EDL"))
	other := touch(t, filepath.Join(dir, "Sintel (2010) commentary.srt"))
	res, _ := db.Exec("INSERT INTO movie_files(library_id,abs_path,guessed_title,tmdb_id,match_status) VALUES(?,?,?,?, 'matched')", lib, film, "Sintel", 45745)
	fid, _ := res.LastInsertId()
	_, _ = db.Exec("INSERT INTO movie_playback_progress(file_id, position_seconds, duration_seconds) VALUES(?, 30, 900)", fid)

	if rec := httptest.NewRecorder(); true {
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/movie/delete?tmdb_id=45745", nil))
		if rec.Code != http.StatusMethodNotAllowed || !exists(film) {
			t.Fatalf("GET = %d", rec.Code)
		}
	}
	rec := postMediaDelete(t, h, "/movie/delete", url.Values{"tmdb_id": {"45745"}, "title": {"Sintel"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/movies?deleted=Sintel" {
		t.Fatalf("delete = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if exists(film) || exists(srt) || exists(edl) {
		t.Fatal("the film or a sidecar is still there")
	}
	if !exists(other) {
		t.Fatal("a file that only starts with the same name was deleted")
	}
	if rowCount(t, db, "SELECT COUNT(*) FROM movie_files") != 0 || rowCount(t, db, "SELECT COUNT(*) FROM movie_playback_progress") != 0 {
		t.Fatal("rows left")
	}
}

// One file outside its library refuses the whole delete: nothing is touched.
func TestDeleteRefusesAFileOutsideItsLibrary(t *testing.T) {
	h, db := newTestHandler(t)
	lib, root := mediaLib(t, h, "tv")
	inside := touch(t, filepath.Join(root, "Show", "e1.mkv"))
	outside := touch(t, filepath.Join(h.cfg.MediaRoot, "elsewhere", "e2.mkv"))
	for i, p := range []string{inside, outside} {
		res, _ := db.Exec("INSERT INTO tv_series_files(library_id,abs_path) VALUES(?,?)", lib, p)
		id, _ := res.LastInsertId()
		_, _ = db.Exec("INSERT INTO tv_series_identities(file_id,status,provider,series_id,season_number,episode_numbers_csv) VALUES(?, 'matched', 'local', 'local-1', 1, ?)", id, fmt.Sprint(i+1))
	}
	rec := postMediaDelete(t, h, "/tv/series/delete", url.Values{"series_id": {"local-1"}, "name": {"Show"}})
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/tv/series/local-1?error=") {
		t.Fatalf("delete = %d %s", rec.Code, loc)
	}
	if !exists(inside) || !exists(outside) || rowCount(t, db, "SELECT COUNT(*) FROM tv_series_files") != 2 {
		t.Fatal("a refused delete touched something")
	}
}

// A show goes whole — every file of it, only it — and an episode goes alone,
// back to its season, or to TV when it was the last.
func TestTVSeriesAndEpisodeDelete(t *testing.T) {
	h, db := newTestHandler(t)
	lib, root := mediaLib(t, h, "tv")
	add := func(series string, season, ep int, p string) (int64, string) {
		touch(t, p)
		thumb := touch(t, filepath.Join(h.cfg.DataDir, "thumbs", "tv", fmt.Sprintf("ep_%s_%d_%d.jpg", series, season, ep)))
		res, _ := db.Exec("INSERT INTO tv_series_files(library_id,abs_path,thumb_path) VALUES(?,?,?)", lib, p, thumb)
		id, _ := res.LastInsertId()
		_, _ = db.Exec("INSERT INTO tv_series_identities(file_id,status,provider,series_id,season_number,episode_numbers_csv) VALUES(?, 'matched', 'local', ?, ?, ?)", id, series, season, fmt.Sprint(ep))
		return id, thumb
	}
	for _, series := range []string{"local-1", "local-2", "local-3"} {
		if _, err := db.Exec("INSERT INTO tv_series_track_prefs(series_id, sub_state) VALUES(?, 'off')", series); err != nil {
			t.Fatal(err)
		}
	}
	a1, thumbA := add("local-1", 1, 1, filepath.Join(root, "Course", "Lecture 1.mp4"))
	add("local-1", 1, 2, filepath.Join(root, "Course", "Lecture 2.mp4"))
	b1, _ := add("local-2", 1, 1, filepath.Join(root, "Films", "A.mp4"))
	b2, _ := add("local-2", 1, 2, filepath.Join(root, "Films", "B.mp4"))

	rec := postMediaDelete(t, h, "/tv/episode/delete", url.Values{"file": {fmt.Sprint(b1)}, "name": {"A"}})
	if loc := rec.Header().Get("Location"); loc != "/tv/season/?series=local-2&season=1&deleted=A" {
		t.Fatalf("episode delete → %s", loc)
	}
	if exists(filepath.Join(root, "Films", "A.mp4")) || !exists(filepath.Join(root, "Films", "B.mp4")) {
		t.Fatal("the episode delete took the wrong files")
	}
	choice := func(series string) int {
		return rowCount(t, db, "SELECT COUNT(*) FROM tv_series_track_prefs WHERE series_id=?", series)
	}
	if choice("local-2") != 1 {
		t.Fatal("deleting one of a show's episodes dropped its audio/subtitle choice")
	}
	rec = postMediaDelete(t, h, "/tv/series/delete", url.Values{"series_id": {"local-1"}, "name": {"Course"}})
	if loc := rec.Header().Get("Location"); loc != "/tv?deleted=Course" {
		t.Fatalf("show delete → %s", loc)
	}
	if exists(filepath.Join(root, "Course")) || exists(thumbA) {
		t.Fatal("the show's files, folder or thumbnails are still there")
	}
	if !exists(filepath.Join(root, "Films", "B.mp4")) || rowCount(t, db, "SELECT COUNT(*) FROM tv_series_files") != 1 || rowCount(t, db, "SELECT COUNT(*) FROM tv_series_identities WHERE file_id=?", a1) != 0 {
		t.Fatal("the show delete took another show's episode, or left its own rows")
	}

	rec = postMediaDelete(t, h, "/tv/episode/delete", url.Values{"file": {fmt.Sprint(b2)}, "name": {"B"}})
	if loc := rec.Header().Get("Location"); loc != "/tv?deleted=B" {
		t.Fatalf("last episode → %s", loc)
	}
	if exists(filepath.Join(root, "Films")) {
		t.Fatal("the emptied folder stayed")
	}
	// A deleted show's choice goes with it, whether the show or its last
	// episode was deleted; a show with no files deleted here keeps its own.
	if choice("local-1") != 0 || choice("local-2") != 0 || choice("local-3") != 1 {
		t.Fatalf("choices left: local-1=%d local-2=%d local-3=%d, want 0 0 1", choice("local-1"), choice("local-2"), choice("local-3"))
	}
	if !exists(root) {
		t.Fatal("the library root went")
	}
	if rec := postMediaDelete(t, h, "/tv/series/delete", url.Values{"series_id": {"../x"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("bad series id = %d", rec.Code)
	}
}

// An audiobook goes with its cover thumbnail; a file already gone just loses
// its row.
func TestAudiobookDelete(t *testing.T) {
	h, db := newTestHandler(t)
	lib, root := mediaLib(t, h, "audiobooks")
	book := touch(t, filepath.Join(root, "LibriVox", "Book [x].m4b"))
	thumb := touch(t, filepath.Join(h.cfg.DataDir, "thumbs", "audiobooks", "a.webp"))
	res, _ := db.Exec("INSERT INTO audiobooks(library_id,abs_path,title,thumb_path) VALUES(?,?,?,?)", lib, book, "Book", thumb)
	id, _ := res.LastInsertId()
	rec := postMediaDelete(t, h, "/audiobook/delete", url.Values{"id": {fmt.Sprint(id)}})
	if loc := rec.Header().Get("Location"); loc != "/audiobooks?deleted=Book" {
		t.Fatalf("delete → %d %s", rec.Code, loc)
	}
	if exists(book) || exists(thumb) || rowCount(t, db, "SELECT COUNT(*) FROM audiobooks") != 0 {
		t.Fatal("file, thumbnail or row left")
	}
	res, _ = db.Exec("INSERT INTO audiobooks(library_id,abs_path,title) VALUES(?,?,?)", lib, filepath.Join(root, "gone.m4b"), "Gone")
	id, _ = res.LastInsertId()
	if loc := postMediaDelete(t, h, "/audiobook/delete", url.Values{"id": {fmt.Sprint(id)}}).Header().Get("Location"); loc != "/audiobooks?deleted=Gone" {
		t.Fatalf("gone file → %s", loc)
	}
}

// A player still open after its file was deleted saves its place into a row
// that is gone: 404, not a server error, for every kind.
func TestProgressForADeletedFileIs404(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{"/tv/playback-progress", "/movie/playback-progress", "/photo/playback-progress", "/audiobook/playback-progress"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"file_id":999,"position_seconds":5,"duration_seconds":60}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}
