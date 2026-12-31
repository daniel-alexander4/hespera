// Package opensubtitles is a small client for the OpenSubtitles REST API v1,
// used to find and download text subtitles for a TV episode when the source
// file carries no usable (text) subtitle stream.
//
// Every request carries an Api-Key header plus a User-Agent identifying the
// registered consumer. A download may also carry a signed-in user's token
// (Login), which spends that account's daily allowance instead of the few a day
// OpenSubtitles gives an address with no account; searching is free and stays
// signed out. The client is inert (New returns nil)
// when no key is configured, so callers can gate cheaply on a nil receiver —
// the same shape as match.FanartClient.
package opensubtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hespera/internal/ratelimit"
)

// defaultUserAgent is the fallback User-Agent when none is configured. The UA
// must identify a consumer app *registered with OpenSubtitles* ("AppName vX.Y")
// — an unregistered UA is rejected with HTTP 403 — so it's injected via New
// (resolved from settings/env by the caller) and overridable; this default is
// only used when nothing is set.
const defaultUserAgent = "Hespera v1.0"

// The API's two hosts. A login says which one that account's requests go to
// (vipHost for a VIP); no other host is ever sent the key, a password or a token.
const (
	defaultHost = "api.opensubtitles.com"
	vipHost     = "vip-api.opensubtitles.com"
	apiPath     = "/api/v1"
)

// OSClient talks to the OpenSubtitles REST API. Construct with New; a nil
// *OSClient is a valid no-op receiver (Search/Download return empty/err).
type OSClient struct {
	client    *http.Client
	apiKey    string
	baseURL   string
	vipURL    string
	limiter   *ratelimit.Limiter
	userAgent string
}

// New returns a client, or nil when apiKey is empty so callers can gate on nil.
// userAgent must name a consumer app registered with OpenSubtitles ("AppName
// vX.Y"); an empty value falls back to defaultUserAgent.
func New(apiKey, userAgent string) *OSClient {
	if apiKey == "" {
		return nil
	}
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	return &OSClient{
		client:    &http.Client{Timeout: 15 * time.Second, CheckRedirect: checkRedirect},
		apiKey:    apiKey,
		baseURL:   "https://" + defaultHost + apiPath,
		vipURL:    "https://" + vipHost + apiPath,
		limiter:   ratelimit.New(time.Second),
		userAgent: userAgent,
	}
}

// checkRedirect keeps a redirect on the API's own hosts: Go drops
// Authorization when a redirect changes domain, but not Api-Key, and it re-sends
// a login's body on a 307.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("opensubtitles: too many redirects")
	}
	if h := strings.ToLower(req.URL.Host); req.URL.Scheme != "https" || (h != defaultHost && h != vipHost) {
		return fmt.Errorf("opensubtitles: refusing redirect to %q", req.URL.Host)
	}
	return nil
}

// StatusError is an answer other than 200.
type StatusError struct {
	Op   string // "login" or "download"
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("opensubtitles %s: status %d", e.Op, e.Code)
}

// QuotaError means the day's downloads are used up: the account's when the
// request was signed in, else this address's.
type QuotaError struct {
	ResetAt time.Time // when more are allowed; zero when OpenSubtitles didn't say
}

func (e *QuotaError) Error() string { return "opensubtitles: daily download limit reached" }

// Session is a signed-in user, from Login.
type Session struct {
	Token string
	// VIP says this account's requests go to the VIP host.
	VIP bool
	// AllowedDownloads is the account's daily allowance.
	AllowedDownloads int
}

type loginResponse struct {
	Token   string `json:"token"`
	BaseURL string `json:"base_url"`
	User    struct {
		AllowedDownloads int `json:"allowed_downloads"`
	} `json:"user"`
}

// Login signs a user in. OpenSubtitles allows 30 logins an hour and asks that
// credentials it answered 401 to are never sent again, so the caller keeps the
// Session and remembers a refusal (web's osAuth). The token lasts about a day
// and cannot be refreshed, only replaced by another login.
func (c *OSClient) Login(ctx context.Context, username, password string) (*Session, error) {
	if c == nil {
		return nil, errors.New("opensubtitles: no API key configured")
	}
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	_ = c.limiter.Wait(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/login", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Op: "login", Code: resp.StatusCode}
	}
	var lr loginResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&lr); err != nil {
		return nil, fmt.Errorf("opensubtitles login: %w", err)
	}
	if lr.Token == "" {
		return nil, errors.New("opensubtitles login: no token in response")
	}
	// base_url is a bare host name. Only the VIP one changes anything: whatever
	// else it says, the token goes to the default host.
	return &Session{Token: lr.Token, VIP: lr.BaseURL == vipHost, AllowedDownloads: lr.User.AllowedDownloads}, nil
}

// SearchResult is one candidate subtitle for the UI to list.
type SearchResult struct {
	FileID          int64  `json:"file_id"`
	Language        string `json:"language"`
	Release         string `json:"release"`
	FileName        string `json:"file_name"`
	DownloadCount   int    `json:"download_count"`
	HearingImpaired bool   `json:"hearing_impaired"`
}

type searchResponse struct {
	Data []struct {
		Attributes struct {
			Language        string `json:"language"`
			DownloadCount   int    `json:"download_count"`
			HearingImpaired bool   `json:"hearing_impaired"`
			Release         string `json:"release"`
			Files           []struct {
				FileID   int64  `json:"file_id"`
				FileName string `json:"file_name"`
			} `json:"files"`
		} `json:"attributes"`
	} `json:"data"`
}

// Search finds subtitles for an episode of a TMDB series. parentTMDBID is the
// show's TMDB id; season/episode pin the episode; lang is an ISO language code
// (e.g. "en"). It returns each candidate's first downloadable file.
func (c *OSClient) Search(ctx context.Context, parentTMDBID string, season, episode int, lang string) ([]SearchResult, error) {
	if c == nil {
		return nil, nil
	}
	if parentTMDBID == "" || season < 0 || episode <= 0 {
		return nil, fmt.Errorf("opensubtitles: need series tmdb id, season and episode")
	}
	q := url.Values{}
	q.Set("parent_tmdb_id", parentTMDBID)
	q.Set("season_number", fmt.Sprintf("%d", season))
	q.Set("episode_number", fmt.Sprintf("%d", episode))
	return c.runSearch(ctx, q, lang)
}

// SearchMovie finds subtitles for a TMDB movie. Unlike an episode search it sends
// a plain tmdb_id with no season/episode — the OpenSubtitles movie query.
func (c *OSClient) SearchMovie(ctx context.Context, tmdbID string, lang string) ([]SearchResult, error) {
	if c == nil {
		return nil, nil
	}
	if tmdbID == "" {
		return nil, fmt.Errorf("opensubtitles: need movie tmdb id")
	}
	q := url.Values{}
	q.Set("tmdb_id", tmdbID)
	return c.runSearch(ctx, q, lang)
}

// runSearch sends a /subtitles query (episode- or movie-shaped) and returns each
// candidate's first downloadable file. The response parsing is media-agnostic, so
// Search and SearchMovie differ only in the query params they build.
func (c *OSClient) runSearch(ctx context.Context, q url.Values, lang string) ([]SearchResult, error) {
	if lang != "" {
		q.Set("languages", lang)
	}
	reqURL := c.baseURL + "/subtitles?" + q.Encode()

	_ = c.limiter.Wait(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("opensubtitles search: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var sr searchResponse
	if err := json.Unmarshal(body, &sr); err != nil {
		return nil, err
	}
	var out []SearchResult
	for _, d := range sr.Data {
		a := d.Attributes
		if len(a.Files) == 0 || a.Files[0].FileID == 0 {
			continue // nothing downloadable
		}
		out = append(out, SearchResult{
			FileID:          a.Files[0].FileID,
			Language:        a.Language,
			Release:         a.Release,
			FileName:        a.Files[0].FileName,
			DownloadCount:   a.DownloadCount,
			HearingImpaired: a.HearingImpaired,
		})
	}
	return out, nil
}

type downloadResponse struct {
	Link         string `json:"link"`
	FileName     string `json:"file_name"`
	Remaining    int    `json:"remaining"`
	ResetTimeUTC string `json:"reset_time_utc"`
}

// Download requests a temporary download link for a subtitle file. This consumes
// one unit of a daily quota: the account's when sess is given, else the one this
// address gets with no account (a nil sess). A used-up quota is a *QuotaError,
// any other refusal a *StatusError. The caller is responsible for
// fetching the returned link (with its own SSRF host validation); fileName is
// the name OpenSubtitles gives the file, whose extension names its format.
func (c *OSClient) Download(ctx context.Context, fileID int64, sess *Session) (link, fileName string, err error) {
	if c == nil {
		return "", "", fmt.Errorf("opensubtitles: no API key configured")
	}
	if fileID <= 0 {
		return "", "", fmt.Errorf("opensubtitles: invalid file id")
	}
	bodyBytes, _ := json.Marshal(map[string]int64{"file_id": fileID})

	_ = c.limiter.Wait(ctx)
	base := c.baseURL
	if sess != nil && sess.VIP {
		base = c.vipURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/download", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", err
	}
	c.setHeaders(req)
	if sess != nil {
		req.Header.Set("Authorization", "Bearer "+sess.Token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotAcceptable {
		// 406 is how a used-up quota is answered. The API's document doesn't say
		// so; other clients (Jellyfin's) read it this way, with remaining at 0.
		var q downloadResponse
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&q)
		if q.Remaining <= 0 {
			at, _ := time.Parse(time.RFC3339, q.ResetTimeUTC)
			return "", "", &QuotaError{ResetAt: at}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", &StatusError{Op: "download", Code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	var dr downloadResponse
	if err := json.Unmarshal(body, &dr); err != nil {
		return "", "", err
	}
	if dr.Link == "" {
		return "", "", fmt.Errorf("opensubtitles download: empty link in response")
	}
	return dr.Link, dr.FileName, nil
}

func (c *OSClient) setHeaders(req *http.Request) {
	req.Header.Set("Api-Key", c.apiKey)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
}
