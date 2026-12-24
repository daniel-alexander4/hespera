package match

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hespera/internal/ratelimit"
)

// refusingMB serves 503 to every request whose query contains refuse (all of
// them when refuse is ""), else an empty-but-valid answer, and records the
// queries it saw.
func refusingMB(t *testing.T, refuse string) (*httptest.Server, *atomic.Int64, func() []string) {
	t.Helper()
	var hits atomic.Int64
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		q := r.URL.Query().Get("query")
		mu.Lock()
		seen = append(seen, r.URL.Path+"?"+q)
		mu.Unlock()
		if refuse == "" || strings.Contains(q, refuse) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"artists":[],"release-groups":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func testMBClient(srv *httptest.Server) *MBClient {
	return &MBClient{client: srv.Client(), baseURL: srv.URL, limiter: ratelimit.New(0)}
}

// A refused request is asked again: once for a lookup a page is waiting on,
// mbPatientRetries times inside a match run, and a later success is returned.
func TestMBGetRetriesARefusal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		refusals int64
		wantOK   bool
		wantHits int64
	}{
		{"quick, one refusal", context.Background(), 1, true, 2},
		{"quick, two refusals", context.Background(), 2, false, 1 + mbQuickRetries},
		{"patient, four refusals", withPatience(context.Background()), mbPatientRetries, true, mbPatientRetries + 1},
		{"patient, five refusals", withPatience(context.Background()), mbPatientRetries + 1, false, mbPatientRetries + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) <= tc.refusals {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			_, err := testMBClient(srv).get(tc.ctx, "/artist?query=x")
			if (err == nil) != tc.wantOK {
				t.Fatalf("err = %v, want ok=%v", err, tc.wantOK)
			}
			if hits.Load() != tc.wantHits {
				t.Fatalf("server saw %d requests, want %d", hits.Load(), tc.wantHits)
			}
		})
	}
}

// A refusal pauses the shared limiter for the wait — every request sharing
// it, not only the refused one — and a non-refusal failure is not retried.
func TestMBRefusalPausesTheSharedLimiter(t *testing.T) {
	srv, hits, _ := refusingMB(t, "")
	c := testMBClient(srv)
	c.retryBase, c.retryMax = 60*time.Millisecond, time.Minute
	start := time.Now()
	if _, err := c.get(withPatience(context.Background()), "/artist?query=x"); err == nil {
		t.Fatal("an always-refusing server answered")
	}
	// Waits 60+120+240+480ms before attempts 2-5.
	if el := time.Since(start); el < 850*time.Millisecond {
		t.Fatalf("four refusal waits took %v, want >= ~900ms", el)
	}
	if hits.Load() != mbPatientRetries+1 {
		t.Fatalf("server saw %d requests, want %d", hits.Load(), mbPatientRetries+1)
	}
	// The limiter is the thing that was held: a request on another client
	// sharing it, made while a refusal pause is running, waits it out.
	c.limiter = ratelimit.New(0)
	c.retryBase = 200 * time.Millisecond
	shared := &MBClient{client: srv.Client(), baseURL: srv.URL, limiter: c.limiter}
	go func() { _, _ = c.get(context.Background(), "/artist?query=y") }()
	time.Sleep(50 * time.Millisecond) // the refusal has landed and paused the limiter
	start = time.Now()
	_, _, _ = shared.getOnce(withPatience(context.Background()), "/artist?query=z")
	if el := time.Since(start); el < 100*time.Millisecond {
		t.Fatalf("a request sharing the limiter went out %v into a 200ms refusal pause", el)
	}

	var other atomic.Int64
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	_, _ = testMBClient(bad).get(withPatience(context.Background()), "/artist?query=x")
	if other.Load() != 1 {
		t.Fatalf("a 502 was retried: %d requests, want 1", other.Load())
	}
}

// A lookup a page is waiting on does not queue behind a long pause: it is
// answered "unavailable" at once, without a request.
func TestMBQuickLookupDoesNotWaitOutAPause(t *testing.T) {
	srv, hits, _ := refusingMB(t, "never")
	c := testMBClient(srv)
	c.limiter.Defer(time.Hour)
	start := time.Now()
	if _, err := c.SearchArtist(context.Background(), "Somebody"); err == nil {
		t.Fatal("a lookup went through an hour-long pause")
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("the page lookup waited %v", el)
	}
	if hits.Load() != 0 {
		t.Fatalf("server saw %d requests during the pause, want 0", hits.Load())
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("7"); got != 7*time.Second {
		t.Fatalf(`"7" = %v`, got)
	}
	if got := parseRetryAfter(time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)); got < 25*time.Second || got > 31*time.Second {
		t.Fatalf("HTTP date 30s out = %v", got)
	}
	for _, h := range []string{"", "soon", "-3", "0"} {
		if got := parseRetryAfter(h); got != 0 {
			t.Fatalf("%q = %v, want 0", h, got)
		}
	}
	c := &MBClient{retryBase: 5 * time.Second}
	if got := c.refusalWait(2, 0, time.Minute); got != 20*time.Second {
		t.Fatalf("third wait = %v, want 20s", got)
	}
	if got := c.refusalWait(6, 0, time.Minute); got != time.Minute {
		t.Fatalf("capped wait = %v, want 1m", got)
	}
	if got := c.refusalWait(0, 9*time.Second, time.Minute); got != 9*time.Second {
		t.Fatalf("Retry-After wait = %v, want 9s", got)
	}
}

// An artist MusicBrainz refused — at the name search, or at the lookup of an
// MBID it already has — keeps its prior stamp, so the next automatic run asks
// again instead of parking it (plex, 2026-12-05: 54 of 76 Christmas artists
// parked for a month by one refused evening). A definitive "no match" keeps
// its stamp (TestEnrichArtistsRecheckTTL).
func TestEnrichArtistsRefusalIsNotATry(t *testing.T) {
	for _, mbid := range []string{"", "11111111-1111-1111-1111-111111111111"} {
		t.Run("mbid="+mbid, func(t *testing.T) {
			db := openTestDB(t)
			ctx := context.Background()
			srv, hits, _ := refusingMB(t, "")
			m := &Matcher{db: db, mb: testMBClient(srv)}
			libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
			libID, _ := libRes.LastInsertId()
			res, err := db.Exec(`INSERT INTO music_artists (library_id,name,musicbrainz_id,enrich_checked_at) VALUES (?,'Somebody',?,?)`, libID, mbid, oldStamp)
			if err != nil {
				t.Fatal(err)
			}
			id, _ := res.LastInsertId()

			if err := m.enrichArtists(ctx, 0, libID, false); err != nil {
				t.Fatalf("enrichArtists: %v", err)
			}
			if hits.Load() == 0 {
				t.Fatal("artist was not attempted")
			}
			var stamp string
			_ = db.QueryRow(`SELECT enrich_checked_at FROM music_artists WHERE id=?`, id).Scan(&stamp)
			if stamp != oldStamp {
				t.Fatalf("a refusal parked the artist: enrich_checked_at = %q, want %q", stamp, oldStamp)
			}
			hits.Store(0)
			if err := (&Matcher{db: db, mb: testMBClient(srv)}).enrichArtists(ctx, 0, libID, false); err != nil {
				t.Fatal(err)
			}
			if hits.Load() == 0 {
				t.Fatal("the next non-force run did not ask again")
			}
		})
	}
}

// After mbGiveUpAfter items in a row get no answer, a run stops asking:
// later albums are not requested and keep their stamps for the next run.
func TestMatchAlbumsStopsAfterRepeatedRefusals(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	srv, hits, _ := refusingMB(t, "")
	m := &Matcher{db: db, mb: testMBClient(srv)}
	libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	libID, _ := libRes.LastInsertId()
	arRes, _ := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,'Somebody')`, libID)
	arID, _ := arRes.LastInsertId()
	for _, title := range []string{"One", "Two", "Three", "Four", "Five"} {
		if _, err := db.Exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,match_status,match_checked_at) VALUES (?,?,?,?,2001,'',?)`, libID, arID, arID, title, oldStamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.matchAlbums(ctx, 0, libID, false); err != nil {
		t.Fatalf("matchAlbums: %v", err)
	}
	if want := int64(mbGiveUpAfter * (1 + mbQuickRetries)); hits.Load() != want {
		t.Fatalf("server saw %d requests, want %d (%d albums, then stop)", hits.Load(), want, mbGiveUpAfter)
	}
	var parked int
	_ = db.QueryRow(`SELECT COUNT(*) FROM music_albums WHERE match_checked_at != ?`, oldStamp).Scan(&parked)
	if parked != 0 {
		t.Fatalf("%d albums lost their stamp in a refused run", parked)
	}
}

// One answered item resets the count: refusals that are not in a row never
// stop the run.
func TestEnrichArtistsAnswerResetsTheGiveUpCount(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	srv, _, seen := refusingMB(t, "Refused")
	m := &Matcher{db: db, mb: testMBClient(srv)}
	libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	libID, _ := libRes.LastInsertId()
	for _, n := range []string{"Refused A", "Refused B", "Answered", "Refused C", "Refused D", "Last"} {
		if _, err := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,?)`, libID, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.enrichArtists(ctx, 0, libID, false); err != nil {
		t.Fatal(err)
	}
	asked := false
	for _, q := range seen() {
		if strings.Contains(q, "Last") {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("the run stopped before the last artist; queries: %v", seen())
	}
}

// A cover re-check MusicBrainz refused leaves the album unstamped, so it is
// asked again next run rather than in artRecheckTTL.
func TestRefetchMissingArtRefusalIsNotACheck(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	srv, hits, _ := refusingMB(t, "")
	m := &Matcher{db: db, mb: testMBClient(srv)}
	libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	libID, _ := libRes.LastInsertId()
	arRes, _ := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,'Somebody')`, libID)
	arID, _ := arRes.LastInsertId()
	res, err := db.Exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,match_status,musicbrainz_id,art_checked_at) VALUES (?,?,?,'Album',2001,'matched','22222222-2222-2222-2222-222222222222','')`, libID, arID, arID)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := m.refetchMissingArt(ctx, 0, libID); err != nil {
		t.Fatal(err)
	}
	if hits.Load() == 0 {
		t.Fatal("album was not attempted")
	}
	var stamp string
	_ = db.QueryRow(`SELECT art_checked_at FROM music_albums WHERE id=?`, id).Scan(&stamp)
	if stamp != "" {
		t.Fatalf("a refused cover check stamped art_checked_at = %q", stamp)
	}
}

// Every Matcher shares one MetaBrainz limiter: matchers are built per job and
// per request, and a limiter each let two of them send twice the allowed rate.
func TestMatchersShareOneMetaBrainzLimiter(t *testing.T) {
	a, b := New(nil, t.TempDir(), "", "", ""), New(nil, t.TempDir(), "", "", "")
	if a.mb.limiter != b.mb.limiter || a.mb.limiter != metaBrainzLimiter {
		t.Fatal("two matchers got different MusicBrainz limiters")
	}
	if a.caa.limiter != a.mb.limiter || a.lb.limiter != a.mb.limiter {
		t.Fatal("Cover Art Archive / ListenBrainz left the shared MetaBrainz limiter")
	}
}

// A match run is patient: a refused artist search is asked mbPatientRetries
// more times before the artist is left for the next run.
func TestRunMusicMatchIsPatient(t *testing.T) {
	db := openTestDB(t)
	srv, hits, _ := refusingMB(t, "")
	m := &Matcher{db: db, dataDir: t.TempDir(), mb: testMBClient(srv)}
	libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	libID, _ := libRes.LastInsertId()
	if _, err := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,'Somebody')`, libID); err != nil {
		t.Fatal(err)
	}
	if err := m.RunMusicMatch(context.Background(), 0, libID, false); err != nil {
		t.Fatalf("RunMusicMatch: %v", err)
	}
	if hits.Load() != mbPatientRetries+1 {
		t.Fatalf("server saw %d requests, want %d (one search, patient retries)", hits.Load(), mbPatientRetries+1)
	}
}

// The manual cover re-fetch leaves art_checked_at alone when MusicBrainz
// refused it, like the automatic pass.
func TestRefetchAlbumArtRefusalIsNotACheck(t *testing.T) {
	db := openTestDB(t)
	srv, _, _ := refusingMB(t, "")
	m := &Matcher{db: db, mb: testMBClient(srv)}
	libRes, _ := db.Exec(`INSERT INTO libraries (name,type,root_path) VALUES ('M','music','/m')`)
	libID, _ := libRes.LastInsertId()
	arRes, _ := db.Exec(`INSERT INTO music_artists (library_id,name) VALUES (?,'Somebody')`, libID)
	arID, _ := arRes.LastInsertId()
	res, _ := db.Exec(`INSERT INTO music_albums (library_id,artist_id,album_artist_id,title,year,match_status,musicbrainz_id,art_checked_at) VALUES (?,?,?,'Album',2001,'matched','22222222-2222-2222-2222-222222222222','')`, libID, arID, arID)
	id, _ := res.LastInsertId()
	if err := m.RefetchAlbumArt(context.Background(), id); err == nil {
		t.Fatal("a refused re-fetch reported success")
	}
	var stamp string
	_ = db.QueryRow(`SELECT art_checked_at FROM music_albums WHERE id=?`, id).Scan(&stamp)
	if stamp != "" {
		t.Fatalf("a refused manual re-fetch stamped art_checked_at = %q", stamp)
	}
}

// The server's Retry-After sets the wait when it sends one.
func TestMBRefusalHonoursRetryAfter(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := testMBClient(srv) // retryBase 0: without Retry-After the retry is immediate
	start := time.Now()
	if _, err := c.get(context.Background(), "/artist?query=x"); err != nil {
		t.Fatalf("get: %v", err)
	}
	if el := time.Since(start); el < 900*time.Millisecond {
		t.Fatalf("retried %v after a Retry-After: 1, want >= ~1s", el)
	}
}
