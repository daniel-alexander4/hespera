package web

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	hespera "hespera"
)

// The TV scale is 30% over the old 24px root (Dan, 2026-12-22: "way too
// small"), and the sizes app.css still writes in px get a TV rule 1.3x their
// own, so card art grows with the text. A px card size without its TV twin
// would read as shrinking beside the bigger text.
func TestTVScaleIsThirtyPercentLarger(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		`html[data-scale="tv"] { font-size: 31.2px;`,
		`html[data-scale="tv"] .main { max-width: 2600px; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// Each card size: the base rule's px value, and its TV rule at 1.3x.
	for _, c := range []struct{ base, tv string }{
		{`.card-grid {\s*display: grid;\s*grid-template-columns: repeat\(auto-fill, minmax\((\d+)px`, `html\[data-scale="tv"\] \.card-grid \{ grid-template-columns: repeat\(auto-fill, minmax\((\d+)px`},
		{`\.band-albums-grid \{\s*display: grid;\s*grid-template-columns: repeat\(auto-fill, minmax\((\d+)px`, `html\[data-scale="tv"\] \.band-albums-grid \{ grid-template-columns: repeat\(auto-fill, minmax\((\d+)px`},
		{`\.home-carousel-row > \.band-album-card \{\s*scroll-snap-align: start;\s*min-width: (\d+)px`, `html\[data-scale="tv"\] \.home-carousel-row > \.band-album-card \{ min-width: (\d+)px`},
		{`\.album-art-img \{\s*width: (\d+)px`, `html\[data-scale="tv"\] \.album-art-img \{ width: (\d+)px`},
	} {
		bm := regexp.MustCompile(c.base).FindStringSubmatch(css)
		tm := regexp.MustCompile(c.tv).FindStringSubmatch(css)
		if bm == nil || tm == nil {
			t.Errorf("rule pair not found: base %v tv %v (%s)", bm != nil, tm != nil, c.tv)
			continue
		}
		base, _ := strconv.Atoi(bm[1])
		tv, _ := strconv.Atoi(tm[1])
		if want := (base*13 + 5) / 10; tv != want {
			t.Errorf("%s: TV size %dpx, want %dpx (1.3 x %dpx)", c.tv, tv, want, base)
		}
	}
}
