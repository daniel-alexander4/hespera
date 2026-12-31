package match

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera/internal/ratelimit"
)

func TestArtistNameForms(t *testing.T) {
	for name, want := range map[string][]string{
		"Lee, Brenda":             {"Brenda Lee"},
		"Ventures, The":           {"The Ventures", "Ventures"},
		"The Carpenters":          {"Carpenters"},
		"the Boston Pops":         {"Boston Pops"},
		"Brenda Lee":              nil,
		"Therapy?":                nil,
		"The ":                    nil,
		"Lee,":                    nil,
		"Earth, Wind & Fire":      nil,
		"Blood, Sweat and Tears":  nil,
		"Peter, Paul, Mary":       nil,
		"Dre, Snoop feat. Nobody": nil,
	} {
		if got := artistNameForms(name); !reflect.DeepEqual(got, want) {
			t.Errorf("artistNameForms(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestStripDiscMarker(t *testing.T) {
	for title, want := range map[string]string{
		"Foo [Disc 1]":               "Foo",
		"Here & Now (CD 2)":          "Here & Now",
		"Foo - Disc 2 of 2":          "Foo",
		"Foo (Disc 1/2)":             "Foo",
		"Club Mix CD1 [Cool Down]":   "Club Mix",
		"Foo (Disc 2: The Remixes)":  "Foo",
		"Foo, Disk Two":              "Foo",
		"Foo cd1":                    "Foo",
		"Disc 1":                     "Disc 1",
		"[Disc 1]":                   "[Disc 1]",
		"CD1 [Cool Down]":            "CD1 [Cool Down]",
		"Greatest Hits, Vol. 2":      "Greatest Hits, Vol. 2",
		"Disco 2000":                 "Disco 2000",
		"ABCD 2":                     "ABCD 2",
		"Disc 1 Favourites":          "Disc 1 Favourites",
		"Greatest Hits":              "Greatest Hits",
		"Are You Experienced?":       "Are You Experienced?",
		"Foo (Acoustic) [Bonus CD 1": "Foo (Acoustic) [Bonus",
	} {
		if got := StripDiscMarker(title); got != want {
			t.Errorf("StripDiscMarker(%q) = %q, want %q", title, got, want)
		}
	}
	for _, title := range []string{"Foo (Remastered) [Disc 1]", "Foo [Disc 1] (Remastered)", "Foo (Live 1985) (CD 2)", "Foo (CD 2) (Live 1985)"} {
		if got := albumSearchTitle(title); got != "Foo" {
			t.Errorf("albumSearchTitle(%q) = %q, want Foo", title, got)
		}
	}
	// The duplicate finder must keep two discs apart.
	if NormalizeForDedup("Foo [Disc 1]") == NormalizeForDedup("Foo [Disc 2]") {
		t.Error("two discs normalize to one dedup key")
	}
}

// mbNamed is one artist nameMB knows, with the album it has.
type mbNamed struct{ id, name, album string }

// nameMB answers an artist or release-group search the way MusicBrainz's phrase
// search does: an artist is found only when its name contains the phrase. It
// records the artist phrases asked for.
func nameMB(t *testing.T, known ...mbNamed) (*MBClient, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := strings.ReplaceAll(r.URL.Query().Get("query"), `\`, "")
		_, phrase, _ := strings.Cut(q, `artist:"`)
		phrase = strings.TrimSuffix(phrase, `"`)
		mu.Lock()
		asked = append(asked, r.URL.Path+":"+phrase)
		mu.Unlock()
		artists, rgs := []map[string]any{}, []map[string]any{}
		for _, a := range known {
			if !strings.Contains(strings.ToLower(a.name), strings.ToLower(phrase)) {
				continue
			}
			artists = append(artists, map[string]any{"id": a.id, "name": a.name, "score": 100})
			if a.album != "" && strings.Contains(q, `releasegroup:"`+a.album+`"`) {
				rgs = append(rgs, map[string]any{"id": "rg-" + a.id, "title": a.album, "primary-type": "Album", "score": 100,
					"artist-credit": []map[string]any{{"name": a.name, "artist": map[string]any{"id": a.id, "name": a.name}}}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"artists": artists, "release-groups": rgs})
	}))
	t.Cleanup(srv.Close)
	return testMBClient(srv), func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), asked...) }
}

func TestSearchArtistTriesOtherForms(t *testing.T) {
	known := []mbNamed{
		{id: "lee", name: "Brenda Lee"}, {id: "ventures", name: "The Ventures"},
		{id: "carpenters", name: "Carpenters"}, {id: "ewf", name: "Earth, Wind & Fire"},
		{id: "moments", name: "Momenta"},
	}
	for _, tc := range []struct {
		name, want string
		requests   int
	}{
		{"Brenda Lee", "lee", 1},
		{"Earth, Wind & Fire", "ewf", 1},
		{"Lee, Brenda", "lee", 2},
		{"Ventures, The", "ventures", 2},
		{"The Carpenters", "carpenters", 2},
		// "Moment" turns up Momenta, close enough for a name as tagged but not
		// for one Hespera made up.
		{"The Moment", "", 2},
		{"Nobody", "", 1},
	} {
		c, asked := nameMB(t, known...)
		got, err := c.SearchArtist(context.Background(), tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want || len(asked()) != tc.requests {
			t.Errorf("SearchArtist(%q) = %q in %d requests %q, want %q in %d", tc.name, got, len(asked()), asked(), tc.want, tc.requests)
		}
	}
}

// The manual picker offers the other forms' artists too, each once.
func TestSearchArtistCandidatesIncludesOtherForms(t *testing.T) {
	c, _ := nameMB(t, mbNamed{id: "tribute", name: "The Carpenters Tribute"}, mbNamed{id: "real", name: "Carpenters"})
	got, err := c.SearchArtistCandidates(context.Background(), "The Carpenters")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range got {
		ids = append(ids, a.MBID)
	}
	if strings.Join(ids, ",") != "tribute,real" {
		t.Fatalf("candidates = %q, want the tribute and the real one, once each", ids)
	}
}

// An album is found under its artist's other written form, on the same score.
func TestMatchAlbumTriesOtherArtistForms(t *testing.T) {
	for _, tc := range []struct{ artist, title, wantStatus string }{
		{"Lee, Brenda", "Rockin", "matched"},
		{"Lee, Brenda", "Something Else", "unmatched"},
		{"Lee, Bruce", "Rockin", "unmatched"},
	} {
		db := openTestDB(t)
		mb, _ := nameMB(t, mbNamed{id: "lee", name: "Brenda Lee", album: "Rockin"})
		m := &Matcher{db: db, mb: mb, caa: noArt(t)}
		libID, arID := seedLibArtist(t, db, tc.artist)
		id := seedAlbumRow(t, db, libID, arID, tc.title, 0, "", "", "")
		if err := m.matchAlbum(context.Background(), id, tc.title, tc.artist, 0); err != nil {
			t.Fatal(err)
		}
		var status string
		_ = db.QueryRow(`SELECT match_status FROM music_albums WHERE id=?`, id).Scan(&status)
		if status != tc.wantStatus {
			t.Errorf("%s / %s = %q, want %q", tc.artist, tc.title, status, tc.wantStatus)
		}
	}
}

// noArt is a Cover Art Archive with nothing in it.
func noArt(t *testing.T) *CAAClient {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	return &CAAClient{client: srv.Client(), baseURL: srv.URL, thumbDir: t.TempDir(), limiter: ratelimit.New(0)}
}

// Both discs of a set match its one release group and keep their own titles; a
// second plain copy matches too, keeping its title when the canonical one is
// taken.
func TestMatchAlbumsDiscsAndTakenTitles(t *testing.T) {
	db := openTestDB(t)
	mb, _ := nameMB(t, mbNamed{id: "x", name: "Somebody", album: "Here & Now"})
	m := &Matcher{db: db, mb: mb, caa: noArt(t)}
	libID, arID := seedLibArtist(t, db, "Somebody")
	titles := []string{"Here & Now [Disc 1]", "Here & Now (CD 2)", "here & now", "HERE & NOW"}
	var ids []int64
	for _, title := range titles {
		ids = append(ids, seedAlbumRow(t, db, libID, arID, title, 2001, "", "", ""))
	}
	otherYear := seedAlbumRow(t, db, libID, arID, "Here & now", 2009, "", "", "")
	// The fake finds a release group by its exact title.
	for _, id := range append(append([]int64(nil), ids...), otherYear) {
		if err := m.matchAlbum(context.Background(), id, "Here & Now"+discOf(t, db.QueryRow(`SELECT title FROM music_albums WHERE id=?`, id)), "Somebody", 2001); err != nil {
			t.Fatalf("album %d: %v", id, err)
		}
	}
	for i, want := range []string{"Here & Now [Disc 1]", "Here & Now (CD 2)", "Here & Now", "HERE & NOW"} {
		var title, status, rg string
		_ = db.QueryRow(`SELECT title, match_status, musicbrainz_id FROM music_albums WHERE id=?`, ids[i]).Scan(&title, &status, &rg)
		if title != want || status != "matched" || rg != "rg-x" {
			t.Errorf("album %q → title %q, %s, %q; want %q, matched, rg-x", titles[i], title, status, rg, want)
		}
	}
	var title string
	_ = db.QueryRow(`SELECT title FROM music_albums WHERE id=?`, otherYear).Scan(&title)
	if title != "Here & Now" {
		t.Errorf("another year's album kept %q; the canonical title was free for it", title)
	}
}

// discOf is the disc marker of the title in row, "" when it has none.
func discOf(t *testing.T, row interface{ Scan(...any) error }) string {
	t.Helper()
	var title string
	if err := row.Scan(&title); err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(title, StripDiscMarker(title))
}

// Looking for a missing cover searches a kept disc title by the set's title.
func TestArtRefetchSearchesWithoutDiscMarker(t *testing.T) {
	for _, bulk := range []bool{true, false} {
		db := openTestDB(t)
		srv, _, seen := refusingMB(t, "never")
		m := &Matcher{db: db, mb: testMBClient(srv), caa: noArt(t)}
		libID, arID := seedLibArtist(t, db, "Somebody")
		id := seedAlbumRow(t, db, libID, arID, "Foo [Disc 1]", 0, "matched", "rg", "")
		var err error
		if bulk {
			err = m.refetchMissingArt(context.Background(), 0, libID)
		} else {
			err = m.RefetchAlbumArt(context.Background(), id)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := seen(); len(got) == 0 || !strings.Contains(got[0], `releasegroup:"Foo"`) {
			t.Fatalf("bulk=%v: searched %q, want the title without its disc", bulk, got)
		}
	}
}

// Retry-After is taken at its word once; refused again, the wait doubles from
// retryBase, up to the limit.
func TestRefusalWaitBacksOffPastRetryAfter(t *testing.T) {
	c := &MBClient{retryBase: 5 * time.Second}
	for _, tc := range []struct {
		attempt          int
		retryAfter, want time.Duration
	}{
		{0, time.Second, time.Second},
		{0, 0, 5 * time.Second},
		{1, time.Second, 10 * time.Second},
		{2, time.Second, 20 * time.Second},
		{2, 25 * time.Second, 25 * time.Second},
		{3, time.Second, 30 * time.Second},
		{0, time.Hour, 30 * time.Second},
	} {
		if got := c.refusalWait(tc.attempt, tc.retryAfter, 30*time.Second); got != tc.want {
			t.Errorf("refusalWait(%d, %v) = %v, want %v", tc.attempt, tc.retryAfter, got, tc.want)
		}
	}
}
