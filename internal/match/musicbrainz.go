package match

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hespera/internal/ratelimit"
)

const (
	mbBaseURL = "https://musicbrainz.org/ws/2"
	// mbUserAgent is what every service in this package is sent. MusicBrainz
	// asks an app to name itself and give a way to reach its author, in this
	// form; the project page is that contact (Dan, 2026-12-31).
	mbUserAgent = "hespera/1.0 ( https://github.com/daniel-alexander4/hespera )"
)

// MBClient queries the MusicBrainz API with a shared 1 req/sec rate limiter.
type MBClient struct {
	client  *http.Client
	baseURL string
	limiter *ratelimit.Limiter
	// retryBase and retryMax shape the wait after a refusal (503/429): the
	// server's Retry-After when it sends one, else retryBase; from the second
	// refusal on, at least retryBase doubling per attempt; never past retryMax. Zero (the test literals) retries at once.
	retryBase, retryMax time.Duration
	// wikiClient is used by enrichment functions for Wikipedia/Wikidata/Commons.
	// If nil, enrichment functions create their own ad-hoc clients.
	wikiClient      *http.Client
	wikiBaseURL     string // e.g. "https://en.wikipedia.org"
	wikidataBaseURL string // e.g. "https://www.wikidata.org"
	commonsBaseURL  string // e.g. "https://commons.wikimedia.org"
}

// ErrMBUnavailable marks a MusicBrainz failure that says nothing about the
// thing being looked up: rate limited (429/503), any other 5xx, or a transport
// error. Callers that stamp an attempt (the album match TTL) must not count
// one of these as "tried, no match" — a retry on the next run can succeed.
var ErrMBUnavailable = errors.New("musicbrainz unavailable")

func NewMBClient(limiter *ratelimit.Limiter) *MBClient {
	return &MBClient{
		client:    &http.Client{Timeout: 15 * time.Second},
		baseURL:   mbBaseURL,
		limiter:   limiter,
		retryBase: 5 * time.Second,
		retryMax:  2 * time.Minute,
	}
}

// mbInterval is the gap between MusicBrainz-family requests: a little over
// the published 1 request a second, so clock jitter and the odd request from
// another matcher never average over it.
const mbInterval = 1100 * time.Millisecond

// metaBrainzLimiter is the ONE limiter every Matcher's MusicBrainz, Cover Art
// Archive and ListenBrainz clients share. Matchers are built per job and per
// request, and each used to make its own, so a match job running beside a
// lazy similar-artists fetch sent twice the allowed rate from one address.
var metaBrainzLimiter = ratelimit.New(mbInterval)

// A refused request is retried a few times before it reports ErrMBUnavailable.
// A match job (RunMusicMatch marks its context patient) can wait out a long
// refusal; a lookup a page is waiting on retries once, briefly.
const (
	mbPatientRetries = 4
	mbQuickRetries   = 1
	mbQuickMaxWait   = 3 * time.Second
	// mbQuickTurnWait is the longest a lookup a page is waiting on queues for
	// its turn on the shared limiter.
	mbQuickTurnWait = 10 * time.Second
)

type patientKey struct{}

// withPatience marks ctx as a background match run, which may wait out a long
// MusicBrainz refusal instead of giving up on the item.
func withPatience(ctx context.Context) context.Context {
	return context.WithValue(ctx, patientKey{}, true)
}

func isPatient(ctx context.Context) bool {
	v, _ := ctx.Value(patientKey{}).(bool)
	return v
}

// refusalWait is how long to hold off after the attempt-th refusal (0-based).
// The first wait takes the server's Retry-After at its word. MusicBrainz sends
// "1" however long it goes on refusing, so once a request made after that wait
// is refused too, the doubling wait is the floor.
func (c *MBClient) refusalWait(attempt int, retryAfter time.Duration, maxWait time.Duration) time.Duration {
	w := retryAfter
	if backoff := c.retryBase << attempt; w <= 0 || attempt > 0 {
		w = max(w, backoff)
	}
	if w > maxWait {
		w = maxWait
	}
	return w
}

// parseRetryAfter reads a Retry-After header: delay seconds or an HTTP date.
func parseRetryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if n, err := strconv.Atoi(h); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return time.Until(t)
	}
	return 0
}

func (c *MBClient) throttle(ctx context.Context) {
	// The Wait error is ignored on purpose: throttling is a side effect, and a
	// canceled ctx fails the request itself on the very next line.
	_ = c.limiter.Wait(ctx)
}

// get fetches one MusicBrainz path. A refusal (503/429) holds every request
// sharing the limiter for the wait (MusicBrainz counts refused requests too,
// so asking again at the same pace keeps an address over the limit for good:
// plex saw 2,208 refusals in a row at one a second on 2026-12-21), then tries
// again, up to the context's retry allowance.
func (c *MBClient) get(ctx context.Context, path string) ([]byte, error) {
	retries, maxWait := mbQuickRetries, mbQuickMaxWait
	if isPatient(ctx) {
		retries, maxWait = mbPatientRetries, c.retryMax
	}
	for attempt := 0; ; attempt++ {
		body, retryAfter, err := c.getOnce(ctx, path)
		if retryAfter < 0 || attempt >= retries || ctx.Err() != nil {
			return body, err
		}
		wait := c.refusalWait(attempt, retryAfter, maxWait)
		c.limiter.Defer(wait)
		slog.Info("musicbrainz refused, waiting", "path_kind", strings.SplitN(path, "?", 2)[0], "wait", wait.String(), "attempt", attempt+1)
	}
}

// getOnce makes one request. retryAfter is negative unless MusicBrainz refused
// it (503/429), in which case it is the server's Retry-After (0 when absent).
func (c *MBClient) getOnce(ctx context.Context, path string) (body []byte, retryAfter time.Duration, err error) {
	if isPatient(ctx) {
		c.throttle(ctx)
	} else if !c.limiter.WaitAtMost(ctx, mbQuickTurnWait) {
		// A page is waiting and MusicBrainz is paused (a refusal) or busy with
		// a match job's queue: answer "unavailable" now rather than hold it.
		return nil, -1, fmt.Errorf("%w: paused, try again shortly", ErrMBUnavailable)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, -1, err
	}
	req.Header.Set("User-Agent", mbUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, -1, fmt.Errorf("%w: %w", ErrMBUnavailable, err)
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, -1, fmt.Errorf("%w: %w", ErrMBUnavailable, err)
	}
	if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests {
		return nil, parseRetryAfter(resp.Header.Get("Retry-After")), fmt.Errorf("%w: rate limited (HTTP %d)", ErrMBUnavailable, resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, -1, fmt.Errorf("%w: HTTP %d", ErrMBUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, -1, fmt.Errorf("musicbrainz HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return body, -1, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// --- JSON response types ---

type mbReleaseGroupSearchResult struct {
	ReleaseGroups []MBReleaseGroup `json:"release-groups"`
}

type MBReleaseGroup struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	PrimaryType    string          `json:"primary-type"`
	SecondaryTypes []string        `json:"secondary-types"`
	Score          int             `json:"score"`
	FirstRelease   string          `json:"first-release-date"`
	ArtistCredit   []mbArtistEntry `json:"artist-credit"`
	Releases       []mbRelease     `json:"releases"`
}

type mbReleaseSearchResult struct {
	Releases []MBRelease `json:"releases"`
}

type MBRelease struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Score        int             `json:"score"`
	Date         string          `json:"date"`
	ReleaseGroup *mbReleaseRef   `json:"release-group"`
	ArtistCredit []mbArtistEntry `json:"artist-credit"`
}

type mbReleaseRef struct {
	ID          string `json:"id"`
	PrimaryType string `json:"primary-type"`
}

type mbRelease struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type mbArtistEntry struct {
	Name   string   `json:"name"`
	Artist mbArtist `json:"artist"`
}

type mbArtist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// --- Artist lookup ---

type MBArtistFull struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Relations []mbRelation `json:"relations"`
}

type mbRelation struct {
	Type string   `json:"type"`
	URL  mbRelURL `json:"url"`
}

type mbRelURL struct {
	Resource string `json:"resource"`
}

// Candidate is a unified match candidate from any search strategy.
type Candidate struct {
	ReleaseGroupID string
	ReleaseID      string
	Title          string
	ArtistName     string
	ArtistMBID     string
	PrimaryType    string
	SecondaryTypes []string
	Year           int
	// FirstReleaseYear is the release group's first-release year, 0 when the
	// search didn't say. A release search only gives the year of the edition it
	// found (Year), which may be a reissue.
	FirstReleaseYear int
	MBScore          int
	// Aliases holds the release-group's alternate titles (e.g. a US/UK retitle).
	// Empty unless populated by a LookupReleaseGroupAliases enrichment pass;
	// search responses do not include aliases. Scoring credits the best title
	// match across Title and Aliases so an album filed under one title (MB
	// "Killing Machine") still matches local files tagged with its alias
	// ("Hell Bent for Leather").
	Aliases []string
}

// SearchReleaseGroups runs the three-strategy cascade and returns candidates.
func (c *MBClient) SearchReleaseGroups(ctx context.Context, artist, album string) ([]Candidate, error) {
	// Strategy A: strict release-group search.
	candidates, err := c.strategyA(ctx, artist, album)
	if err != nil {
		return nil, err
	}
	if len(candidates) > 0 {
		return candidates, nil
	}

	// Strategy B: loose release search.
	candidates, err = c.strategyB(ctx, artist, album)
	if err != nil {
		return nil, err
	}
	if len(candidates) > 0 {
		return candidates, nil
	}

	// Strategy C: artist fallback, client-side title filter.
	return c.strategyC(ctx, artist, album)
}

func (c *MBClient) strategyA(ctx context.Context, artist, album string) ([]Candidate, error) {
	// Match on the release-group title OR an alias: an album retitled between
	// regions (e.g. UK "Killing Machine" / US "Hell Bent for Leather") is filed
	// under one title with the other as an alias, so a title-only query would
	// never surface it. The alias array isn't returned by search — enrichAliases
	// fetches it later for scoring — but the alias: clause makes the RG a
	// candidate in the first place.
	q := fmt.Sprintf(`(releasegroup:"%s" OR alias:"%s") AND artist:"%s"`, mbEscape(album), mbEscape(album), mbEscape(artist))
	// limit=25 (not 5): the canonical studio release-group is often crowded out
	// of the top results by compilations/EPs/singles of the same title, leaving
	// the scorer unable to reach it. A wider set lets the scorer pick the album.
	path := fmt.Sprintf("/release-group?query=%s&limit=25&fmt=json", url.QueryEscape(q))

	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var result mbReleaseGroupSearchResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse release-group search: %w", err)
	}

	var out []Candidate
	for _, rg := range result.ReleaseGroups {
		out = append(out, rgToCandidate(rg))
	}
	return out, nil
}

func (c *MBClient) strategyB(ctx context.Context, artist, album string) ([]Candidate, error) {
	q := fmt.Sprintf(`release:"%s" AND artist:"%s"`, mbEscape(album), mbEscape(artist))
	path := fmt.Sprintf("/release?query=%s&limit=10&fmt=json", url.QueryEscape(q))

	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var result mbReleaseSearchResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse release search: %w", err)
	}

	var out []Candidate
	for _, rel := range result.Releases {
		out = append(out, releaseToCandidate(rel))
	}
	return out, nil
}

func (c *MBClient) strategyC(ctx context.Context, artist, album string) ([]Candidate, error) {
	q := fmt.Sprintf(`artist:"%s"`, mbEscape(artist))
	path := fmt.Sprintf("/release-group?query=%s&limit=25&fmt=json", url.QueryEscape(q))

	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var result mbReleaseGroupSearchResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse release-group (artist) search: %w", err)
	}

	var out []Candidate
	for _, rg := range result.ReleaseGroups {
		if NormalizedSimilarity(rg.Title, album) >= 0.5 {
			out = append(out, rgToCandidate(rg))
		}
	}
	return out, nil
}

// SearchArtist searches MusicBrainz for an artist by name and returns the best
// match MBID, "" when none is close enough. A name the search misses is tried
// again in its other written forms (artistNameForms), where only an artist of
// exactly that name is taken: the form is already a guess.
func (c *MBClient) SearchArtist(ctx context.Context, name string) (string, error) {
	mbid, err := c.searchArtistAs(ctx, name, 0.7)
	if err != nil || mbid != "" {
		return mbid, err
	}
	for _, form := range artistNameForms(name) {
		if mbid, err = c.searchArtistAs(ctx, form, 1); err != nil || mbid != "" {
			return mbid, err
		}
	}
	return "", nil
}

// artistNameForms returns the other ways an artist tagged name may be listed
// at MusicBrainz, likeliest first: a sort name turned round ("Lee, Brenda",
// "Ventures, The"), then the name without a leading "The" ("The Carpenters" is
// listed as "Carpenters"). A name with more than one comma, or an "and" in it
// ("Earth, Wind & Fire"), is a list and is not turned round.
func artistNameForms(name string) []string {
	name = strings.TrimSpace(name)
	var forms []string
	last, first, ok := strings.Cut(name, ",")
	last, first = strings.TrimSpace(last), strings.TrimSpace(first)
	if ok && last != "" && first != "" && !strings.Contains(first, ",") && !reNameList.MatchString(name) {
		name = first + " " + last
		forms = append(forms, name)
	}
	if len(name) > 4 && strings.EqualFold(name[:4], "the ") {
		forms = append(forms, strings.TrimSpace(name[4:]))
	}
	return forms
}

// reNameList matches the joining words of a list of names.
var reNameList = regexp.MustCompile(`(?i)[&+/;]|\b(?:and|feat|ft|featuring|with|vs)\b`)

// searchArtistAs is one name search. The top result is taken when MusicBrainz
// scores it well and its name is at least minSim like the one asked for.
func (c *MBClient) searchArtistAs(ctx context.Context, name string, minSim float64) (string, error) {
	q := fmt.Sprintf(`artist:"%s"`, mbEscape(name))
	path := fmt.Sprintf("/artist?query=%s&limit=5&fmt=json", url.QueryEscape(q))

	body, err := c.get(ctx, path)
	if err != nil {
		return "", err
	}

	var result struct {
		Artists []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Score int    `json:"score"`
		} `json:"artists"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("parse artist search: %w", err)
	}

	if len(result.Artists) == 0 {
		return "", nil
	}

	// Take the top result only if it scores well and name is close.
	best := result.Artists[0]
	if best.Score < 80 {
		return "", nil
	}
	if NormalizedSimilarity(best.Name, name) < minSim {
		return "", nil
	}
	return best.ID, nil
}

// ArtistCandidate is a MusicBrainz artist search result, carrying the fields a
// human needs to disambiguate same-named artists (disambiguation comment, type,
// country, life span). Used by the manual artist-disambiguation control.
type ArtistCandidate struct {
	MBID           string
	Name           string
	Disambiguation string
	Type           string // Person / Group / ...
	Country        string
	BeginDate      string
	EndDate        string
	Score          int
}

// SearchArtistCandidates returns up to 10 MusicBrainz artist candidates for a
// name, ordered by MB relevance. Unlike SearchArtist (which blindly takes the
// top result), this surfaces the full set so a user can pick the correct one
// when several artists share a name. The name's other written forms are asked
// for too, best scores first across them all; a form that gets no answer costs
// only its own results.
func (c *MBClient) SearchArtistCandidates(ctx context.Context, name string) ([]ArtistCandidate, error) {
	out, err := c.artistCandidatesAs(ctx, name)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(out))
	for _, a := range out {
		seen[a.MBID] = true
	}
	for _, form := range artistNameForms(name) {
		more, err := c.artistCandidatesAs(ctx, form)
		if err != nil {
			slog.Warn("artist candidates: other form failed", "name", form, "err", err)
			break
		}
		for _, a := range more {
			if !seen[a.MBID] {
				seen[a.MBID] = true
				out = append(out, a)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out[:min(len(out), 10)], nil
}

func (c *MBClient) artistCandidatesAs(ctx context.Context, name string) ([]ArtistCandidate, error) {
	q := fmt.Sprintf(`artist:"%s"`, mbEscape(name))
	path := fmt.Sprintf("/artist?query=%s&limit=10&fmt=json", url.QueryEscape(q))

	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}

	var result struct {
		Artists []struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Disambiguation string `json:"disambiguation"`
			Type           string `json:"type"`
			Country        string `json:"country"`
			LifeSpan       struct {
				Begin string `json:"begin"`
				End   string `json:"end"`
			} `json:"life-span"`
			Score int `json:"score"`
		} `json:"artists"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse artist search: %w", err)
	}

	out := make([]ArtistCandidate, 0, len(result.Artists))
	for _, a := range result.Artists {
		out = append(out, ArtistCandidate{
			MBID:           a.ID,
			Name:           a.Name,
			Disambiguation: a.Disambiguation,
			Type:           a.Type,
			Country:        a.Country,
			BeginDate:      a.LifeSpan.Begin,
			EndDate:        a.LifeSpan.End,
			Score:          a.Score,
		})
	}
	return out, nil
}

// LookupArtist fetches an artist with URL relations.
func (c *MBClient) LookupArtist(ctx context.Context, mbid string) (*MBArtistFull, error) {
	path := fmt.Sprintf("/artist/%s?inc=url-rels&fmt=json", url.PathEscape(mbid))
	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var a MBArtistFull
	if err := json.Unmarshal(body, &a); err != nil {
		return nil, fmt.Errorf("parse artist: %w", err)
	}
	return &a, nil
}

// ReleaseGroupBrief is a single release-group from an artist's discography (the
// "notable releases" list on the external-artist page).
type ReleaseGroupBrief struct {
	MBID  string
	Title string
	Type  string // primary-type, e.g. "Album"
	Year  int    // from first-release-date; 0 if unknown
	Date  string // raw first-release-date (may be year-only or empty)
}

// BrowseArtistReleaseGroups returns an artist's album release-groups (newest
// first), for the out-of-catalog artist page. Browse (not search) by artist MBID,
// filtered to primary-type Album.
func (c *MBClient) BrowseArtistReleaseGroups(ctx context.Context, artistMBID string) ([]ReleaseGroupBrief, error) {
	path := fmt.Sprintf("/release-group?artist=%s&type=album&limit=50&fmt=json", url.PathEscape(artistMBID))
	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var r struct {
		ReleaseGroups []struct {
			ID               string `json:"id"`
			Title            string `json:"title"`
			PrimaryType      string `json:"primary-type"`
			FirstReleaseDate string `json:"first-release-date"`
		} `json:"release-groups"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("parse release-group browse: %w", err)
	}
	out := make([]ReleaseGroupBrief, 0, len(r.ReleaseGroups))
	for _, rg := range r.ReleaseGroups {
		if rg.Title == "" {
			continue
		}
		year := 0
		if len(rg.FirstReleaseDate) >= 4 {
			if y, err := strconv.Atoi(rg.FirstReleaseDate[:4]); err == nil {
				year = y
			}
		}
		out = append(out, ReleaseGroupBrief{MBID: rg.ID, Title: rg.Title, Type: rg.PrimaryType, Year: year, Date: rg.FirstReleaseDate})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Year > out[j].Year })
	return out, nil
}

// LookupReleaseGroupAliases fetches a release-group's alternate titles. Aliases
// are only available from the lookup endpoint (inc=aliases), not from search, so
// this is a separate throttled call used to disambiguate alt-title matches.
func (c *MBClient) LookupReleaseGroupAliases(ctx context.Context, rgid string) ([]string, error) {
	path := fmt.Sprintf("/release-group/%s?inc=aliases&fmt=json", url.PathEscape(rgid))
	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var r struct {
		Aliases []struct {
			Name string `json:"name"`
		} `json:"aliases"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("parse release-group aliases: %w", err)
	}
	out := make([]string, 0, len(r.Aliases))
	for _, a := range r.Aliases {
		if a.Name != "" {
			out = append(out, a.Name)
		}
	}
	return out, nil
}

// releaseYearBatch is how many release groups one ReleaseGroupYears search
// names: enough that a library's backfill is a handful of requests, few enough
// that the URL stays under 4 KB.
const releaseYearBatch = 50

// ReleaseGroupYears returns the first-release year of each of up to
// releaseYearBatch release groups, asked for in one search. A release group the
// search found but has no date for maps to 0; one it didn't find (MusicBrainz
// merged it into another) is absent. Keys are lowercase MBIDs.
func (c *MBClient) ReleaseGroupYears(ctx context.Context, rgids []string) (map[string]int, error) {
	terms := make([]string, len(rgids))
	for i, id := range rgids {
		terms[i] = fmt.Sprintf(`rgid:"%s"`, id)
	}
	path := fmt.Sprintf("/release-group?query=%s&limit=100&fmt=json", url.QueryEscape(strings.Join(terms, " OR ")))
	body, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	var result mbReleaseGroupSearchResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse release-group years: %w", err)
	}
	out := make(map[string]int, len(result.ReleaseGroups))
	for _, rg := range result.ReleaseGroups {
		out[strings.ToLower(rg.ID)] = parseYear(rg.FirstRelease)
	}
	return out, nil
}

// LookupReleaseGroupYear returns one release group's first-release year (0 when
// it has none). The lookup follows a merged MBID to its new release group,
// which the search doesn't.
func (c *MBClient) LookupReleaseGroupYear(ctx context.Context, rgid string) (int, error) {
	body, err := c.get(ctx, fmt.Sprintf("/release-group/%s?fmt=json", url.PathEscape(rgid)))
	if err != nil {
		return 0, err
	}
	var rg MBReleaseGroup
	if err := json.Unmarshal(body, &rg); err != nil {
		return 0, fmt.Errorf("parse release-group: %w", err)
	}
	return parseYear(rg.FirstRelease), nil
}

// --- helpers ---

func rgToCandidate(rg MBReleaseGroup) Candidate {
	c := Candidate{
		ReleaseGroupID: rg.ID,
		Title:          rg.Title,
		PrimaryType:    rg.PrimaryType,
		SecondaryTypes: rg.SecondaryTypes,
		MBScore:        rg.Score,
		Year:           parseYear(rg.FirstRelease),

		FirstReleaseYear: parseYear(rg.FirstRelease),
	}
	if len(rg.ArtistCredit) > 0 {
		c.ArtistName = rg.ArtistCredit[0].Name
		c.ArtistMBID = rg.ArtistCredit[0].Artist.ID
	}
	if len(rg.Releases) > 0 {
		c.ReleaseID = rg.Releases[0].ID
	}
	return c
}

func releaseToCandidate(rel MBRelease) Candidate {
	c := Candidate{
		ReleaseID: rel.ID,
		Title:     rel.Title,
		MBScore:   rel.Score,
		Year:      parseYear(rel.Date),
	}
	if rel.ReleaseGroup != nil {
		c.ReleaseGroupID = rel.ReleaseGroup.ID
		c.PrimaryType = rel.ReleaseGroup.PrimaryType
	}
	if len(rel.ArtistCredit) > 0 {
		c.ArtistName = rel.ArtistCredit[0].Name
		c.ArtistMBID = rel.ArtistCredit[0].Artist.ID
	}
	return c
}

func parseYear(date string) int {
	if len(date) < 4 {
		return 0
	}
	y := 0
	for i := 0; i < 4; i++ {
		c := date[i]
		if c < '0' || c > '9' {
			return 0
		}
		y = y*10 + int(c-'0')
	}
	return y
}

var luceneEscaper = strings.NewReplacer(
	`\`, `\\`,
	`"`, `\"`,
	`+`, `\+`,
	`-`, `\-`,
	`!`, `\!`,
	`(`, `\(`,
	`)`, `\)`,
	`{`, `\{`,
	`}`, `\}`,
	`[`, `\[`,
	`]`, `\]`,
	`^`, `\^`,
	`~`, `\~`,
	`*`, `\*`,
	`?`, `\?`,
	`:`, `\:`,
)

func mbEscape(s string) string {
	return luceneEscaper.Replace(s)
}
