package webcams

import (
	"os"
	"testing"
	"time"
)

// usgsNow is just after the newest picture in testdata/usgs-webcams.json,
// trimmed from the USGS mirror's list of 2026-12-10.
var usgsNow = time.Unix(1796908875, 0).Add(time.Hour)

func TestParseVolcanoes(t *testing.T) {
	b, err := os.ReadFile("testdata/usgs-webcams.json")
	if err != nil {
		t.Fatal(err)
	}
	cams, err := parseVolcanoes(b, usgsNow)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Cam{}
	var order []string
	for _, c := range cams {
		got[c.ID] = c
		order = append(order, c.ID)
	}
	// In: Akutan, Edgecumbe (volcano from the name), two Kilauea, St. Helens.
	// Out: the FAA's anchorPoint-N, karluk-S (no volcano, no owner named),
	// shasta-snowcrest (no picture in a week), a picture off the USGS host,
	// and the repeated akutan_aksd.
	want := []string{"akutan_aksd", "edgecumbe_ednw", "kilauea-b1-cam", "kilauea-kw-cam", "msh-dome"}
	if len(order) != len(want) {
		t.Fatalf("cams = %v, want %v", order, want)
	}
	for i, id := range want {
		if order[i] != id {
			t.Fatalf("order = %v, want %v (by volcano, then name)", order, want)
		}
	}
	a := got["akutan_aksd"]
	if a.Title != "Akutan [AKS, 720 ft]" || a.Group != "Akutan" || a.Park != "Akutan" || a.States != "AK" ||
		a.Agency != avoName || a.Source != "volcanoes" {
		t.Errorf("akutan = %+v", a)
	}
	if a.Image != "https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/akutan_aksd/current.jpg" ||
		a.Photo != "https://avo-volcview.wr.usgs.gov/ashcam-api/images/webcams/akutan_aksd/current-medium.jpg" {
		t.Errorf("akutan pictures = %q, %q", a.Image, a.Photo)
	}
	if e := got["edgecumbe_ednw"]; e.Group != "Edgecumbe" {
		t.Errorf("edgecumbe group = %q, want the name before ' ['", e.Group)
	}
	if k := got["kilauea-b1-cam"]; k.Title != "Kilauea (B1)" || k.States != "HI" || k.Agency != hvoName {
		t.Errorf("kilauea-b1 = %+v", k)
	}
	if k := got["kilauea-kw-cam"]; k.Title != "Kilauea - KW Cam" {
		t.Errorf("kilauea-kw title = %q, want the list's own name", k.Title)
	}
	if m := got["msh-dome"]; m.Title != "St. Helens (JRO, Dome)" || m.States != "WA" || m.Agency != cvoName {
		t.Errorf("msh-dome = %+v", m)
	}
}

func TestObservatory(t *testing.T) {
	for _, tc := range []struct{ name, volcano, state, agency string }{
		{"CVO Hood (Timberline)", "Mount Hood", "OR", cvoName},
		{"CVO Three Sisters (South)", "Three Sisters", "OR", cvoName},
		{"CVO Rainier (PR01, Puyallup)", "Mount Rainier", "WA", cvoName},
		{"CalVO Shasta (Snowcrest, West)", "Shasta", "CA", calvoName},
		{"Mauna Loa - MLcam", "Mauna Loa", "HI", hvoName},
		{"Akutan [AKS, 720 ft]", "Akutan", "AK", avoName},
	} {
		s, a := observatory(tc.name, tc.volcano)
		if s != tc.state || a != tc.agency {
			t.Errorf("observatory(%q) = %s, %s; want %s, %s", tc.name, s, a, tc.state, tc.agency)
		}
	}
}

func TestVolcanoTitle(t *testing.T) {
	for _, tc := range []struct{ name, code, volcano, want string }{
		{"kilauea-b1-cam", "kilauea-b1-cam", "Kilauea", "Kilauea (B1)"},
		{"mauna-loa-mk2-cam", "mauna-loa-mk2-cam", "Mauna Loa", "Mauna Loa (MK2)"},
		{"kilauea-cam", "kilauea-cam", "Kilauea", "Kilauea"},
		{"CalVO Shasta (Snowcrest, West)", "shasta-snowcrest", "Shasta", "Shasta (Snowcrest, West)"},
	} {
		if got := volcanoTitle(tc.name, tc.code, tc.volcano); got != tc.want {
			t.Errorf("volcanoTitle(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
