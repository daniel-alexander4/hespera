package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The TV and film players carry their title's cast, and an actor opened from
// there climbs back to the file that was playing.
func TestPlayerCastRow(t *testing.T) {
	h := newPagesHandler(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := h.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	episode := seedTVIdentity(t, h.db, "Show", "matched", h.cfg.MediaRoot)
	exec("UPDATE tv_series_identities SET series_id='1396', season_number=1, episode_numbers_csv='1' WHERE file_id=?", episode)
	film := seedMovieFile(t, h.db, "Film", 2024, "matched", 550, h.cfg.MediaRoot)
	bare := seedMovieFile(t, h.db, "Bare", 2020, "unmatched", 0, h.cfg.MediaRoot)
	exec("INSERT INTO people (tmdb_id, name, art_path) VALUES (1,'Ann Lead','/x.jpg'),(2,'Bo Second','')")
	// The film's id is also a show's: each player must read its own kind.
	exec("INSERT INTO credits (person_id, media_type, media_id, character_name, billing_order) VALUES (1,'tv',1396,'Walt',0),(2,'tv',1396,'Jesse',1),(2,'movie',550,'Tyler',0),(1,'tv',550,'Wrong',0)")

	for _, c := range []struct {
		player, back string
		want, not    []string
	}{
		{fmt.Sprintf("/tv/player?file=%d", episode), "tv",
			[]string{"Ann Lead", "Walt", "/art/person/1", "Bo Second", "Jesse"}, []string{"/art/person/2", "Tyler"}},
		{fmt.Sprintf("/movie/player?file=%d", film), "movie",
			[]string{"Bo Second", "Tyler"}, []string{"Ann Lead", "Wrong"}},
	} {
		code, body := getPage(t, h, c.player)
		if code != http.StatusOK || !strings.Contains(body, `id="mediaCast"`) {
			t.Fatalf("GET %s = %d, cast row missing", c.player, code)
		}
		for _, s := range c.want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: no %q", c.player, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(body, s) {
				t.Errorf("%s: has %q", c.player, s)
			}
		}
		id := c.player[strings.Index(c.player, "=")+1:]
		link := "/person/2?" + c.back + "=" + id
		if !strings.Contains(body, `href="`+link+`"`) {
			t.Errorf("%s: no card linking %s", c.player, link)
		}
		if got := parentOf(t, h, link); got != c.player {
			t.Errorf("Back from %s goes to %q, want %q", link, got, c.player)
		}
		if _, page := getPage(t, h, link); !strings.Contains(page, "data-couch-climb") {
			t.Errorf("%s: Back does not climb off the TV", link)
		}
	}

	if _, body := getPage(t, h, fmt.Sprintf("/movie/player?file=%d", bare)); strings.Contains(body, "mediaCast") {
		t.Error("a film with no cast still has a cast row")
	}
	for _, q := range []string{"", "?tv=999", "?tv=0", "?tv=x", "?movie=//evil.example"} {
		if got := parentOf(t, h, "/person/2"+q); got != "/" {
			t.Errorf("Back from /person/2%s goes to %q, want Home", q, got)
		}
	}
}

// A title played before its page was ever opened has no cast saved: the player
// asks for it, once, and never for a title TMDB doesn't know.
func TestPlayerFetchesMissingCast(t *testing.T) {
	h := newPagesHandler(t)
	h.cfg.TMDBAPIKey = "test-key"
	jobs := func(kind string) (n int) {
		t.Helper()
		if err := h.db.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type=?", kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	bare := seedMovieFile(t, h.db, "Bare", 2020, "unmatched", 0, h.cfg.MediaRoot)
	known := seedMovieFile(t, h.db, "Known", 2021, "matched", 551, h.cfg.MediaRoot)
	if _, err := h.db.Exec("INSERT INTO movie_metadata_cache (entity_key, lang, payload_json) VALUES ('movie:551:cast','en','1')"); err != nil {
		t.Fatal(err)
	}
	getPage(t, h, fmt.Sprintf("/movie/player?file=%d", bare))
	getPage(t, h, fmt.Sprintf("/movie/player?file=%d", known))
	if n := jobs("movie_cast_fetch"); n != 0 {
		t.Fatalf("unmatched or already fetched film queued %d cast fetches", n)
	}
	film := seedMovieFile(t, h.db, "Film", 2024, "matched", 550, h.cfg.MediaRoot)
	getPage(t, h, fmt.Sprintf("/movie/player?file=%d", film))
	if n := jobs("movie_cast_fetch"); n != 1 {
		t.Fatalf("film without cast queued %d fetches, want 1", n)
	}
	episode := seedTVIdentity(t, h.db, "Show", "matched", h.cfg.MediaRoot)
	if _, err := h.db.Exec("UPDATE tv_series_identities SET series_id='1396', season_number=1, episode_numbers_csv='1' WHERE file_id=?", episode); err != nil {
		t.Fatal(err)
	}
	getPage(t, h, fmt.Sprintf("/tv/player?file=%d", episode))
	if n := jobs("tv_cast_fetch"); n != 1 {
		t.Fatalf("show without cast queued %d fetches, want 1", n)
	}
}
