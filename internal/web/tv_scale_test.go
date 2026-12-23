package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	hespera "hespera"
)

// Every scale is the layout's root size times this browser's size step
// (--ui-size, Settings → This screen), and the sizes app.css still writes in px
// multiply by --px-scale: the size step, and 1.3x more on the TV (Dan,
// 2026-12-22: "way too small" → 30% over the old 24px root). So card art grows
// with the text at every size. A per-scale px copy (html[data-scale="tv"] .x
// { width: 364px }) would ignore the size step and is refused here.
func TestScreenSizeScalesEverything(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		"--px-scale: var(--ui-size, 1);\n  font-size: calc(14px * var(--ui-size, 1));",
		`html[data-scale="large"] { font-size: calc(18px * var(--ui-size, 1)); }`,
		"--px-scale: calc(1.3 * var(--ui-size, 1));\n  font-size: calc(31.2px * var(--ui-size, 1));",
		`html[data-scale="tv"] .main { max-width: calc(2600px * var(--ui-size, 1)); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// The px sizes that matter at a distance: each multiplies by --px-scale in
	// its own rule, and none has a per-scale copy.
	for _, c := range []struct{ sel, decl string }{
		{".card-grid", "minmax(calc(220px * var(--px-scale, 1)), 1fr)"},
		{".band-albums-grid", "minmax(calc(130px * var(--px-scale, 1)), 1fr)"},
		{".home-carousel-row > .band-album-card", "min-width: calc(130px * var(--px-scale, 1));"},
		{".home-carousel-row > .band-album-card", "max-width: calc(160px * var(--px-scale, 1));"},
		{".album-art-img", "width: calc(280px * var(--px-scale, 1));"},
		{".album", "grid-template-columns: calc(280px * var(--px-scale, 1)) 1fr;"},
		{".artist-header-img", "width: calc(160px * var(--px-scale, 1));"},
		{".media-scrubber", "height: calc(14px * var(--px-scale, 1));"},
		{".media-scrubber-thumb", "width: calc(13px * var(--px-scale, 1));"},
		{".tv-volume", "width: calc(80px * var(--px-scale, 1));"},
		{".podcast-cover", "width: calc(180px * var(--px-scale, 1)); height: calc(180px * var(--px-scale, 1));"},
	} {
		re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(c.sel) + ` \{[^}]*` + regexp.QuoteMeta(c.decl))
		if !re.MatchString(css) {
			t.Errorf("%s does not scale: want %q in its rule", c.sel, c.decl)
		}
		if strings.Contains(css, `html[data-scale="tv"] `+c.sel+` {`) {
			t.Errorf("%s has a TV-only copy, which the size step cannot reach", c.sel)
		}
	}
}
