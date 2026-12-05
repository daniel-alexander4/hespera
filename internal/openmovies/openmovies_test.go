package openmovies

import (
	"path/filepath"
	"regexp"
	"testing"

	"hespera/internal/iarchive"
	"hespera/internal/moviescan"
)

var sha1Hex = regexp.MustCompile(`^[0-9a-f]{40}$`)

func TestEveryFilmIsPinnedAndParsesAsItsOwnTitle(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range Films {
		if !iarchive.ValidID(f.ArchiveID) || seen[f.ArchiveID] {
			t.Errorf("%s: archive id %q invalid or repeated", f.Title, f.ArchiveID)
		}
		seen[f.ArchiveID] = true
		if f.File == "" || f.Size <= 0 || f.Size > MaxBytes || !sha1Hex.MatchString(f.SHA1) {
			t.Errorf("%s: file not pinned (name %q, size %d, sha1 %q)", f.Title, f.File, f.Size, f.SHA1)
		}
		if f.TMDBID <= 0 || f.Credit == "" || f.Licence == "" || f.LicenceURL == "" {
			t.Errorf("%s: missing TMDB id, credit or licence", f.Title)
		}
		// The scanner must read the saved name back as this film, or the
		// add's match (and the next scan) would disagree with the catalog.
		root := "/m"
		id := moviescan.ParseMovie(filepath.Join(root, Folder, f.FileName()), root)
		if id == nil || id.Title != f.Title || id.Year != f.Year {
			t.Errorf("%s: %q parses as %+v", f.Title, f.FileName(), id)
		}
	}
	if _, ok := ByID("Sintel"); !ok {
		t.Fatal("ByID misses a pinned film")
	}
	if _, ok := ByID("someone_elses_item"); ok {
		t.Fatal("ByID accepted an id outside the list")
	}
}
