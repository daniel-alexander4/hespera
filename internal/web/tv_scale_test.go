package web

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	hespera "hespera"
)

// Every scale is the layout's root size times this browser's size step
// (--ui-size, Settings → This screen); the large and tv layouts also times
// --fit, this screen against 1920x1080, so each element keeps its share of the
// screen at any resolution (Dan, 2026-12-24: "keep that particular ratio across
// screen sizes"). The sizes app.css still writes in px multiply by --px-scale:
// the size step, 18/14 (the text's own ratio) on large and 1.8 on the TV, each
// times the fit. A per-scale px copy (html[data-scale="tv"] .x { width: 364px })
// would ignore the size step and the fit and is refused here, and so is a bare
// px size.
func TestScreenSizeScalesEverything(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		"--px-scale: var(--ui-size, 1);\n  font-size: calc(14px * var(--ui-size, 1));",
		"--px-scale: calc(1.2857 * var(--ui-size, 1) * var(--fit, 1));\n  font-size: calc(18px * var(--ui-size, 1) * var(--fit, 1));",
		"--px-scale: calc(1.8 * var(--ui-size, 1) * var(--fit, 1));\n  font-size: calc(31.2px * var(--ui-size, 1) * var(--fit, 1));",
		`html[data-scale="large"] .main { max-width: calc(1600px * var(--ui-size, 1) * var(--fit, 1)); }`,
		`html[data-scale="tv"] .main { max-width: calc(2600px * var(--ui-size, 1) * var(--fit, 1)); }`,
		".tv-player-page {\n  max-width: calc(1200px * var(--px-scale, 1));",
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
		{".album-art-img", "width: min(calc(280px * var(--px-scale, 1)), 40vh);"},
		{".album", "grid-template-columns: min(calc(280px * var(--px-scale, 1)), 40vh) 1fr;"},
		{".tv-backdrop", "max-width: min(calc(720px * var(--px-scale, 1)), 71.11vh);"},
		{".artist-header-img", "width: calc(160px * var(--px-scale, 1));"},
		{".media-scrubber", "height: calc(14px * var(--px-scale, 1));"},
		{".media-scrubber-thumb", "width: calc(13px * var(--px-scale, 1));"},
		{".row-thumb", "width: calc(40px * var(--px-scale, 1));"},
		{".row-thumb", "height: calc(40px * var(--px-scale, 1));"},
		// A slider is drawn at a fixed size unless zoomed, and its own lengths
		// are zoomed with it: each is divided back.
		{`input[type="range"]`, "zoom: var(--px-scale, 1);"},
		{`input[type="range"]`, "outline-width: calc(0.2rem / var(--px-scale, 1));"},
		{`input[type="range"]`, "outline-offset: calc(0.15rem / var(--px-scale, 1));"},
		{`input[type="range"][data-couch-engaged]`, "box-shadow: 0 0 calc(1rem / var(--px-scale, 1)) calc(0.2rem / var(--px-scale, 1)) var(--accent);"},
		{".tv-volume", "width: calc(5.7rem / var(--px-scale, 1));"},
		{".tv-controls-right .tv-volume", "width: calc(8rem / var(--px-scale, 1));"},
		{".tv-speed-range", "width: calc(5.7rem / var(--px-scale, 1));"},
		{`.eq-band input[type="range"]`, "width: calc(1.1rem / var(--px-scale, 1));"},
		{`.eq-band input[type="range"]`, "height: calc(6rem / var(--px-scale, 1));"},
		// A table row that can't break runs past the window at the TV's text.
		{".table .actions-cell > *", "display: inline-block;"},
		{".table code", "overflow-wrap: anywhere;"},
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

// No size is a bare px length: one would stay the same number of pixels on a
// 4K TV and a 720p one. Borders and hairlines (1-2px) and the scale roots
// themselves are the only px left outside calc(Npx * var(--px-scale, 1)).
// Media and container queries are exempt (their px is the window's).
func TestNoBarePxSizes(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	scaled := regexp.MustCompile(`calc\(-?[0-9.]+px \* var\(--(px-scale|ui-size), 1\)[^)]*\)`)
	prop := regexp.MustCompile(`(?:^|[{;\s])([a-z-]+)\s*:([^;{}]*)`)
	bare := regexp.MustCompile(`(^|[^0-9.])([0-9.]+)px`)
	sizeProp := regexp.MustCompile(`^(width|height|min-width|max-width|min-height|max-height|flex|flex-basis|gap|row-gap|column-gap|padding.*|margin.*|top|bottom|left|right|inset|font-size|grid-template-columns|grid-auto-columns|line-height)$`)
	for _, line := range strings.Split(css, ";") {
		for _, m := range prop.FindAllStringSubmatch(line+";", -1) {
			if !sizeProp.MatchString(m[1]) {
				continue
			}
			v := scaled.ReplaceAllString(m[2], "")
			for _, px := range bare.FindAllStringSubmatch(v, -1) {
				if px[2] == "0" || px[2] == "1" || px[2] == "2" {
					continue
				}
				t.Errorf("%s:%s has a bare %spx", m[1], strings.TrimSpace(m[2]), px[2])
			}
		}
	}
}

// No text is drawn smaller than 0.85rem: 11.9px on a monitor, about the 12px
// read comfortably at arm's length, and 26.5px on a 1080p TV, over the 24px a
// TV is read at from the couch. em sizes are floored with max(0.85rem, …) so
// they hold inside small parents too.
func TestNoTextUnderTheFloor(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	for _, m := range regexp.MustCompile(`font-size:\s*([^;}]+)`).FindAllStringSubmatch(css, -1) {
		v := strings.TrimSpace(m[1])
		if r := regexp.MustCompile(`^([0-9.]+)rem$`).FindStringSubmatch(v); r != nil && r[1] < "0.85" && strings.HasPrefix(r[1], "0.") {
			t.Errorf("font-size: %s is under 0.85rem", v)
		}
		if regexp.MustCompile(`^0\.[0-9]+em$`).MatchString(v) {
			t.Errorf("font-size: %s has no floor (write max(0.85rem, %s))", v, v)
		}
	}
}

// A size written in a template's style attribute can't be a bare px either.
func TestNoBarePxInTemplates(t *testing.T) {
	files, err := fs.Glob(hespera.WebFS(), "templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %d, %v", len(files), err)
	}
	style := regexp.MustCompile(`style="([^"]*)"`)
	size := regexp.MustCompile(`(?:^|[;\s])(?:min-|max-)?(?:width|height)\s*:\s*([0-9.]+)px`)
	for _, f := range files {
		b, err := fs.ReadFile(hespera.WebFS(), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range style.FindAllStringSubmatch(string(b), -1) {
			if size.MatchString(m[1]) {
				t.Errorf("%s: style=%q has a bare px size", f, m[1])
			}
		}
	}
}

// Without a picture the seek bar's preview is only the time, whose width
// follows the text size while media_player.js places a box of a fixed width:
// the time is centred on that box's middle.
func TestScrubPreviewCentredWithoutPicture(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(hespera.WebFS(), "static/"+name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	m := regexp.MustCompile(`const frameW = .*tpManifest\.width : (\d+);`).FindStringSubmatch(read("media_player.js"))
	if m == nil {
		t.Fatal("media_player.js no longer places a fixed-width box without a picture; the rule in app.css has nothing to match")
	}
	w, _ := strconv.Atoi(m[1])
	rule := regexp.MustCompile(`\.media-scrub-preview:has\(> \.media-scrub-preview-frame\[hidden\]\) \{([^}]*)\}`).FindStringSubmatch(read("app.css"))
	if rule == nil {
		t.Fatal("no rule for a preview without a picture")
	}
	for _, want := range []string{"width: 0;", "white-space: nowrap;", "transform: translateX(" + strconv.Itoa(w/2) + "px);"} {
		if !strings.Contains(rule[1], want) {
			t.Errorf("the rule lacks %q:%s", want, rule[1])
		}
	}
}
