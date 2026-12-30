package web

import (
	"io/fs"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	hespera "hespera"
)

type cssRule struct{ sel, body string }

// cssRules reads app.css without its comments, one entry per rule.
func cssRules(t *testing.T) []cssRule {
	t.Helper()
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	var out []cssRule
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		out = append(out, cssRule{strings.Join(strings.Fields(m[1]), " "), strings.Join(strings.Fields(m[2]), " ")})
	}
	return out
}

// On every page white means selected and the accent means on. The page-wide
// ring is thick and white, the buttons fill white under it, and that rule is
// after every button's own colours, or a later one would win.
func TestSelectedIsWhite(t *testing.T) {
	rules := cssRules(t)
	fill := -1
	ring := false
	for i, r := range rules {
		if r.sel == ":focus-visible" {
			ring = strings.Contains(r.body, "outline: 0.2rem solid var(--ring);")
		}
		if strings.HasPrefix(r.sel, ":is(.btn,") && strings.Contains(r.body, "background: var(--ring-fill);") {
			fill = i
		}
	}
	if !ring {
		t.Error("the page-wide ring is not 0.2rem of --ring")
	}
	if fill < 0 {
		t.Fatal("no rule fills the selected button with --ring-fill")
	}
	list, not, _ := strings.Cut(rules[fill].sel, "):focus-visible:not(")
	for _, c := range []string{".btn", ".util-btn", ".np-toggle", ".subtab", ".eq-preset", ".player-menu-item", ".webcam-pill", ".grid-pager-btn", ".media-skip-btn"} {
		if !strings.Contains(strings.TrimPrefix(list, ":is(")+",", c+",") {
			t.Errorf("%s doesn't turn white when selected", c)
		}
	}
	// What is on, and what deletes, keep their colour inside the ring.
	for _, c := range []string{".is-on", ".is-active", ".active", ".btn-danger", "[data-screen-layout]", "[data-screen-accent]"} {
		if !strings.Contains(not, c) {
			t.Errorf("a selected %s button loses its own colour", c)
		}
	}
	for _, r := range rules[fill+1:] {
		if strings.Contains(r.sel, ".btn") && !strings.Contains(r.sel, ".btn-danger") {
			t.Errorf("%q comes after the selected button's rule and can win over it", r.sel)
		}
	}
}

// The accent never says "selected" or "the mouse is here": that is what made a
// button look chosen when it wasn't. A control being adjusted is the one ring
// in the accent.
func TestAccentIsNotForFocusOrHover(t *testing.T) {
	for _, r := range cssRules(t) {
		if !strings.Contains(r.body, "var(--accent") {
			continue
		}
		for _, sel := range strings.Split(r.sel, ", ") {
			on := strings.Contains(sel, ".is-on") || strings.Contains(sel, "data-couch-engaged")
			if (strings.Contains(sel, ":hover") || strings.Contains(sel, ":focus")) && !on {
				t.Errorf("%q uses the accent: %s", sel, r.body)
			}
		}
		for _, sel := range []string{".btn-primary", ".card.card--free", ".btn", ".card"} {
			if r.sel == sel {
				t.Errorf("%q uses the accent though nothing is on: %s", sel, r.body)
			}
		}
	}
}

// Every colour Settings offers is one app.css has, each different, and every
// one app.css has is offered. Its text stays dark on the fill, so a colour has
// to be light.
func TestAccentChoices(t *testing.T) {
	colors := map[string]string{}
	seen := map[string]string{}
	for _, r := range cssRules(t) {
		m := regexp.MustCompile(`^\[data-accent="([a-z]+)"\]$`).FindStringSubmatch(r.sel)
		if m == nil {
			continue
		}
		c := regexp.MustCompile(`^--accent: (#[0-9a-f]{6});$`).FindStringSubmatch(r.body)
		if c == nil {
			t.Fatalf("%s: %q", r.sel, r.body)
		}
		if other := seen[c[1]]; other != "" {
			t.Errorf("%s and %s are the same colour", m[1], other)
		}
		colors[m[1]], seen[c[1]] = c[1], m[1]
	}
	b, err := fs.ReadFile(hespera.WebFS(), "templates/settings.html")
	if err != nil {
		t.Fatal(err)
	}
	offered := regexp.MustCompile(`data-screen-accent="([a-z]+)" aria-pressed="false"><span class="this-screen-swatch" data-accent="([a-z]+)">`).FindAllStringSubmatch(string(b), -1)
	if len(offered) != len(colors) || len(offered) != 7 {
		t.Errorf("Settings offers %d colours, app.css has %d, want 7 of each", len(offered), len(colors))
	}
	for _, o := range offered {
		if colors[o[1]] == "" || o[1] != o[2] {
			t.Errorf("Settings offers %q with a %q swatch; app.css has %q", o[1], o[2], colors[o[1]])
		}
	}
	if colors["mint"] == "" {
		t.Error("no mint")
	}
	for name, c := range colors {
		if ratio := contrast(t, c, "#1e1e2e"); ratio < 7 {
			t.Errorf("%s: dark text on it has contrast %.1f, want 7", name, ratio)
		}
	}
}

// contrast is the WCAG contrast ratio of two #rrggbb colours.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	lum := func(hex string) float64 {
		n, err := strconv.ParseUint(hex[1:], 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		ch := func(v uint64) float64 {
			c := float64(v&0xff) / 255
			if c <= 0.04045 {
				return c / 12.92
			}
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(n>>16) + 0.7152*ch(n>>8) + 0.0722*ch(n)
	}
	x, y := lum(a), lum(b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}
