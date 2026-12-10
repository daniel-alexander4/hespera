package web

import (
	"io/fs"
	"strings"
	"testing"

	hespera "hespera"
)

// Classic films, Archive films and Soundies show the archive's picture of the
// film, a 180x124 frame. In the square album box it was blown up and had its
// sides cut off, so film cards take the frame's own shape and show it whole.
func TestFilmCardsTakeTheFramesShape(t *testing.T) {
	b, err := fs.ReadFile(hespera.WebFS(), "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		".film-card .band-album-art { aspect-ratio: 180 / 124; }",
		".film-card .band-album-art img { object-fit: contain;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// The film rule must come after the free card's cover rule, which it
	// overrides at the same specificity.
	if strings.Index(css, ".film-card .band-album-art img") < strings.Index(css, ".free-card .band-album-art img") {
		t.Error("the film card's rule comes before .free-card's, which then wins")
	}
}
