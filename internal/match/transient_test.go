package match

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"hespera/internal/ratelimit"
)

// A MusicBrainz outage (503/429 rate limit, any other 5xx) is no answer about
// the album: the attempt stamp written up front is put back, so the next
// non-force run retries instead of parking the album for the whole TTL, and
// the album's status is left as it was. (The definitive no-match keeping its
// stamp is TestMatchAlbumsRecheckTTL.)
func TestMatchAlbumsTransientFailureRetries(t *testing.T) {
	for _, code := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusBadGateway} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			db := openTestDB(t)
			ctx := context.Background()

			var hits atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(code)
			}))
			defer srv.Close()
			m := &Matcher{db: db, mb: &MBClient{client: srv.Client(), baseURL: srv.URL, limiter: ratelimit.New(0)}}

			libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
			libID, _ := libRes.LastInsertId()
			arRes, _ := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,'Somebody')`, libID)
			arID, _ := arRes.LastInsertId()
			res, err := db.Exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,match_status,match_checked_at) VALUES (?,?,?,'Some Album',2001,'',?)`, libID, arID, arID, oldStamp)
			if err != nil {
				t.Fatal(err)
			}
			albumID, _ := res.LastInsertId()

			if err := m.matchAlbums(ctx, 0, libID, false); err != nil {
				t.Fatalf("matchAlbums: %v", err)
			}
			if hits.Load() == 0 {
				t.Fatal("album was not attempted")
			}
			var stamp, status string
			if err := db.QueryRow(`SELECT match_checked_at, match_status FROM music_albums WHERE id=?`, albumID).Scan(&stamp, &status); err != nil {
				t.Fatal(err)
			}
			if stamp != oldStamp {
				t.Fatalf("HTTP %d parked the album: match_checked_at = %q, want the prior stamp %q", code, stamp, oldStamp)
			}
			if status != "" {
				t.Fatalf("HTTP %d changed match_status to %q, want it left ''", code, status)
			}
			hits.Store(0)
			if err := m.matchAlbums(ctx, 0, libID, false); err != nil {
				t.Fatalf("matchAlbums rerun: %v", err)
			}
			if hits.Load() == 0 {
				t.Fatalf("HTTP %d: next non-force run did not retry the album", code)
			}
		})
	}
}
