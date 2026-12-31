package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hespera"
	"hespera/internal/config"
	"hespera/internal/match"
)

func testMBID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// similarFixture seeds a library, a seed artist whose similar list names every
// card state, and the rows behind each, and returns the seed artist's id plus
// the local ids by name.
func similarFixture(t *testing.T, db *sql.DB) (seed int64, ids map[string]int64) {
	t.Helper()
	res, err := db.Exec(`INSERT INTO libraries (name, type, root_path) VALUES ('m', 'music', '/m')`)
	if err != nil {
		t.Fatal(err)
	}
	lib, _ := res.LastInsertId()
	res, err = db.Exec(`INSERT INTO libraries (name, type, root_path) VALUES ('xmas', 'music', '/x')`)
	if err != nil {
		t.Fatal(err)
	}
	lib2, _ := res.LastInsertId()
	ids = map[string]int64{}
	addLocalIn := func(lib int64, name, mbid, art string) int64 {
		res, err := db.Exec(`INSERT INTO music_artists (library_id, name, musicbrainz_id, art_path) VALUES (?,?,?,?)`, lib, name, mbid, art)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	addLocal := func(name, mbid, art string) int64 { return addLocalIn(lib, name, mbid, art) }
	ids["local-art"] = addLocal("Local Art", testMBID(1), "/thumbs/a.jpg")
	ids["local-bare"] = addLocal("Local Bare", testMBID(2), "")
	// The same artist in two libraries: the lower id has no picture.
	ids["dup-bare"] = addLocal("Dup", testMBID(3), "")
	ids["dup-art"] = addLocalIn(lib2, "Dup", testMBID(3), "/thumbs/d.jpg")

	ext := func(mbid, img, checked, fetched string) {
		if _, err := db.Exec(`INSERT INTO external_artists (mbid, name, image_url, image_checked_at, fetched_at) VALUES (?,?,?,?,?)`,
			mbid, "x", img, checked, fetched); err != nil {
			t.Fatal(err)
		}
	}
	ext(testMBID(10), "https://img.example/known.jpg", "", "") // picture known
	ext(testMBID(11), "", "2099-01-01 00:00:00", "")           // looked for lately, none
	ext(testMBID(12), "", "2000-01-01 00:00:00", "")           // looked for long ago
	ext(testMBID(13), "", "", "2099-01-01 00:00:00")           // full page fetch lately, none
	// testMBID(14): never seen

	list := []match.SimilarArtist{
		{MBID: testMBID(1), Name: "Local Art"},
		{MBID: testMBID(2), Name: "Local Bare"},
		{MBID: testMBID(3), Name: "Dup"},
		{MBID: testMBID(10), Name: "Known"},
		{MBID: testMBID(11), Name: "Checked"},
		{MBID: testMBID(12), Name: "Stale"},
		{MBID: testMBID(13), Name: "Fetched"},
		{MBID: testMBID(14), Name: "Unseen", Comment: "a band"},
	}
	b, _ := json.Marshal(list)
	res, err = db.Exec(`INSERT INTO music_artists (library_id, name, musicbrainz_id, similar_json, similar_fetched_at) VALUES (?,?,?,?,?)`,
		lib, "Seed", testMBID(99), string(b), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	seed, _ = res.LastInsertId()
	return seed, ids
}

func TestSimilarCardsCarryPictures(t *testing.T) {
	h, db := newTestHandler(t)
	seed, ids := similarFixture(t, db)
	var js string
	if err := db.QueryRow(`SELECT similar_json FROM music_artists WHERE id=?`, seed).Scan(&js); err != nil {
		t.Fatal(err)
	}
	cards, todo := h.loadArtistSimilarCards(context.Background(), js)
	by := map[string]similarArtistCard{}
	for _, c := range cards {
		by[c.Name] = c
	}
	if got, want := by["Local Art"].ArtURL, fmt.Sprintf("/art/artist/%d", ids["local-art"]); got != want {
		t.Errorf("in-library card with a picture: ArtURL %q, want %q", got, want)
	}
	if c := by["Local Bare"]; c.ArtURL != "" || c.ImageURL != "" || !c.InCatalog {
		t.Errorf("in-library card without a picture: %+v, want in catalog and no picture", c)
	}
	if c := by["Dup"]; c.LocalID != ids["dup-art"] || c.ArtURL == "" {
		t.Errorf("artist on two rows: card %+v, want the row with a picture (%d)", c, ids["dup-art"])
	}
	if got := by["Known"].ImageURL; got != "https://img.example/known.jpg" {
		t.Errorf("outside card with a known picture: ImageURL %q", got)
	}
	var names []string
	for _, c := range todo {
		names = append(names, c.Name)
	}
	if got, want := strings.Join(names, ","), "Stale,Unseen"; got != want {
		t.Errorf("pictures to look for = %q, want %q", got, want)
	}
}

func TestSimilarImageTodoIsCapped(t *testing.T) {
	h, _ := newTestHandler(t)
	var list []match.SimilarArtist
	for i := 0; i < similarImageBatch+5; i++ {
		list = append(list, match.SimilarArtist{MBID: testMBID(100 + i), Name: fmt.Sprint(i)})
	}
	b, _ := json.Marshal(list)
	cards, todo := h.loadArtistSimilarCards(context.Background(), string(b))
	if len(cards) != len(list) || len(todo) != similarImageBatch {
		t.Fatalf("cards %d todo %d, want %d and %d", len(cards), len(todo), len(list), similarImageBatch)
	}
}

// The artist page shows each card's picture: its own for an artist in the
// library, a no-referrer hotlink for one outside it, the placeholder otherwise.
func TestArtistPageRendersSimilarPictures(t *testing.T) {
	db := openTestDB(t)
	dir := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	<-h.displayBootDone
	h.artistImage = func(context.Context, *match.Matcher, string) (string, error) { return "", nil }
	seed, ids := similarFixture(t, db)
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/music/artist/%d", seed), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	sec := body[strings.Index(body, "Similar Artists"):]
	for _, want := range []string{
		fmt.Sprintf(`<img src="/art/artist/%d" alt="Local Art"`, ids["local-art"]),
		fmt.Sprintf(`<img src="/art/artist/%d" alt="Dup"`, ids["dup-art"]),
		`<img src="https://img.example/known.jpg" alt="Known" loading="lazy" referrerpolicy="no-referrer" />`,
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("similar section lacks %s", want)
		}
	}
	if n := strings.Count(sec, `class="album-art-ph"`); n != 5 {
		t.Errorf("%d placeholders, want 5 (Local Bare, Checked, Stale, Fetched, Unseen)", n)
	}
}

// Opening the page starts one background lookup for the cards still without a
// picture, and the next view shows what it found.
func TestArtistPageLooksUpMissingPictures(t *testing.T) {
	h, db := newTestHandler(t)
	seed, _ := similarFixture(t, db)
	var mu sync.Mutex
	var asked []string
	h.artistImage = func(_ context.Context, _ *match.Matcher, mbid string) (string, error) {
		mu.Lock()
		asked = append(asked, mbid)
		mu.Unlock()
		return "https://img.example/" + mbid + ".jpg", nil
	}
	rec := httptest.NewRecorder()
	h.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/music/artist/%d", seed), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var status string
		err := db.QueryRow(`SELECT status FROM scan_jobs WHERE job_type='similar_artist_images'`).Scan(&status)
		if err == nil && status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("image job not done: status %q err %v", status, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := strings.Join(asked, ",")
	mu.Unlock()
	if want := testMBID(12) + "," + testMBID(14); got != want {
		t.Fatalf("looked up %s, want %s", got, want)
	}
	var img, name, comment, fetched string
	if err := db.QueryRow(`SELECT image_url, name, comment, fetched_at FROM external_artists WHERE mbid=?`, testMBID(14)).Scan(&img, &name, &comment, &fetched); err != nil {
		t.Fatal(err)
	}
	if img == "" || name != "Unseen" || comment != "a band" || fetched != "" {
		t.Fatalf("new row = %q %q %q fetched %q, want a picture, the card's name and comment, no page fetch", img, name, comment, fetched)
	}
}

// What the job records: a picture, or an empty look; an earlier picture is kept;
// a MusicBrainz refusal stops it with nothing recorded for the rest; another
// failure skips just that artist.
func TestFetchSimilarArtistImagesRecords(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO external_artists (mbid, name, image_url) VALUES (?, 'Had', 'https://img.example/old.jpg')`, testMBID(3)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO external_artists (mbid, name) VALUES (?, '')`, testMBID(5)); err != nil {
		t.Fatal(err)
	}
	answers := map[string]error{testMBID(4): errors.New("wikidata down"), testMBID(6): fmt.Errorf("lookup: %w", match.ErrMBUnavailable)}
	pics := map[string]string{testMBID(1): "https://img.example/1.jpg"}
	var asked []string
	resolve := func(_ context.Context, mbid string) (string, error) {
		asked = append(asked, mbid)
		return pics[mbid], answers[mbid]
	}
	var todo []similarArtistCard
	for i := 1; i <= 7; i++ {
		todo = append(todo, similarArtistCard{MBID: testMBID(i), Name: fmt.Sprint("n", i)})
	}
	if err := h.fetchSimilarArtistImages(ctx, resolve, todo); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 6 {
		t.Fatalf("asked %d artists, want 6 (stops at the refusal, the 7th never asked)", len(asked))
	}
	row := func(n int) (img, checked string, ok bool) {
		err := db.QueryRow(`SELECT image_url, image_checked_at FROM external_artists WHERE mbid=?`, testMBID(n)).Scan(&img, &checked)
		return img, checked, err == nil
	}
	if img, checked, _ := row(1); img != pics[testMBID(1)] || checked == "" {
		t.Errorf("found: %q checked %q", img, checked)
	}
	if img, checked, ok := row(2); !ok || img != "" || checked == "" {
		t.Errorf("none anywhere: ok %v %q checked %q, want a stamped empty row", ok, img, checked)
	}
	if img, checked, _ := row(3); img != "https://img.example/old.jpg" || checked == "" {
		t.Errorf("earlier picture: %q checked %q, want it kept", img, checked)
	}
	var name, fetched string
	if err := db.QueryRow(`SELECT name, fetched_at FROM external_artists WHERE mbid=?`, testMBID(3)).Scan(&name, &fetched); err != nil || name != "Had" || fetched != "" {
		t.Errorf("earlier row: name %q fetched %q (%v), want its own name kept and no page-fetch stamp", name, fetched, err)
	}
	if err := db.QueryRow(`SELECT name FROM external_artists WHERE mbid=?`, testMBID(5)).Scan(&name); err != nil || name != "n5" {
		t.Errorf("nameless earlier row: name %q (%v), want the card's name", name, err)
	}
	if _, _, ok := row(4); ok {
		t.Errorf("a failed source was recorded as a look")
	}
	if _, checked, ok := row(5); !ok || checked == "" {
		t.Errorf("the artist after a failed source was not recorded")
	}
	for _, n := range []int{6, 7} {
		if _, _, ok := row(n); ok {
			t.Errorf("artist %d recorded after MusicBrainz refused", n)
		}
	}
}

// The artist's own page, fetched after the image job found a picture but
// finding none itself, keeps the picture.
func TestStoreExternalArtistKeepsAFoundPicture(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO external_artists (mbid, name, image_url, image_checked_at) VALUES (?, 'A', 'https://img.example/a.jpg', '2026-01-01 00:00:00')`, testMBID(1)); err != nil {
		t.Fatal(err)
	}
	if err := h.storeExternalArtist(ctx, testMBID(1), &match.ExternalArtistMeta{Name: "A", Bio: "bio"}); err != nil {
		t.Fatal(err)
	}
	if err := h.storeExternalArtist(ctx, testMBID(2), &match.ExternalArtistMeta{Name: "B", ImageURL: "https://img.example/b.jpg"}); err != nil {
		t.Fatal(err)
	}
	for mbid, want := range map[string]string{testMBID(1): "https://img.example/a.jpg", testMBID(2): "https://img.example/b.jpg"} {
		var img, fetched string
		if err := db.QueryRow(`SELECT image_url, fetched_at FROM external_artists WHERE mbid=?`, mbid).Scan(&img, &fetched); err != nil {
			t.Fatal(err)
		}
		if img != want || fetched == "" {
			t.Errorf("%s: image %q fetched %q, want %q and a fetch stamp", mbid, img, fetched, want)
		}
	}
}

// A fanart.tv card offers the 200px picture next to the full one, each under
// its own width, and lets the browser pick by the card's width; any other
// source has the one picture it was found with.
func TestSimilarCardOffersTheSmallPicture(t *testing.T) {
	db := openTestDB(t)
	dir := t.TempDir()
	h, err := New(Deps{Cfg: config.Config{DataDir: dir, MediaRoot: dir}, DB: db, AssetsFS: hespera.WebFS()})
	if err != nil {
		t.Fatal(err)
	}
	<-h.displayBootDone
	h.artistImage = func(context.Context, *match.Matcher, string) (string, error) { return "", nil }
	seed, _ := similarFixture(t, db)
	const full = "https://assets.fanart.tv/fanart/kiss-50eaa6bfb6057.jpg"
	page := func() string {
		rec := httptest.NewRecorder()
		h.Router().ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/music/artist/%d", seed), nil))
		return rec.Body.String()
	}
	if b := page(); !strings.Contains(b, `src="https://img.example/known.jpg"`) || strings.Contains(b, "srcset") {
		t.Error("a picture from elsewhere: want its own URL and no srcset")
	}
	if _, err := db.Exec(`UPDATE external_artists SET image_url=? WHERE mbid=?`, full, testMBID(10)); err != nil {
		t.Fatal(err)
	}
	want := `srcset="https://assets.fanart.tv/preview/kiss-50eaa6bfb6057.jpg 200w, ` + full + ` 1000w" sizes="auto, 160px" src="` + full + `"`
	if b := page(); !strings.Contains(b, want) {
		i := strings.Index(b, "fanart.tv")
		t.Errorf("fanart card: want %s, got …%s", want, b[max(0, i-60):min(len(b), i+300)])
	}
}
