package webcams

// The U.S. Geological Survey's volcano cameras: the USGS mirror of the
// Ashcam list, which carries the Alaska, Cascades and Hawaiian observatories'
// cameras (AVO's own list has only Alaska's). USGS's copyrights page (read
// 2026-12-10): "USGS-authored or produced data and information are
// considered to be in the U.S. Public Domain", credit "U.S. Geological
// Survey". The FAA's weather cameras are on the same list; they are the
// weather source's (avo.go), never this one's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// USGSHost serves the list and every picture.
const USGSHost = "avo-volcview.wr.usgs.gov"

// VolcanoesURL is the USGS volcano program's own page, the credit's link.
const VolcanoesURL = "https://www.usgs.gov/programs/VHP"

const (
	usgsListPath = "/ashcam-api/webcamApi/webcams"
	// maxUSGSListBytes caps the list (466 cameras measured 2026-12-10 at 582 KB).
	maxUSGSListBytes = 16 << 20
)

// ErrUSGSNoAnswer says the USGS didn't answer usefully.
var ErrUSGSNoAnswer = errors.New("the U.S. Geological Survey didn't answer")

// USGSClient fetches the USGS volcano camera list.
type USGSClient struct {
	ua, base string
	hc       *http.Client
}

// NewUSGSClient builds the client; userAgent names the app and its project page.
func NewUSGSClient(userAgent string) *USGSClient {
	return &USGSClient{ua: userAgent, base: "https://" + USGSHost, hc: pinnedHTTP(USGSHost)}
}

// Cams is every volcano camera with a recent picture, ordered by volcano
// then name.
func (c *USGSClient) Cams(ctx context.Context) ([]Cam, error) {
	b, err := getBody(ctx, c.hc, c.ua, c.base+usgsListPath, maxUSGSListBytes, "", ErrUSGSNoAnswer, ErrUSGSNoAnswer)
	if err != nil {
		return nil, err
	}
	return parseVolcanoes(b, time.Now())
}

type usgsCam struct {
	Code      string `json:"webcamCode"`
	Name      string `json:"webcamName"`
	FAA       string `json:"faaInd"`
	HasImages string `json:"hasImages"`
	IsPublic  string `json:"isPublic"`
	LastImage int64  `json:"lastImageTimestamp"`
	Current   string `json:"currentImageUrl"`
	Medium    string `json:"currentMediumImageUrl"`
	Volcano   string `json:"vName"`
}

// The observatories, by where their cameras are.
const (
	avoName   = "Alaska Volcano Observatory"
	cvoName   = "Cascades Volcano Observatory"
	calvoName = "California Volcano Observatory"
	hvoName   = "Hawaiian Volcano Observatory"
)

// hawaii is the volcanoes the Hawaiian observatory watches.
var hawaii = map[string]bool{"Kilauea": true, "Mauna Loa": true, "Hualalai": true, "Mauna Kea": true}

// cascadesOregon is the start of a Cascades camera's name (after "CVO ")
// for the observatory's Oregon volcanoes; the rest are Washington's. On the
// list 2026-12-10: Adams, Baker, Glacier, Rainier, St. Helens (WA); Crater,
// Hood, Three Sisters (OR).
var cascadesOregon = []string{"Hood", "Crater", "Three Sisters", "Newberry", "Jefferson"}

// observatory is who runs a camera and its state. The Cascades' and
// California's names lead with the observatory ("CVO St. Helens …",
// "CalVO Shasta …"); Hawaii's are known by volcano; the rest are Alaska's.
func observatory(name, volcano string) (state, agency string) {
	switch {
	case strings.HasPrefix(name, "CalVO "):
		return "CA", calvoName
	case strings.HasPrefix(name, "CVO "):
		rest := strings.TrimPrefix(name, "CVO ")
		for _, p := range cascadesOregon {
			if strings.HasPrefix(rest, p) {
				return "OR", cvoName
			}
		}
		return "WA", cvoName
	case hawaii[volcano]:
		return "HI", hvoName
	}
	return "AK", avoName
}

func parseVolcanoes(b []byte, now time.Time) ([]Cam, error) {
	var resp struct {
		Webcams []usgsCam `json:"webcams"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return nil, fmt.Errorf("%w: an answer Hespera couldn't read", ErrUSGSNoAnswer)
	}
	var out []Cam
	seen := map[string]bool{}
	for _, u := range resp.Webcams {
		name := strings.TrimSpace(u.Name)
		if u.FAA == "Y" || u.HasImages != "Y" || strings.EqualFold(u.IsPublic, "N") ||
			!ValidCode(u.Code) || seen[u.Code] || name == "" ||
			now.Sub(time.Unix(u.LastImage, 0)) > FreshFor {
			continue
		}
		volcano := volcanoOf(u)
		// A camera with no volcano is a village or airport camera whose
		// owner neither list names (karluk-S, nikiski-E): not the USGS's to
		// credit.
		if volcano == "" {
			continue
		}
		img := pinnedPicture(u.Current, USGSHost)
		if img == "" {
			continue
		}
		seen[u.Code] = true
		cam := Cam{
			Source: "volcanoes", ID: u.Code, Title: volcanoTitle(name, u.Code, volcano),
			Park: volcano, Group: volcano, Image: img, PageURL: VolcanoesURL,
			Photo: pinnedPicture(u.Medium, USGSHost),
		}
		cam.States, cam.Agency = observatory(name, volcano)
		if cam.Photo == "" {
			cam.Photo = img
		}
		out = append(out, cam)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

// volcanoOf is the camera's volcano: the list's, else the name before " ["
// ("Edgecumbe [EDNW, 1201 ft]").
func volcanoOf(u usgsCam) string {
	if v := strings.TrimSpace(u.Volcano); v != "" {
		return v
	}
	if i := strings.Index(u.Name, " ["); i > 0 {
		return strings.TrimSpace(u.Name[:i])
	}
	return ""
}

// volcanoTitle is a name a person can read. The Cascades' and California's
// names lead with the observatory ("CVO St. Helens (JRO, Dome)"); some
// Hawaiian cameras are named only by their code ("kilauea-b1-cam"), which
// becomes "Kilauea (B1)".
func volcanoTitle(name, code, volcano string) string {
	name = strings.TrimPrefix(strings.TrimPrefix(name, "CVO "), "CalVO ")
	if name != code {
		return name
	}
	drop := map[string]bool{"cam": true}
	for _, w := range strings.Fields(strings.ToLower(volcano)) {
		drop[w] = true
	}
	var rest []string
	for _, p := range strings.FieldsFunc(code, func(r rune) bool { return r == '-' || r == '_' }) {
		if !drop[strings.ToLower(p)] {
			rest = append(rest, strings.ToUpper(p))
		}
	}
	if len(rest) == 0 {
		return volcano
	}
	return volcano + " (" + strings.Join(rest, " ") + ")"
}
