package web

import (
	"io/fs"
	"strings"
	"testing"

	hespera "hespera"
)

// The hidden attribute must always hide. The browser's own
// [hidden]{display:none} loses to any class that sets display; the player's
// seek-bar preview (.media-scrub-preview, display:flex) then stayed on screen
// after the mouse left the bar, until the whole overlay faded.
func TestHiddenAttributeAlwaysHides(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "[hidden] { display: none !important; }") {
		t.Fatal("app.css lost the global [hidden] rule; a class with a display value will show hidden elements again")
	}
}
