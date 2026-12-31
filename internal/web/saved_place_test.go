package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A saved place that can't be read is not "at the start": the session says it is
// unknown and logs why, so the player doesn't begin at 0 and save that over the
// real place. A file never opened has no row, which is an ordinary start.
func TestUnreadablePlaceIsNotTheStart(t *testing.T) {
	h, db := newTestHandler(t)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	const probe = `{"format":{"duration":"2700"},"streams":[{"codec_type":"audio","codec_name":"aac"}]}`
	mustExec("INSERT INTO libraries (id, name, type, root_path) VALUES (1, 'L', 'tv', '/l')")
	mustExec("INSERT INTO tv_series_files (id, library_id, abs_path, container, stream_info_json) VALUES (5, 1, '/l/a.mkv', 'mkv', ?)", probe)
	mustExec("INSERT INTO movie_files (id, library_id, abs_path, container, stream_info_json) VALUES (5, 1, '/l/a.mkv', 'mkv', ?)", probe)
	mustExec("INSERT INTO photos (id, library_id, abs_path, kind, stream_info_json) VALUES (5, 1, '/l/a.mp4', 'video', ?)", probe)
	mustExec("INSERT INTO audiobooks (id, library_id, abs_path, stream_info_json) VALUES (5, 1, '/l/a.m4b', ?)", probe)
	mustExec("INSERT INTO podcasts (id, feed_url, title) VALUES (1, 'https://example.com/f', 'P')")
	mustExec("INSERT INTO podcast_episodes (id, podcast_id, guid, title, audio_url) VALUES (5, 1, 'g', 'E', 'https://example.com/e.mp3')")

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	const line = `"msg":"saved place not read"`

	router := h.Router()
	for _, kind := range []string{"tv", "movie", "photo", "audiobook", "podcast"} {
		open := func() (at float64, unknown bool) {
			t.Helper()
			buf.Reset()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+kind+"/playback-session?file=5", nil))
			var resp playbackSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
				t.Fatalf("%s session = %d %s", kind, rec.Code, rec.Body)
			}
			return resp.ResumePosition, resp.ResumeUnknown
		}
		table, key := kind+"_playback_progress", "file_id"
		if kind == "podcast" {
			key = "episode_id"
		}
		if at, unknown := open(); at != 0 || unknown || strings.Contains(buf.String(), line) {
			t.Errorf("%s, never opened: at %v, unknown %v, logged %s", kind, at, unknown, buf.String())
		}
		mustExec(fmt.Sprintf("INSERT INTO %s (%s, position_seconds, duration_seconds) VALUES (5, 300, 2700)", table, key))
		if at, unknown := open(); at != 300 || unknown {
			t.Errorf("%s, left at 300: at %v, unknown %v", kind, at, unknown)
		}
		mustExec("ALTER TABLE " + table + " RENAME TO away")
		if at, unknown := open(); at != 0 || !unknown {
			t.Errorf("%s, unreadable: at %v, unknown %v", kind, at, unknown)
		}
		if got := buf.String(); !strings.Contains(got, line) || !strings.Contains(got, `"kind":"`+kind+`"`) {
			t.Errorf("%s: the failed read isn't logged: %s", kind, got)
		}
		mustExec("ALTER TABLE away RENAME TO " + table)
	}
}

// The reader's page carries the place, so a book whose place can't be read
// doesn't open at all; an explicit start still does.
func TestReaderDoesNotOpenAtAnUnreadablePlace(t *testing.T) {
	h, _, root := readyTextbooksHandler(t)
	id := addBook(t, h, root, "Issue.cbz", testCBZ("01.jpg", "02.jpg"))
	get := func(query string) (int, string) {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/book/reader?id=%d%s", id, query), nil))
		return rec.Code, rec.Body.String()
	}
	if code, _ := get(""); code != http.StatusOK {
		t.Fatalf("never opened = %d", code)
	}
	if _, err := h.db.Exec("ALTER TABLE book_reading_progress RENAME TO away"); err != nil {
		t.Fatal(err)
	}
	if code, body := get(""); code != http.StatusInternalServerError || strings.Contains(body, "data-start-index") {
		t.Fatalf("unreadable place = %d %s", code, body)
	}
	for _, q := range []string{"&begin=1", "&end=1"} {
		if code, _ := get(q); code != http.StatusOK {
			t.Fatalf("%s = %d", q, code)
		}
	}
}
