package webcams

import (
	"math"
	"slices"
	"testing"
)

// Real cameras and their real positions (the states' lists, 2026-12-29).
func TestLocate(t *testing.T) {
	for _, c := range []struct {
		name, state, road string
		lat, lon          float64
		town              string
		exit              int
	}{
		{"in a city", "CA", "I-580", 37.82539, -122.27291, "Oakland", 19},
		{"in a city, by a road with no exits", "CA", "SR-84", 37.632761, -121.80197, "Livermore", 0},
		{"another state's city says so", "OR", "I-5", 45.6308, -122.6650, "Vancouver, Washington", 1},
		{"the same city on its own state's list", "WA", "I-5", 45.6308, -122.6650, "Vancouver", 1},
		{"no position", "CA", "I-580", 0, 0, "", 0},
		{"out at sea", "CA", "SR-1", 35.0, -130.0, "", 0},
		{"no numbered road", "OR", "City streets", 45.6308, -122.6650, "Vancouver, Washington", 0},
	} {
		got, _, err := Locate([]Cam{{Group: c.road, Lat: c.lat, Lon: c.lon}}, c.state)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Town != c.town || got[0].Exit != c.exit {
			t.Errorf("%s: %q exit %d, want %q exit %d", c.name, got[0].Town, got[0].Exit, c.town, c.exit)
		}
	}
}

func TestLocateCounts(t *testing.T) {
	in := []Cam{
		{ID: "a", Group: "I-580", Lat: 37.82539, Lon: -122.27291},
		{ID: "b", Group: "I-580"},
		{ID: "c", Group: "I-15", Lat: 35.40, Lon: -115.70}, // the desert past Baker
	}
	got, n, err := Locate(in, "CA")
	if err != nil || len(got) != 3 || n != (Located{InTown: 1, Nearest: 1, None: 1, Exits: 1}) {
		t.Fatalf("%+v %v of %d", n, err, len(got))
	}
	// Placed, the list is in its new order: by road, a road's exits first.
	in = []Cam{in[1], in[0]}
	if got, _, _ := Locate(in, "CA"); got[0].ID != "a" {
		t.Fatalf("%s is first on I-580, not the camera at its exit", got[0].ID)
	}
	if in[1].Town != "" {
		t.Fatal("the caller's list was changed")
	}
}

// square is a place that is a box of degrees.
func square(name string, city bool, x0, y0, x1, y1 float64) place {
	return place{name: name, state: "CA", city: city, min: xy{x0, y0}, max: xy{x1, y1},
		rings: [][]xy{{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}, {x0, y0}}}}
}

// A camera in a small community beside a city is the city's; far from any
// city it is the community's.
func TestTownPrefersACityNearby(t *testing.T) {
	g := &gazetteer{places: []place{
		square("Community", false, 0.02, 0, 0.2, 0.01),
		square("City", true, 0, 0, 0.02, 0.01),
	}}
	for _, c := range []struct {
		x    float64
		want string
	}{{0.01, "City"}, {0.05, "City"}, {0.15, "Community"}, {0.5, "Community"}} {
		if p, _ := g.town(xy{c.x, 0.005}); p == nil || p.name != c.want {
			t.Errorf("at %v: %+v, want %s", c.x, p, c.want)
		}
	}
	if p, _ := g.town(xy{5, 0}); p != nil {
		t.Errorf("a point 300 miles off is in %s", p.name)
	}
}

func TestPlaceHoleIsOutside(t *testing.T) {
	p := square("Ring", true, 0, 0, 0.3, 0.3)
	p.rings = append(p.rings, []xy{{0.1, 0.1}, {0.2, 0.1}, {0.2, 0.2}, {0.1, 0.2}, {0.1, 0.1}})
	if !p.contains(xy{0.05, 0.05}) || p.contains(xy{0.15, 0.15}) {
		t.Fatal("the hole")
	}
	// The hole's middle is 0.05 degrees from its edge.
	if d := p.within(xy{0.15, 0.15}, 60); math.Abs(d-0.05*milesLat) > 0.02 {
		t.Fatalf("distance %v", d)
	}
}

// Where two freeways cross, the other one's exit may be nearer: only the
// camera's own road counts, and only within half a mile.
func TestExitIsOnTheCamerasOwnRoad(t *testing.T) {
	g := &gazetteer{exits: map[string][]exit{
		"5":   {{10, xy{0, 0.006}}, {11, xy{0, 0.1}}},
		"99E": {{77, xy{0, 0}}},
		"90":  {{2, xy{0, 0.0001}}},
	}}
	for _, c := range []struct {
		road string
		y    float64
		want int
	}{{"I-5", 0, 10}, {"I 90", 0, 2}, {"SR-5", 0, 10}, {"OR99E", 0, 77}, {"OR99", 0, 0}, {"I-5", 0.02, 0}, {"I-5", 0.095, 11}, {"Other", 0, 0}, {"I-7", 0, 0}} {
		if got := g.exitNear(c.road, xy{0, c.y}); got != c.want {
			t.Errorf("%s at %v: exit %d, want %d", c.road, c.y, got, c.want)
		}
	}
}

// A folder is a name, so no two places in a state may share one; and the
// tables hold what the pages rely on.
func TestGazetteer(t *testing.T) {
	g, err := loadGazetteer()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	cities := map[string]int{}
	for _, p := range g.places {
		k := p.name + ", " + p.state
		if seen[k] || p.name == "" || len(p.rings) == 0 || StateName(p.state) == p.state {
			t.Fatalf("place %q", k)
		}
		seen[k] = true
		if p.city {
			cities[p.state]++
		}
	}
	// California has 482 cities, Oregon 241, Washington 281; the files leave
	// out none.
	if cities["CA"] < 480 || cities["OR"] < 240 || cities["WA"] < 280 || !seen["Ventura, CA"] || !seen["Paso Robles, CA"] {
		t.Fatalf("cities %v", cities)
	}
	for _, road := range []string{"5", "90", "101", "405", "580", "99E"} {
		if len(g.exits[road]) == 0 {
			t.Fatalf("road %s has no exits", road)
		}
	}
	if _, err := readPlaces(placesGz[:len(placesGz)/2]); err == nil {
		t.Fatal("half a file read whole")
	}
}

func TestSortRoadsAlongARoad(t *testing.T) {
	cams := []Cam{
		{ID: "none10", Group: "I-5", Title: "Mile 10"},
		{ID: "none9", Group: "I-5", Title: "Mile 9"},
		{ID: "mp30", Group: "I-5", Title: "A", Mile: 30},
		{ID: "mp4", Group: "I-5", Title: "Z", Mile: 4},
		{ID: "x12", Group: "I-5", Title: "A", Exit: 12},
		{ID: "x2", Group: "I-5", Title: "B", Exit: 2},
		{ID: "sr", Group: "SR 9", Title: "A", Exit: 1},
	}
	sortRoads(cams)
	var got []string
	for _, c := range cams {
		got = append(got, c.ID)
	}
	if want := []string{"x2", "x12", "mp4", "mp30", "none9", "none10", "sr"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}
