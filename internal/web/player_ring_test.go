package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	hespera "hespera"
)

// The remote's ring on the players' controls has to be seen from across the
// room: a thick white ring, and a button filled white. The page-wide ring is
// a thin line in the same mauve as Play's edge and every switched-on button.
func TestPlayerControlsShowTheRing(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	// has reports whether a rule listing the selector sets the declaration.
	has := func(selector, decl string) bool {
		for _, rule := range strings.Split(css, "}") {
			sel, body, _ := strings.Cut(rule, "{")
			for _, one := range strings.Split(sel, ",\n") {
				if strings.TrimSpace(one) == selector && strings.Contains(body, decl) {
					return true
				}
			}
		}
		return false
	}
	for _, c := range []struct{ selector, decl string }{
		{".media-overlay :focus-visible", "outline: 0.22rem solid #fff;"},
		{".media-upnext .btn:focus-visible", "outline: 0.22rem solid #fff;"},
		{".media-skip-btn:focus-visible", "outline: 0.22rem solid #fff;"},
		{".player-transport-body :is(.btn, input):focus-visible", "outline: 0.22rem solid #fff;"},
		{".media-overlay .btn:focus-visible", "background: #fff;"},
		{".media-upnext .btn:focus-visible", "background: #fff;"},
		{".player-transport-body .btn:focus-visible", "background: #fff;"},
		{".media-overlay [data-couch-engaged]:focus-visible", "outline-color: var(--accent);"},
		{".player-transport-body [data-couch-engaged]:focus-visible", "outline-color: var(--accent);"},
	} {
		if !has(c.selector, c.decl) {
			t.Errorf("app.css: %s doesn't set %q", c.selector, c.decl)
		}
	}
}
