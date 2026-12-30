package webcams

// Where a road camera is: the town it stands in and the freeway exit it is
// near, worked out from its position. Position is the one fact all three
// states give for every camera; Caltrans's own nearbyPlace named the city a
// camera is in or nearest for only 2,503 of 3,458 (2026-12-29). Both tables
// are in the binary (gen/gen.py makes them) and nothing here uses the network.
// Locate runs once per list fetch, never on a page view.

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed places.bin.gz
var placesGz []byte

// exitsCSV is OpenStreetMap data under the ODbL: any page showing an exit
// credits it (ExitCredit), and third_party/openstreetmap/NOTICE travels with it.
//
//go:embed exits.csv
var exitsCSV string

// ExitCredit is the credit OpenStreetMap's licence asks for wherever its exit
// numbers are shown, ExitCreditURL where it leads.
const (
	ExitCredit    = "Exit numbers © OpenStreetMap contributors"
	ExitCreditURL = "https://www.openstreetmap.org/copyright"
)

const (
	placeScale = 10000 // gen.py's SCALE
	// cityMiles: a camera this near an incorporated city is that city's, even
	// inside a smaller named community (Cedar Mill is Portland, Tutuilla is
	// Pendleton).
	cityMiles = 5
	// placeMiles is as far as a camera may be from the place it is filed
	// under; past it the position is taken for a mistake.
	placeMiles = 60
	// exitMiles is as far as a camera may be from its exit.
	exitMiles = 0.5
	milesLat  = 69.05
	milesLon  = 69.17 // at the equator
)

type xy struct{ x, y float64 } // longitude, latitude

// place is one Census place: a city or town, or a named community.
type place struct {
	name, state string
	city        bool
	min, max    xy
	rings       [][]xy
}

type exit struct {
	num int
	at  xy
}

// gazetteer is both tables, read for one Locate and dropped after it: they
// are wanted once a week.
type gazetteer struct {
	places []place
	exits  map[string][]exit // by road number (roadNumber)
}

func loadGazetteer() (*gazetteer, error) {
	ps, err := readPlaces(placesGz)
	if err != nil {
		return nil, fmt.Errorf("places: %w", err)
	}
	es, err := readExits(exitsCSV)
	if err != nil {
		return nil, fmt.Errorf("exits: %w", err)
	}
	return &gazetteer{places: ps, exits: es}, nil
}

func readPlaces(gz []byte) ([]place, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	bad := errors.New("damaged")
	r := bytes.NewReader(b)
	var out []place
	for r.Len() > 0 {
		at := len(b) - r.Len()
		n := bytes.IndexByte(b[at:], 0)
		if n < 0 || at+n+4 > len(b) {
			return nil, bad
		}
		p := place{name: string(b[at : at+n]), state: string(b[at+n+1 : at+n+3]), city: b[at+n+3] == 1,
			min: xy{math.Inf(1), math.Inf(1)}, max: xy{math.Inf(-1), math.Inf(-1)}}
		if _, err := r.Seek(int64(n+4), io.SeekCurrent); err != nil {
			return nil, err
		}
		rings, err := binary.ReadUvarint(r)
		if err != nil || rings > uint64(r.Len()) {
			return nil, bad
		}
		for range rings {
			pts, err := binary.ReadUvarint(r)
			if err != nil || pts > uint64(r.Len()) {
				return nil, bad
			}
			ring := make([]xy, pts)
			var x, y int64
			for i := range ring {
				dx, err1 := binary.ReadVarint(r)
				dy, err2 := binary.ReadVarint(r)
				if err1 != nil || err2 != nil {
					return nil, bad
				}
				x, y = x+dx, y+dy
				q := xy{float64(x) / placeScale, float64(y) / placeScale}
				ring[i] = q
				p.min = xy{min(p.min.x, q.x), min(p.min.y, q.y)}
				p.max = xy{max(p.max.x, q.x), max(p.max.y, q.y)}
			}
			p.rings = append(p.rings, ring)
		}
		out = append(out, p)
	}
	return out, nil
}

func readExits(csv string) (map[string][]exit, error) {
	out := map[string][]exit{}
	for line := range strings.Lines(csv) {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) != 4 {
			return nil, fmt.Errorf("bad line %q", line)
		}
		n, err1 := strconv.Atoi(f[1])
		lat, err2 := strconv.ParseFloat(f[2], 64)
		lon, err3 := strconv.ParseFloat(f[3], 64)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		out[f[0]] = append(out[f[0]], exit{n, xy{lon, lat}})
	}
	return out, nil
}

// miles turns a step in degrees at latitude lat into miles east and north. A
// flat map is right to well under 1% over the distances used here.
func miles(lat float64) (kx, ky float64) {
	return milesLon * math.Cos(lat*math.Pi/180), milesLat
}

// contains is whether q is inside p (even-odd, so a hole is outside).
func (p *place) contains(q xy) bool {
	in := false
	for _, r := range p.rings {
		for i := 1; i < len(r); i++ {
			a, b := r[i-1], r[i]
			if (a.y > q.y) != (b.y > q.y) && q.x < (b.x-a.x)*(q.y-a.y)/(b.y-a.y)+a.x {
				in = !in
			}
		}
	}
	return in
}

// within is how many miles q is from p, or limit when it is that far or more.
func (p *place) within(q xy, limit float64) float64 {
	kx, ky := miles(q.y)
	// The box first: most places are nowhere near.
	bx := max(p.min.x-q.x, 0, q.x-p.max.x) * kx
	by := max(p.min.y-q.y, 0, q.y-p.max.y) * ky
	if math.Hypot(bx, by) >= limit {
		return limit
	}
	if bx == 0 && by == 0 && p.contains(q) {
		return 0
	}
	best := limit
	for _, r := range p.rings {
		for i := 1; i < len(r); i++ {
			ax, ay := (r[i-1].x-q.x)*kx, (r[i-1].y-q.y)*ky
			dx, dy := (r[i].x-q.x)*kx-ax, (r[i].y-q.y)*ky-ay
			t := 0.0
			if l := dx*dx + dy*dy; l > 0 {
				t = max(0, min(1, -(ax*dx+ay*dy)/l))
			}
			best = min(best, math.Hypot(ax+t*dx, ay+t*dy))
		}
	}
	return best
}

// town is the place q is filed under: the city it is in or within cityMiles
// of, else the nearest place of any kind; nil when there is none near.
func (g *gazetteer) town(q xy) (p *place, dist float64) {
	nearest := func(limit float64, cities bool) (*place, float64) {
		var best *place
		for i := range g.places {
			c := &g.places[i]
			if cities && !c.city {
				continue
			}
			if d := c.within(q, limit); d < limit {
				if best, limit = c, d; d == 0 {
					break
				}
			}
		}
		return best, limit
	}
	if p, d := nearest(cityMiles, true); p != nil {
		return p, d
	}
	return nearest(placeMiles, false)
}

// roadNo is a road's number as gen.py's road_key writes it, a letter that is
// part of it kept: "I-5", "SR 18", "OR99E" → "5", "18", "99E".
var roadNo = regexp.MustCompile(`^[A-Za-z]+[ -]?(\d+[A-Z]?)$`)

// exitNear is the number of the nearest exit on road within exitMiles of q, 0
// when there is none. Only that road's own exits count: where two freeways
// cross, the other's may be nearer. Roads are matched by number alone, since
// a freeway changes its prefix along the way (I-210 is signed CA 210 east of
// Glendora) and no two roads within half a mile share one.
func (g *gazetteer) exitNear(road string, q xy) int {
	m := roadNo.FindStringSubmatch(road)
	if m == nil {
		return 0
	}
	kx, ky := miles(q.y)
	best, num := exitMiles, 0
	for _, e := range g.exits[m[1]] {
		if d := math.Hypot((e.at.x-q.x)*kx, (e.at.y-q.y)*ky); d <= best {
			best, num = d, e.num
		}
	}
	return num
}

// Located counts what Locate did: cameras inside their town, cameras filed
// under one nearby, cameras with no town, and cameras given an exit.
type Located struct{ InTown, Nearest, None, Exits int }

// Locate is one state's road cameras with each one's Town and Exit set from
// its position, in road order. A town in another state says so ("Vancouver,
// Washington" on Oregon's list). A camera with no usable position gets
// neither, and is still listed.
func Locate(cams []Cam, state string) ([]Cam, Located, error) {
	var n Located
	out := slices.Clone(cams)
	g, err := loadGazetteer()
	if err != nil {
		n.None = len(out)
		return out, n, err
	}
	for i := range out {
		c := &out[i]
		c.Town, c.Exit = "", 0
		q := xy{c.Lon, c.Lat}
		var p *place
		var d float64
		if c.Lat != 0 && c.Lon != 0 {
			p, d = g.town(q)
		}
		if p == nil {
			n.None++
			continue
		}
		c.Town = p.name
		if p.state != state {
			c.Town += ", " + StateName(p.state)
		}
		if d == 0 {
			n.InTown++
		} else {
			n.Nearest++
		}
		if c.Exit = g.exitNear(c.Group, q); c.Exit > 0 {
			n.Exits++
		}
	}
	sortRoads(out)
	return out, n, nil
}
