package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"hespera/internal/fsutil"
)

const (
	apiBase     = "https://api.themoviedb.org/3"
	imgPoster   = "https://image.tmdb.org/t/p/w500"
	imgBackdrop = "https://image.tmdb.org/t/p/w1280"
	imgStill    = "https://image.tmdb.org/t/p/w300"

	maxImageBytes = 20 << 20 // 20 MiB cap on downloaded artwork
)

type Client struct {
	apiKey       string
	httpClient   *http.Client
	limiter      <-chan time.Time
	apiBase      string
	imgBase      string // poster/profile/season size (w500)
	backdropBase string // backdrop size (w1280) — wide hero banners
}

func NewClient(apiKey string) *Client {
	return &Client{
		apiKey:       apiKey,
		httpClient:   &http.Client{Timeout: 15 * time.Second},
		limiter:      time.NewTicker(250 * time.Millisecond).C, // 4 req/sec
		apiBase:      apiBase,
		imgBase:      imgPoster,
		backdropBase: imgBackdrop,
	}
}

// do issues the request and, on a transport error, strips the URL's query
// string before returning. The query carries the api_key, and a *url.Error
// embeds the full URL in its message, which would otherwise leak the key
// into logs when callers wrap the error with %w.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			if u, perr := url.Parse(ue.URL); perr == nil {
				u.RawQuery = ""
				ue.URL = u.String()
			} else {
				ue.URL = "[redacted]"
			}
		}
		return nil, err
	}
	return resp, nil
}

type TVSearchResult struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	OriginalName string  `json:"original_name"`
	FirstAirDate string  `json:"first_air_date"`
	Overview     string  `json:"overview"`
	PosterPath   string  `json:"poster_path"`
	Popularity   float64 `json:"popularity"`
	// OriginCountry tells two shows of one name apart (Ghosts: GB 2019, US
	// 2021) on the Fix match page.
	OriginCountry []string `json:"origin_country"`
}

type TVShow struct {
	ID           int        `json:"id"`
	Name         string     `json:"name"`
	Overview     string     `json:"overview"`
	FirstAirDate string     `json:"first_air_date"`
	PosterPath   string     `json:"poster_path"`
	BackdropPath string     `json:"backdrop_path"`
	Seasons      []TVSeason `json:"seasons"`
	Genres       []Genre    `json:"genres"`
	Status       string     `json:"status"`
}

type TVSeason struct {
	SeasonNumber int         `json:"season_number"`
	Name         string      `json:"name"`
	Overview     string      `json:"overview"`
	PosterPath   string      `json:"poster_path"`
	Episodes     []TVEpisode `json:"episodes"`
	AirDate      string      `json:"air_date"`
}

type TVEpisode struct {
	EpisodeNumber int     `json:"episode_number"`
	Name          string  `json:"name"`
	Overview      string  `json:"overview"`
	StillPath     string  `json:"still_path"`
	AirDate       string  `json:"air_date"`
	VoteAverage   float64 `json:"vote_average"`
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// CastMember is one entry from /tv/{id}/aggregate_credits. roles[] holds the
// character(s) the person played, aggregated across all seasons; order is the
// billing rank.
type CastMember struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	ProfilePath string `json:"profile_path"`
	Order       int    `json:"order"`
	Roles       []struct {
		Character string `json:"character"`
	} `json:"roles"`
}

// Person is the subset of /person/{id} we cache for an actor page.
type Person struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Biography   string `json:"biography"`
	ProfilePath string `json:"profile_path"`
}

// PersonCredit is one acting credit from /person/{id}/combined_credits (cast) —
// the actor's full TV + film filmography. media_type ("tv"|"movie") selects which
// title/date fields are populated: TV uses Name/FirstAirDate/EpisodeCount, film
// uses Title/ReleaseDate. Powers the actor page's TV-Shows and Films sections.
type PersonCredit struct {
	ID         int    `json:"id"`
	MediaType  string `json:"media_type"`
	Character  string `json:"character"`
	PosterPath string `json:"poster_path"`
	// TV fields
	Name         string `json:"name"`
	FirstAirDate string `json:"first_air_date"`
	EpisodeCount int    `json:"episode_count"`
	// Film fields
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
}

// CreditTitle returns the display title (TV Name or film Title); an old
// tv_credits blob with no media_type falls back to Name.
func (c PersonCredit) CreditTitle() string {
	if c.Title != "" && c.MediaType == "movie" {
		return c.Title
	}
	return c.Name
}

// CreditYear returns the 4-digit year from whichever date field applies.
func (c PersonCredit) CreditYear() string {
	d := c.FirstAirDate
	if c.MediaType == "movie" {
		d = c.ReleaseDate
	}
	if len(d) >= 4 {
		return d[:4]
	}
	return ""
}

// IsMovie reports whether this credit is a film (vs a TV show). An old
// tv_credits blob has no media_type, so it defaults to TV.
func (c PersonCredit) IsMovie() bool { return c.MediaType == "movie" }

// ValidateKey reports whether TMDB accepts the API key. A nil error with
// valid=false means TMDB rejected the key (HTTP 401); a non-nil error means
// TMDB could not be reached, so the key's validity is unknown.
func (c *Client) ValidateKey(ctx context.Context) (valid bool, err error) {
	<-c.limiter

	u := fmt.Sprintf("%s/configuration?api_key=%s", c.apiBase, url.QueryEscape(c.apiKey))
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return false, err
	}
	resp, err := c.do(req)
	if err != nil {
		return false, fmt.Errorf("tmdb validate: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case 200:
		return true, nil
	case 401:
		return false, nil
	default:
		return false, fmt.Errorf("tmdb validate: status %d", resp.StatusCode)
	}
}

func (c *Client) SearchTV(ctx context.Context, query string) ([]TVSearchResult, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/search/tv?api_key=%s&query=%s&language=en-US&page=1",
		c.apiBase, url.QueryEscape(c.apiKey), url.QueryEscape(query))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb search: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb search: status %d", resp.StatusCode)
	}

	var result struct {
		Results []TVSearchResult `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("tmdb search decode: %w", err)
	}
	return result.Results, nil
}

func (c *Client) FetchTVShow(ctx context.Context, showID int) (*TVShow, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/tv/%d?api_key=%s&language=en-US",
		c.apiBase, showID, url.QueryEscape(c.apiKey))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb show: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb show %d: status %d", showID, resp.StatusCode)
	}

	var show TVShow
	if err := json.NewDecoder(resp.Body).Decode(&show); err != nil {
		return nil, fmt.Errorf("tmdb show decode: %w", err)
	}
	return &show, nil
}

func (c *Client) FetchTVSeason(ctx context.Context, showID, seasonNumber int) (*TVSeason, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/tv/%d/season/%d?api_key=%s&language=en-US",
		c.apiBase, showID, seasonNumber, url.QueryEscape(c.apiKey))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb season: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb season %d/%d: status %d", showID, seasonNumber, resp.StatusCode)
	}

	var season TVSeason
	if err := json.NewDecoder(resp.Body).Decode(&season); err != nil {
		return nil, fmt.Errorf("tmdb season decode: %w", err)
	}
	return &season, nil
}

// FetchTVAggregateCredits returns a show's cast from /tv/{id}/aggregate_credits
// (aggregated across seasons), ordered by TMDB's billing `order`.
func (c *Client) FetchTVAggregateCredits(ctx context.Context, showID int) ([]CastMember, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/tv/%d/aggregate_credits?api_key=%s&language=en-US",
		c.apiBase, showID, url.QueryEscape(c.apiKey))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb credits: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb credits %d: status %d", showID, resp.StatusCode)
	}

	var out struct {
		Cast []CastMember `json:"cast"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("tmdb credits decode: %w", err)
	}
	return out.Cast, nil
}

// FetchPerson returns a person's details from /person/{id} (for the actor bio).
func (c *Client) FetchPerson(ctx context.Context, personID int) (*Person, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/person/%d?api_key=%s&language=en-US",
		c.apiBase, personID, url.QueryEscape(c.apiKey))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb person: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb person %d: status %d", personID, resp.StatusCode)
	}

	var p Person
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return nil, fmt.Errorf("tmdb person decode: %w", err)
	}
	return &p, nil
}

// FetchPersonCombinedCredits returns the person's full TV + film cast credits
// from /person/{id}/combined_credits (one call; crew is ignored — acting roles
// only). Each entry carries media_type so the caller can split TV vs film.
func (c *Client) FetchPersonCombinedCredits(ctx context.Context, personID int) ([]PersonCredit, error) {
	<-c.limiter

	u := fmt.Sprintf("%s/person/%d/combined_credits?api_key=%s&language=en-US",
		c.apiBase, personID, url.QueryEscape(c.apiKey))

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("tmdb combined_credits: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("tmdb combined_credits %d: status %d", personID, resp.StatusCode)
	}

	var out struct {
		Cast []PersonCredit `json:"cast"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("tmdb combined_credits decode: %w", err)
	}
	return out.Cast, nil
}

// DownloadImage fetches an image at the standard size (w500) — posters, season
// posters, profiles.
func (c *Client) DownloadImage(ctx context.Context, tmdbPath, destPath string) error {
	return c.downloadImage(ctx, c.imgBase, tmdbPath, destPath)
}

// DownloadBackdrop fetches a backdrop at the wider banner size (w1280).
func (c *Client) DownloadBackdrop(ctx context.Context, tmdbPath, destPath string) error {
	return c.downloadImage(ctx, c.backdropBase, tmdbPath, destPath)
}

func (c *Client) downloadImage(ctx context.Context, base, tmdbPath, destPath string) error {
	if tmdbPath == "" {
		return nil
	}
	<-c.limiter

	imgURL := base + tmdbPath
	req, err := http.NewRequestWithContext(ctx, "GET", imgURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.do(req)
	if err != nil {
		return fmt.Errorf("tmdb image: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("tmdb image: status %d", resp.StatusCode)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	// Atomic write: a failed re-download (RefetchBackdrop, a re-run metadata fetch)
	// must not truncate the existing good art the DB still references.
	return fsutil.WriteReaderAtomic(destPath, io.LimitReader(resp.Body, maxImageBytes), 0o644)
}

// ImageURL returns the full URL for a TMDB image path with the given base.
func ImageURL(base, path string) string {
	if path == "" {
		return ""
	}
	return base + path
}

// parseSearchResponse is exported for testing.
func parseSearchResponse(data []byte) ([]TVSearchResult, error) {
	var result struct {
		Results []TVSearchResult `json:"results"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result.Results, nil
}

// parseShowResponse is exported for testing.
func parseShowResponse(data []byte) (*TVShow, error) {
	var show TVShow
	if err := json.Unmarshal(data, &show); err != nil {
		return nil, err
	}
	return &show, nil
}

// parseSeasonResponse is exported for testing.
func parseSeasonResponse(data []byte) (*TVSeason, error) {
	var season TVSeason
	if err := json.Unmarshal(data, &season); err != nil {
		return nil, err
	}
	return &season, nil
}

// WithAPIBase points a Matcher's client at another API root (a test server in
// another package — the release sweep's tests). The key still goes with every
// request, so nothing else may be named here.
func (m *Matcher) WithAPIBase(base string) *Matcher {
	m.client.apiBase = base
	return m
}
