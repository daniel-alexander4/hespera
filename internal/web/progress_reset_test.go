package web

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every progress handler records a save that takes a real place back to the
// start, once, and says nothing for ordinary saves (#135).
func TestProgressResetIsLogged(t *testing.T) {
	h, db := newTestHandler(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec("INSERT INTO libraries (id, name, type, root_path) VALUES (1, 'L', 'tv', '/l')")
	mustExec("INSERT INTO tv_series_files (id, library_id, abs_path, container) VALUES (5, 1, '/l/a.mkv', 'mkv')")
	mustExec("INSERT INTO movie_files (id, library_id, abs_path, container) VALUES (5, 1, '/l/a.mkv', 'mkv')")
	mustExec("INSERT INTO photos (id, library_id, abs_path, kind) VALUES (5, 1, '/l/a.mp4', 'video')")
	mustExec("INSERT INTO audiobooks (id, library_id, abs_path) VALUES (5, 1, '/l/a.m4b')")
	mustExec("INSERT INTO podcasts (id, feed_url, title) VALUES (1, 'https://example.com/f', 'P')")
	mustExec("INSERT INTO podcast_episodes (id, podcast_id, guid, title, audio_url) VALUES (5, 1, 'g', 'E', 'https://example.com/e.mp3')")
	bookID := insertBook(t, db, "/b/x.epub", "epub", "X", "", 5)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	router := h.Router()
	save := func(path, body, query string) string {
		t.Helper()
		buf.Reset()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Referer", "http://example.com/p?file=5"+query)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return buf.String()
	}
	const line = `"msg":"progress went back to the start"`

	for _, kind := range []string{"tv", "movie", "photo", "audiobook", "podcast"} {
		at := func(pos float64, query string) string {
			return save("/"+kind+"/playback-progress", fmt.Sprintf(`{"file_id":5,"position_seconds":%v,"duration_seconds":2700}`, pos), query)
		}
		for _, pos := range []float64{0, 59, 0, 300, 200, 15} { // a start, barely begun, a rewind, just past the start
			if got := at(pos, ""); strings.Contains(got, line) {
				t.Errorf("%s: save at %v logged: %s", kind, pos, got)
			}
		}
		at(60, "")
		got := at(14, "&begin=1")
		for _, want := range []string{line, `"kind":"` + kind + `"`, `"id":5`, `"from":60`, `"to":14`, `"begin":true`, `"remote":"192.0.2.1:1234"`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: reset log lacks %s: %s", kind, want, got)
			}
		}
		if got := at(0, ""); strings.Contains(got, line) {
			t.Errorf("%s: logged twice for one lost place: %s", kind, got)
		}
		at(300, "")
		if got := at(0, ""); !strings.Contains(got, `"begin":false`) {
			t.Errorf("%s: a reset without begin=1 should say so: %s", kind, got)
		}
	}

	book := func(spine int, frac float64) string {
		return save("/book/reading-progress", fmt.Sprintf(`{"book_id":%d,"spine_index":%d,"scroll_fraction":%v}`, bookID, spine, frac), "")
	}
	book(0, 0.5)
	for _, to := range [][2]float64{{0, 0.7}, {2, 0.5}, {3, 0}} { // on in chapter 1, a later chapter, the start of the next
		if got := book(int(to[0]), to[1]); strings.Contains(got, line) {
			t.Errorf("book: moving on to %v logged: %s", to, got)
		}
	}
	book(0, 0)
	for _, from := range []struct {
		spine int
		frac  float64
	}{{2, 0}, {0, 0.5}} {
		if got := book(from.spine, from.frac); strings.Contains(got, line) {
			t.Errorf("book: ordinary save logged: %s", got)
		}
		if got := book(0, 0); !strings.Contains(got, line) || !strings.Contains(got, `"kind":"book"`) {
			t.Errorf("book: reset from %+v not logged: %s", from, got)
		}
		if got := book(0, 0); strings.Contains(got, line) {
			t.Errorf("book: logged twice: %s", got)
		}
	}
}
