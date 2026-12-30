// Package webcams is Free Resources → Webcams: live cameras the browser shows
// as they refresh, nothing downloaded and nothing kept. The National Park
// Service (its Data API lists the cameras, and each camera's page on nps.gov
// names the picture it refreshes); the FAA's Alaska weather cameras, read
// from the Alaska Volcano Observatory's list, which also keeps a copy of each
// picture (avo.go); the USGS volcano cameras (volcanoes.go); and three
// states' traffic cameras (roads.go). Every source after the Park Service
// lists its pictures and talks to one pinned host (pinned.go). Rules:
// CLAUDE.md beside this file.
package webcams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The two hosts the NPS client talks to: the Data API, and the site whose
// camera pages name each live picture. Nothing else is ever requested.
const (
	APIHost  = "developer.nps.gov"
	SiteHost = "www.nps.gov"
)

// DemoKey is api.data.gov's shared key, used when the user has set none. Its
// limit is per address and shared with everyone there: it answered 429 on
// 2026-12-09 after one request of ours, so a key of the user's own (Settings
// → Integrations, nps_api_key) is the reliable path.
const DemoKey = "DEMO_KEY"

const (
	apiTimeout = 20 * time.Second
	// maxListBytes caps the camera list (286 cameras measured 2026-12-09 at
	// well under 1 MB); maxPageBytes one camera page (~30 KB measured).
	maxListBytes = 8 << 20
	maxPageBytes = 2 << 20
	listLimit    = 1000
)

// Cam is one camera.
type Cam struct {
	// Source is the camera's source key ("" or "nps", "weather").
	Source      string `json:",omitempty"`
	ID          string
	Title       string
	Description string
	// Park is the park's full name, ParkCode its NPS code, States its
	// two-letter states ("CA", "ID,MT,WY").
	Park, ParkCode, States string
	// Photo is a still the Park Service chose for the camera (not a live
	// frame), "" when there is none.
	Photo string
	// Streaming cameras are live video on nps.gov rather than a picture.
	Streaming bool
	// PageURL is the camera's own page at its source.
	PageURL string
	// Image is the live picture when the list itself names it (the
	// weather cameras); "" when a camera page must be read for it (NPS).
	Image string `json:",omitempty"`
	// Group is what the source's filter sorts the camera under when it is
	// neither a state nor a place: the volcano, or the road.
	Group string `json:",omitempty"`
	// Agency is who runs the camera, when the source's own credit doesn't
	// say (a city camera on Oregon's list, a volcano observatory).
	Agency string `json:",omitempty"`
	// Lat and Lon are where a road camera stands, 0 when its list doesn't
	// say; Mile the milepost in its name (WSDOT's), 0 when there is none.
	Lat  float64 `json:",omitempty"`
	Lon  float64 `json:",omitempty"`
	Mile float64 `json:",omitempty"`
	// Town is the town a road camera is filed under and Exit the freeway
	// exit it is near (0 for none), both set by Locate.
	Town string `json:",omitempty"`
	Exit int    `json:",omitempty"`
}

// StateList is the camera's states, split.
func (c Cam) StateList() []string {
	var out []string
	for _, s := range strings.Split(c.States, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Live is what a camera's page shows right now: the picture it refreshes
// (Image), or a YouTube video (VideoID), or neither.
type Live struct {
	Image   string
	VideoID string
}

// ErrNoAnswer says the Park Service didn't answer usefully; ErrBusy that it
// refused for the rate limit (HTTP 429) — with DemoKey, shared by everyone at
// the same address, the common case.
var (
	ErrNoAnswer = errors.New("the National Park Service didn't answer")
	ErrBusy     = errors.New("the National Park Service is limiting requests")
)

// BusyError is a 429: Wait is how long the source said to wait before asking
// again (its Retry-After), 0 when it didn't say. It matches the client's busy
// error under errors.Is.
type BusyError struct {
	Wait time.Duration
	err  error
}

func (e *BusyError) Error() string { return e.err.Error() }
func (e *BusyError) Unwrap() error { return e.err }

// NewBusyError is a busy error saying to wait that long: what a caller hands
// on when it is already waiting out an earlier 429.
func NewBusyError(err error, wait time.Duration) *BusyError {
	return &BusyError{Wait: wait, err: err}
}

// RetryAfter is the wait err carries, 0 when it carries none.
func RetryAfter(err error) time.Duration {
	var b *BusyError
	if errors.As(err, &b) {
		return b.Wait
	}
	return 0
}

// maxRetryAfter bounds a Retry-After: a day and a half covers a daily limit
// (api.data.gov's DEMO_KEY said 39,159 s on 2026-12-10), and nothing longer
// is believed.
const maxRetryAfter = 36 * time.Hour

// retryAfter reads a Retry-After value, seconds or an HTTP date; 0 when it is
// absent, unreadable, past, or longer than maxRetryAfter.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	var d time.Duration
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 || n > int64(maxRetryAfter/time.Second) {
			return 0
		}
		d = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	if d <= 0 || d > maxRetryAfter {
		return 0
	}
	return d
}

// validID is the Park Service's camera id: a GUID-like run of hex and
// dashes. Only an id from the list reaches a request, and only this shape.
// Both shapes are in the list: 8-4-4-4-12 and 8-4-4-16.
var validID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-?[0-9A-Fa-f]{12}$`)

// ValidID reports whether id has the shape of a Park Service camera id.
func ValidID(id string) bool { return validID.MatchString(id) }

// Client fetches the Park Service's camera list and camera pages.
type Client struct {
	ua, key           string
	apiBase, siteBase string
	hc                *http.Client
}

// NewClient builds the client; userAgent names the app and its project
// page, and key is an api.data.gov key ("" is DemoKey).
func NewClient(userAgent, key string) *Client {
	if key == "" {
		key = DemoKey
	}
	c := &Client{ua: userAgent, key: key, apiBase: "https://" + APIHost, siteBase: "https://" + SiteHost}
	c.hc = &http.Client{Timeout: apiTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || (req.URL.Hostname() != APIHost && req.URL.Hostname() != SiteHost) {
			return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return c
}

// get asks for rawURL. A non-empty key goes in the X-Api-Key header, never the
// URL: the Park Service's FAQ says the key "must be sent as a request header
// (Authorization) and not as a query string parameter", and a URL lands in logs.
func (c *Client) get(ctx context.Context, rawURL string, max int64, key string) ([]byte, error) {
	return getBody(ctx, c.hc, c.ua, rawURL, max, key, ErrNoAnswer, ErrBusy)
}

// getBody is one GET for either client: noAnswer wraps a refusal, busy is
// what a 429 returns.
func getBody(ctx context.Context, hc *http.Client, ua, rawURL string, max int64, key string, noAnswer, busy error) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	if key != "" {
		req.Header.Set("X-Api-Key", key)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &BusyError{Wait: retryAfter(resp.Header.Get("Retry-After"), time.Now()), err: busy}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w (HTTP %d)", noAnswer, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w: the answer was too large", noAnswer)
	}
	return b, nil
}

// apiCam is the part of the Data API's /webcams answer Hespera reads.
type apiCam struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	IsStreaming bool   `json:"isStreaming"`
	Images      []struct {
		URL string `json:"url"`
	} `json:"images"`
	RelatedParks []struct {
		States   string `json:"states"`
		ParkCode string `json:"parkCode"`
		FullName string `json:"fullName"`
	} `json:"relatedParks"`
}

// Cams is every active camera, ordered by park then title.
func (c *Client) Cams(ctx context.Context) ([]Cam, error) {
	q := url.Values{"limit": {fmt.Sprint(listLimit)}}
	b, err := c.get(ctx, c.apiBase+"/api/v1/webcams?"+q.Encode(), maxListBytes, c.key)
	if err != nil {
		return nil, err
	}
	return parseCams(b)
}

func parseCams(b []byte) ([]Cam, error) {
	var resp struct {
		Data []apiCam `json:"data"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrNoAnswer)
	}
	var out []Cam
	seen := map[string]bool{}
	for _, a := range resp.Data {
		if !strings.EqualFold(a.Status, "Active") || !ValidID(a.ID) || seen[a.ID] || strings.TrimSpace(a.Title) == "" {
			continue
		}
		seen[a.ID] = true
		cam := Cam{
			Source: "nps", ID: a.ID, Title: strings.TrimSpace(a.Title), Description: strings.TrimSpace(a.Description),
			Streaming: a.IsStreaming, PageURL: "https://" + SiteHost + "/media/webcam/view.htm?id=" + a.ID,
		}
		if len(a.RelatedParks) > 0 {
			p := a.RelatedParks[0]
			cam.Park, cam.ParkCode, cam.States = strings.TrimSpace(p.FullName), p.ParkCode, p.States
		}
		for _, im := range a.Images {
			if u := photoURL(im.URL); u != "" {
				cam.Photo = u
				break
			}
		}
		out = append(out, cam)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Park != out[j].Park {
			return out[i].Park < out[j].Park
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

// photoURL repairs and checks a camera photo's address. The API sends them
// with the site prefixed twice ("https://www.nps.govhttps://www.nps.gov/…",
// every one measured 2026-12-09), so the last absolute address in the string
// is the photo; a bare path is the site's.
func photoURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.LastIndex(raw, "https://"); i > 0 {
		raw = raw[i:]
	} else if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		raw = "https://" + SiteHost + raw
	}
	return ImageURL(raw)
}

// ImageURL is raw when it is an address the browser may be pointed at for a
// picture — http or https, a named host (never an IP literal: a page must
// not aim the household's browsers at addresses on its own network), no
// user information — and "" otherwise.
func ImageURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Opaque != "" {
		return ""
	}
	host := u.Hostname()
	if host == "" || net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.HasSuffix(host, ".") {
		return ""
	}
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return ""
		}
	}
	// A last label with no letter is an address, not a name: no top-level
	// domain is numeric ("192.1681.1.197" is in the list, a mistyped LAN
	// address that ParseIP doesn't recognise).
	if tld := host[strings.LastIndex(host, ".")+1:]; strings.Trim(tld, "0123456789") == "" {
		return ""
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		return ""
	}
	return u.String()
}

// The camera page's live picture is the img with this id (the page's own
// script refreshes it every 60 s); a live-video camera embeds YouTube.
var (
	liveImg = regexp.MustCompile(`<img\b[^>]*\bid="webcamRefreshImage"[^>]*>`)
	imgSrc  = regexp.MustCompile(`\bsrc="([^"]*)"`)
	ytEmbed = regexp.MustCompile(`youtube(?:-nocookie)?\.com/embed/([A-Za-z0-9_-]{11})`)
)

// Live reads camera id's page for what it shows now. The id must be one the
// list gave.
func (c *Client) Live(ctx context.Context, id string) (Live, error) {
	if !ValidID(id) {
		return Live{}, errors.New("not a Park Service camera id")
	}
	b, err := c.get(ctx, c.siteBase+"/media/webcam/view.htm?id="+url.QueryEscape(id), maxPageBytes, "")
	if err != nil {
		return Live{}, err
	}
	return parseLive(string(b)), nil
}

func parseLive(page string) Live {
	if tag := liveImg.FindString(page); tag != "" {
		if m := imgSrc.FindStringSubmatch(tag); m != nil {
			if u := ImageURL(html.UnescapeString(m[1])); u != "" {
				return Live{Image: u}
			}
		}
	}
	if m := ytEmbed.FindStringSubmatch(page); m != nil {
		return Live{VideoID: m[1]}
	}
	return Live{}
}
