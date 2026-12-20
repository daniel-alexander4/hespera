package tmdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestScheduleSeasons(t *testing.T) {
	seasons := []TVSeason{{SeasonNumber: 0}, {SeasonNumber: 1}, {SeasonNumber: 2}, {SeasonNumber: 3}, {SeasonNumber: 4}, {SeasonNumber: 5}}
	got := scheduleSeasons(seasons, map[int]bool{1: true, 2: true, 3: true, 4: true})
	if want := []int{4, 5}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cached 1-4: got %v, want %v (uncached 5 + last two)", got, want)
	}
	got = scheduleSeasons(seasons, map[int]bool{3: true})
	if want := []int{1, 2, 4, 5}; !reflect.DeepEqual(got, want) {
		t.Fatalf("only 3 cached: got %v, want %v (specials never)", got, want)
	}
}

func TestRefreshSchedule(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	var mu sync.Mutex
	var hits []string
	mux := http.NewServeMux()
	mux.HandleFunc("/3/tv/50", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		fmt.Fprint(w, `{"id":50,"name":"Airing","status":"Returning Series","seasons":[
			{"season_number":1},{"season_number":2},{"season_number":3},{"season_number":4,"air_date":"2027-03-06"}]}`)
	})
	mux.HandleFunc("/3/tv/50/season/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		fmt.Fprint(w, `{"season_number":0,"episodes":[{"episode_number":1,"name":"New","air_date":"2027-03-06"}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ch := make(chan time.Time)
	close(ch)
	m := &Matcher{db: db, client: &Client{apiKey: "k", httpClient: srv.Client(), apiBase: srv.URL + "/3", limiter: ch}}

	for _, k := range []string{"show:50:season:1", "show:50:season:2"} {
		if _, err := db.Exec("INSERT INTO tv_series_metadata_cache (entity_key, lang, payload_json, fetched_at) VALUES (?, 'en', '{}', '2026-01-01')", k); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RefreshSchedule(ctx, 50); err != nil {
		t.Fatalf("RefreshSchedule: %v", err)
	}
	want := []string{"/3/tv/50", "/3/tv/50/season/3", "/3/tv/50/season/4"}
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("requests = %v, want %v (season 1 cached and not among the last two)", hits, want)
	}
	var payload string
	if err := db.QueryRow("SELECT payload_json FROM tv_series_metadata_cache WHERE entity_key='show:50:season:4'").Scan(&payload); err != nil {
		t.Fatalf("new season saved: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM tv_series_metadata_cache WHERE entity_key='show:50:season:4:episode:1'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("per-episode key written for the player: n=%d err=%v", n, err)
	}
	var fa string
	if err := db.QueryRow("SELECT fetched_at FROM tv_series_metadata_cache WHERE entity_key='show:50'").Scan(&fa); err != nil || fa < "2026" {
		t.Fatalf("show blob refreshed: %q %v", fa, err)
	}
}
