package webcams

// State traffic cameras: California (Caltrans), Oregon (ODOT's TripCheck) and
// Washington (WSDOT). Each is its own source with its own pinned host, and
// every picture is on that host. Rights: Dan, 2026-12-10 — proceed treating
// each state's camera list as a public service. Oregon's list is the one
// TripCheck's own map loads (no key; its documented API needs one); Oregon's
// pages say "All Rights Reserved", and WSDOT's site policy asks permission
// before reuse. Both are Dan's call, recorded in CLAUDE.md beside this file.

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"hespera/internal/bookscan"
)

// The three states' hosts: each serves its list and its pictures.
const (
	CaltransHost  = "cwwp2.dot.ca.gov"
	TripCheckHost = "tripcheck.com"
	WSDOTHost     = "www.wsdot.wa.gov"
	// WSDOTImageHost is where WSDOT's pictures are; its list names others
	// too (airports, a city), which are left out.
	WSDOTImageHost = "images.wsdot.wa.gov"
)

// The states' own camera pages, the credits' links.
const (
	CaltransURL  = "https://quickmap.dot.ca.gov/"
	TripCheckURL = "https://tripcheck.com/"
	WSDOTURL     = "https://wsdot.com/travel/real-time/cameras"
)

const (
	// caltransDistricts is Caltrans's twelve districts, one list each
	// (3,624 cameras in all on 2026-12-10, the largest 2.5 MB).
	caltransDistricts = 12
	maxCaltransBytes  = 32 << 20
	// tripCheckListPath is the list TripCheck's map loads: 1,174 cameras,
	// 337 KB on 2026-12-10.
	tripCheckListPath = "/Scripts/map/data/cctvinventory.js"
	tripCheckCamPath  = "/RoadCams/cams/"
	maxTripCheckBytes = 16 << 20
	// wsdotListPath is WSDOT's keyless camera feed: about 1,640 cameras, 544
	// KB on 2026-12-10.
	wsdotListPath = "/Traffic/api/HighwayCameras/kml.aspx"
	maxWSDOTBytes = 16 << 20
)

// The sources' failures.
var (
	ErrCaltransNoAnswer  = errors.New("Caltrans didn't answer")
	ErrTripCheckNoAnswer = errors.New("Oregon's TripCheck didn't answer")
	ErrWSDOTNoAnswer     = errors.New("WSDOT didn't answer")
)

// roadClient is one state's client: a user agent and a client pinned to its host.
type roadClient struct {
	ua, base string
	hc       *http.Client
}

func newRoadClient(userAgent, host string) roadClient {
	return roadClient{ua: userAgent, base: "https://" + host, hc: pinnedHTTP(host)}
}

// CaltransClient fetches Caltrans's twelve district lists.
type CaltransClient struct{ roadClient }

// NewCaltransClient builds the client; userAgent names the app and its project page.
func NewCaltransClient(userAgent string) *CaltransClient {
	return &CaltransClient{newRoadClient(userAgent, CaltransHost)}
}

// Cams is every Caltrans camera in service, ordered by road then name. One
// district that fails fails the list: a list missing a district would be
// kept a week looking whole.
func (c *CaltransClient) Cams(ctx context.Context) ([]Cam, error) {
	var (
		mu    sync.Mutex
		out   []Cam
		first error
		wg    sync.WaitGroup
	)
	sem := make(chan struct{}, 4)
	for d := 1; d <= caltransDistricts; d++ {
		wg.Add(1)
		go func(d int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			u := fmt.Sprintf("%s/data/d%d/cctv/cctvStatusD%02d.json", c.base, d, d)
			b, err := getBody(ctx, c.hc, c.ua, u, maxCaltransBytes, "", ErrCaltransNoAnswer, ErrCaltransNoAnswer)
			var cams []Cam
			if err == nil {
				cams, err = parseCaltrans(b)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if first == nil {
					first = fmt.Errorf("district %d: %w", d, err)
				}
				return
			}
			out = append(out, cams...)
		}(d)
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	sortRoads(out)
	return out, nil
}

type caltransRecord struct {
	CCTV struct {
		Location struct {
			District     string `json:"district"`
			LocationName string `json:"locationName"`
			NearbyPlace  string `json:"nearbyPlace"`
			County       string `json:"county"`
			Route        string `json:"route"`
			Direction    string `json:"direction"`
			Latitude     string `json:"latitude"`
			Longitude    string `json:"longitude"`
		} `json:"location"`
		InService string `json:"inService"`
		ImageData struct {
			Static struct {
				Current string `json:"currentImageURL"`
			} `json:"static"`
		} `json:"imageData"`
	} `json:"cctv"`
}

// caltransImage is a district camera's picture address; its two path
// segments name the camera, and the id is built from them.
var caltransImage = regexp.MustCompile(`^https://cwwp2\.dot\.ca\.gov/data/d(\d{1,2})/cctv/image/([a-z0-9_-]{1,80})/[a-z0-9_-]{1,80}\.jpg$`)

// caltransCode is the camera's code at the start of its name, stripped:
// "TV102 -- I-580 : West of SR-24" → "I-580: West of SR-24" (also
// "TVA31-- SR-84 : …", no space).
var caltransCode = regexp.MustCompile(`^[A-Za-z0-9]{2,8} ?-- `)

func parseCaltrans(b []byte) ([]Cam, error) {
	var resp struct {
		Data []caltransRecord `json:"data"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrCaltransNoAnswer)
	}
	var out []Cam
	for _, r := range resp.Data {
		c := r.CCTV
		if c.InService != "true" {
			continue
		}
		img := pinnedPicture(c.ImageData.Static.Current, CaltransHost)
		m := caltransImage.FindStringSubmatch(img)
		if m == nil {
			continue
		}
		title := strings.TrimSpace(caltransCode.ReplaceAllString(strings.TrimSpace(c.Location.LocationName), ""))
		title = strings.ReplaceAll(title, " : ", ": ")
		if title == "" {
			continue
		}
		place := strings.TrimSpace(c.Location.NearbyPlace)
		county := strings.TrimSpace(c.Location.County)
		if place == "" {
			place = county
		}
		var desc []string
		if county != "" {
			desc = append(desc, county+" County.")
		}
		if d := strings.TrimSpace(c.Location.Direction); d != "" {
			desc = append(desc, "Looking "+strings.ToLower(d)+".")
		}
		route := strings.TrimSpace(c.Location.Route)
		if route == "" {
			route = otherRoads
		}
		out = append(out, Cam{
			Source: "ca", ID: "d" + m[1] + "-" + m[2], Title: title, Park: place,
			Description: strings.Join(desc, " "), Group: route,
			Image: img, Photo: img, PageURL: CaltransURL,
			Lat: degrees(c.Location.Latitude), Lon: degrees(c.Location.Longitude),
		})
	}
	return out, nil
}

// degrees reads a latitude or longitude, 0 (no position) when it isn't one.
func degrees(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || !(v > -180 && v < 180) {
		return 0
	}
	return v
}

// otherRoads is the group for a camera on no numbered road.
const otherRoads = "Other"

// TripCheckClient fetches the camera list TripCheck's map shows.
type TripCheckClient struct{ roadClient }

// NewTripCheckClient builds the client; userAgent names the app and its project page.
func NewTripCheckClient(userAgent string) *TripCheckClient {
	return &TripCheckClient{newRoadClient(userAgent, TripCheckHost)}
}

// Cams is every camera on TripCheck, ordered by road then name.
func (c *TripCheckClient) Cams(ctx context.Context) ([]Cam, error) {
	b, err := getBody(ctx, c.hc, c.ua, c.base+tripCheckListPath, maxTripCheckBytes, "", ErrTripCheckNoAnswer, ErrTripCheckNoAnswer)
	if err != nil {
		return nil, err
	}
	cams, err := parseTripCheck(b)
	if err != nil {
		return nil, err
	}
	sortRoads(cams)
	return cams, nil
}

// tripCheckFile is a camera's picture file: "i205powl_pid497.jpg", and as
// often "Snake River_pid654.JPG" or "I-5@Goshen_pid1504.jpg" (406 of 1,174
// end in .JPG; names hold spaces, @, &, parentheses). The id is the list's
// publishedImageId, unique where the file names are not tidy.
var tripCheckFile = regexp.MustCompile(`^[A-Za-z0-9 _@&().-]{1,100}\.(?:jpg|JPG|jpeg|JPEG)$`)

// partnerNote marks Oregon's partner cameras: TripCheck shows city and
// county cameras too ("CNTY"/"City" routes, 410 of 1,174 on 2026-12-10).
const partnerNote = "A city or county camera shown on TripCheck."

func parseTripCheck(b []byte) ([]Cam, error) {
	var resp struct {
		Features []struct {
			Attributes struct {
				Filename string `json:"filename"`
				ImageID  int64  `json:"publishedImageId"`
				Route    string `json:"route"`
				Title    string `json:"title"`
				// 0 when missing: no position.
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"attributes"`
		} `json:"features"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrTripCheckNoAnswer)
	}
	var out []Cam
	seen := map[string]bool{}
	for _, f := range resp.Features {
		a := f.Attributes
		file := strings.TrimSpace(a.Filename)
		title := strings.TrimSpace(a.Title)
		id := strconv.FormatInt(a.ImageID, 10)
		if !tripCheckFile.MatchString(file) || a.ImageID <= 0 || seen[id] || title == "" {
			continue
		}
		img := pinnedPicture("https://"+TripCheckHost+tripCheckCamPath+url.PathEscape(file), TripCheckHost)
		if img == "" {
			continue
		}
		seen[id] = true
		cam := Cam{
			Source: "or", ID: id, Title: title, Image: img, Photo: img,
			PageURL: TripCheckURL, Lat: a.Latitude, Lon: a.Longitude,
		}
		// The list spells some roads both ways ("I-5", "i-5"): one folder each.
		switch route := strings.ToUpper(strings.TrimSpace(a.Route)); route {
		case "CNTY":
			cam.Group, cam.Description = "County roads", partnerNote
		case "CITY":
			cam.Group, cam.Description = "City streets", partnerNote
		case "":
			cam.Group = otherRoads
		default:
			cam.Group = route
		}
		cam.Park = cam.Group
		out = append(out, cam)
	}
	return out, nil
}

// WSDOTClient fetches WSDOT's camera feed.
type WSDOTClient struct{ roadClient }

// NewWSDOTClient builds the client; userAgent names the app and its project page.
func NewWSDOTClient(userAgent string) *WSDOTClient {
	return &WSDOTClient{newRoadClient(userAgent, WSDOTHost)}
}

// Cams is every WSDOT camera whose picture is on WSDOT's own image server,
// ordered by road then name.
func (c *WSDOTClient) Cams(ctx context.Context) ([]Cam, error) {
	b, err := getBody(ctx, c.hc, c.ua, c.base+wsdotListPath, maxWSDOTBytes, "", ErrWSDOTNoAnswer, ErrWSDOTNoAnswer)
	if err != nil {
		return nil, err
	}
	cams, err := parseWSDOT(b)
	if err != nil {
		return nil, err
	}
	sortRoads(cams)
	return cams, nil
}

// The feed's camera ids ("ID 8310") and the picture in its description.
var (
	wsdotID  = regexp.MustCompile(`^ID (\d{1,9})$`)
	wsdotImg = regexp.MustCompile(`\bsrc="([^"]+)"`)
	// wsdotMile is the milepost in a name; the names say "at MP 9" and "@ MP
	// 9" both, so it orders a road better than they do.
	wsdotMile = regexp.MustCompile(`\bMP ?(\d{1,3}(?:\.\d+)?)`)
	// wsdotRoad is the numbered road a name starts with: "I-90 at MP 220…",
	// "SR 18 @ MP 27.5…", "US 395 at MP 168…".
	wsdotRoad = regexp.MustCompile(`^(I-\d{1,3}|SR \d{1,3}[A-Z]?|US \d{1,3})\b`)
)

func parseWSDOT(b []byte) ([]Cam, error) {
	var doc struct {
		Placemarks []struct {
			ID          string `xml:"id,attr"`
			Name        string `xml:"name"`
			Description string `xml:"description"`
			// Coordinates are "longitude,latitude", an altitude sometimes after.
			Coordinates string `xml:"Point>coordinates"`
		} `xml:"Document>Folder>Placemark"`
	}
	if err := xml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrWSDOTNoAnswer)
	}
	var out []Cam
	seen := map[string]bool{}
	for _, p := range doc.Placemarks {
		m := wsdotID.FindStringSubmatch(strings.TrimSpace(p.ID))
		title := strings.TrimSpace(p.Name)
		src := wsdotImg.FindStringSubmatch(p.Description)
		if m == nil || seen[m[1]] || title == "" || src == nil {
			continue
		}
		img := pinnedPicture(src[1], WSDOTImageHost)
		if img == "" {
			continue
		}
		seen[m[1]] = true
		group := otherRoads
		switch {
		case wsdotRoad.MatchString(title):
			group = wsdotRoad.FindString(title)
		case strings.HasPrefix(title, "WSF "):
			group = "Ferries"
		}
		cam := Cam{
			Source: "wa", ID: m[1], Title: title, Group: group, Park: group,
			Image: img, Photo: img, PageURL: WSDOTURL,
		}
		if at := strings.Split(p.Coordinates, ","); len(at) >= 2 {
			cam.Lon, cam.Lat = degrees(at[0]), degrees(at[1])
		}
		if mp := wsdotMile.FindStringSubmatch(title); mp != nil {
			cam.Mile, _ = strconv.ParseFloat(mp[1], 64)
		}
		out = append(out, cam)
	}
	return out, nil
}

// sortRoads orders a state's cameras by road, the numbered ones first; along
// a road by exit, cameras near none after; then by milepost and by name, a
// number in a name counting as a number.
func sortRoads(cams []Cam) {
	sort.SliceStable(cams, func(i, j int) bool {
		a, b := cams[i], cams[j]
		if a.Group != b.Group {
			return RoadLess(a.Group, b.Group)
		}
		if a.Exit != b.Exit {
			return b.Exit == 0 || a.Exit != 0 && a.Exit < b.Exit
		}
		if a.Mile != b.Mile {
			return b.Mile == 0 || a.Mile != 0 && a.Mile < b.Mile
		}
		return bookscan.NaturalLess(a.Title, b.Title)
	})
}

// roadNum splits a road into its kind and number ("I-580" → "I", 580).
var roadNum = regexp.MustCompile(`^([A-Za-z]+)[ -]?(\d+)`)

// RoadLess orders roads as a driver reads them: interstates, then US routes,
// then state routes, each by number; anything unnumbered after, by name.
func RoadLess(a, b string) bool {
	ka, na, oka := roadKey(a)
	kb, nb, okb := roadKey(b)
	switch {
	case oka && okb:
		if ka != kb {
			return ka < kb
		}
		if na != nb {
			return na < nb
		}
		return a < b
	case oka != okb:
		return oka
	}
	return a < b
}

func roadKey(r string) (kind, num int, ok bool) {
	m := roadNum.FindStringSubmatch(r)
	if m == nil {
		return 0, 0, false
	}
	switch strings.ToUpper(m[1]) {
	case "I":
		kind = 0
	case "US":
		kind = 1
	default:
		kind = 2
	}
	fmt.Sscan(m[2], &num)
	return kind, num, true
}
