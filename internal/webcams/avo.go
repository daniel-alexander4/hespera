package webcams

// The FAA's Alaska weather cameras (FAA WeatherCams), read from the Alaska
// Volcano Observatory's webcam list. AVO's list names each camera's owner
// (the USGS mirror of it names none) and keeps a copy of each camera's
// current picture on its own server, so one pinned host serves both the list
// and the pictures. Dan, 2026-12-10: built treating the FAA's pictures as
// public domain; a written answer from the FAA WeatherCams office was asked
// for the same day.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// AVOHost is the Alaska Volcano Observatory's server: the list and every
// picture. Nothing else is requested, and no picture off it is shown.
const AVOHost = "avo.alaska.edu"

// WeatherCamsURL is the FAA's own camera site, the credit's link.
const WeatherCamsURL = "https://weathercams.faa.gov/"

const (
	avoListPath = "/ashcam-api/webcamApi/webcams"
	// maxAVOListBytes caps the list (400 cameras measured 2026-12-10 at 523 KB).
	maxAVOListBytes = 16 << 20
	// FreshFor is how recent a camera's last picture must be for it to be
	// listed: 242 FAA cameras on the list, 123 with a picture in the last
	// week, 119 in the last day (2026-12-10) — the rest are retired.
	FreshFor = 7 * 24 * time.Hour
)

// ErrAVONoAnswer says the Alaska Volcano Observatory didn't answer usefully.
var ErrAVONoAnswer = errors.New("the Alaska Volcano Observatory didn't answer")

// validCode is AVO's camera code ("anchorPoint-N", "homer-NE").
var validCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidCode reports whether code has the shape of an AVO camera code.
func ValidCode(code string) bool { return validCode.MatchString(code) }

// AVOClient fetches AVO's webcam list.
type AVOClient struct {
	ua, base string
	hc       *http.Client
}

// NewAVOClient builds the client; userAgent names the app and its project page.
func NewAVOClient(userAgent string) *AVOClient {
	c := &AVOClient{ua: userAgent, base: "https://" + AVOHost}
	c.hc = &http.Client{Timeout: apiTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.Hostname() != AVOHost {
			return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return c
}

// WeatherCams is every FAA camera on AVO's list with a recent picture,
// ordered by place then name.
func (c *AVOClient) WeatherCams(ctx context.Context) ([]Cam, error) {
	b, err := getBody(ctx, c.hc, c.ua, c.base+avoListPath, maxAVOListBytes, "", ErrAVONoAnswer, ErrAVONoAnswer)
	if err != nil {
		return nil, err
	}
	return parseWeatherCams(b, time.Now())
}

// avoCam is the part of AVO's list Hespera reads.
type avoCam struct {
	Code         string `json:"webcamCode"`
	Name         string `json:"webcamName"`
	Organization string `json:"organization"`
	HasImages    string `json:"hasImages"`
	IsPublic     string `json:"isPublic"`
	LastImage    int64  `json:"lastImageTimestamp"`
	Current      string `json:"currentImageUrl"`
	Medium       string `json:"currentMediumImageUrl"`
	Volcano      string `json:"vName"`
}

func parseWeatherCams(b []byte, now time.Time) ([]Cam, error) {
	var resp struct {
		Webcams []avoCam `json:"webcams"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrAVONoAnswer)
	}
	var out []Cam
	seen := map[string]bool{}
	for _, a := range resp.Webcams {
		name := strings.TrimSpace(a.Name)
		if a.Organization != "FAA" || a.HasImages != "Y" || strings.EqualFold(a.IsPublic, "N") ||
			!ValidCode(a.Code) || seen[a.Code] || name == "" ||
			now.Sub(time.Unix(a.LastImage, 0)) > FreshFor {
			continue
		}
		img := avoPicture(a.Current)
		if img == "" {
			continue
		}
		seen[a.Code] = true
		cam := Cam{
			Source: "weather", ID: a.Code, Title: name, Park: Place(name), States: "AK",
			Photo: avoPicture(a.Medium), Image: img, PageURL: WeatherCamsURL,
		}
		if cam.Photo == "" {
			cam.Photo = img
		}
		if v := strings.TrimSpace(a.Volcano); v != "" {
			cam.Description = "Near " + v + " volcano."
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

// avoPicture is raw when it is a picture on AVO's own server over https, ""
// otherwise: the list is the only source of these addresses, and the
// household's browsers are pointed at nothing else.
func avoPicture(raw string) string {
	u := ImageURL(strings.TrimSpace(raw))
	if u == "" {
		return ""
	}
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Hostname() != AVOHost || p.Port() != "" {
		return ""
	}
	return u
}

// compass is the direction words AVO's names end with ("Homer NorthEast").
var compass = map[string]bool{
	"n": true, "ne": true, "e": true, "se": true, "s": true, "sw": true, "w": true, "nw": true,
	"nne": true, "ene": true, "ese": true, "sse": true, "ssw": true, "wsw": true, "wnw": true, "nnw": true,
	"north": true, "northeast": true, "east": true, "southeast": true,
	"south": true, "southwest": true, "west": true, "northwest": true,
}

// Place is where a camera is, its name without the direction it looks:
// "Anchor Point - N" and "Homer NorthEast" are "Anchor Point" and "Homer",
// so a site's cameras sit together.
func Place(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, " - "); i > 0 {
		return strings.TrimSpace(name[:i])
	}
	if i := strings.LastIndex(name, " "); i > 0 && compass[strings.ToLower(name[i+1:])] {
		return strings.TrimSpace(name[:i])
	}
	return name
}
