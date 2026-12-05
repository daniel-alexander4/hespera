// Package openmovies is Movies → Free movies' catalog: the Blender
// Foundation's open movies, released under Creative Commons Attribution, each
// pinned to one file on the Internet Archive by name, size and SHA-1. The list
// is fixed in the binary, so nothing is searched and an add can only ever fetch
// one of these files. Rules: internal/openmovies/CLAUDE.md.
package openmovies

import (
	"path"
	"strconv"

	"hespera/internal/iarchive"
)

// Folder is where the films go inside the Movies library.
const Folder = "Blender"

// MaxBytes caps one film's download; the largest pinned file is 855 MB.
const MaxBytes = 2 << 30

// Film is one open movie and the archive.org file Hespera downloads for it.
type Film struct {
	Title   string
	Year    int
	TMDBID  int
	Minutes int
	Credit  string
	// Licence is the short name shown on the card; LicenceURL its deed.
	Licence, LicenceURL string
	// ArchiveID and File name the file; Size and SHA1 are archive.org's own
	// figures for it (Dec 2026), checked after the download.
	ArchiveID, File string
	Size            int64
	SHA1            string
}

// Films is the catalog, oldest first. Each file is the best h.264 copy on the
// archive (Elephants Dream has no HD h.264 there, so its 1080p AVI is used and
// transcoded at play), and the TMDB id is the film's own (search, Dec 2026).
var Films = []Film{
	{
		Title: "Elephants Dream", Year: 2006, TMDBID: 9761, Minutes: 11,
		Credit: "Orange Open Movie Project, Blender Foundation", Licence: "CC BY 3.0",
		LicenceURL: "https://creativecommons.org/licenses/by/3.0/",
		ArchiveID:  "ElephantsDream", File: "ed_hd.avi",
		Size: 854537054, SHA1: "5cea10562b8e4a434f1562d6410424746d721537",
	},
	{
		Title: "Big Buck Bunny", Year: 2008, TMDBID: 10378, Minutes: 10,
		Credit: "Blender Foundation", Licence: "CC BY 3.0",
		LicenceURL: "https://creativecommons.org/licenses/by/3.0/",
		ArchiveID:  "BigBuckBunnyFULLHD60FPS", File: "Big Buck Bunny - FULL HD 60FPS.mp4",
		Size: 339489735, SHA1: "b9c7e9a7e30b6506e16cfe0412314126308956e9",
	},
	{
		Title: "Sintel", Year: 2010, TMDBID: 45745, Minutes: 15,
		Credit: "Blender Foundation", Licence: "CC BY 3.0",
		LicenceURL: "https://creativecommons.org/licenses/by/3.0/",
		ArchiveID:  "Sintel", File: "sintel-2048-stereo.mp4",
		Size: 282690045, SHA1: "3d228eed0cbcb817cf9b712010eb730d01f3d173",
	},
	{
		Title: "Tears of Steel", Year: 2012, TMDBID: 133701, Minutes: 12,
		Credit: "Blender Foundation", Licence: "CC BY 3.0",
		LicenceURL: "https://creativecommons.org/licenses/by/3.0/",
		ArchiveID:  "Tears-of-Steel", File: "tears_of_steel_720p.mov",
		Size: 372178639, SHA1: "ac2bc0a7e96e80ac71d7ad15586fe335c437d3f2",
	},
	{
		Title: "Cosmos Laundromat", Year: 2015, TMDBID: 358332, Minutes: 12,
		Credit: "Blender Foundation", Licence: "CC BY 4.0",
		LicenceURL: "https://creativecommons.org/licenses/by/4.0/",
		ArchiveID:  "CosmosLaundromatFirstCycle", File: "Cosmos Laundromat - First Cycle (1080p).mp4",
		Size: 220087570, SHA1: "25c14461f067643515e93f1b89558c8aa78a74c1",
	},
}

// ByID is the film whose archive identifier is id.
func ByID(id string) (Film, bool) {
	for _, f := range Films {
		if f.ArchiveID == id {
			return f, true
		}
	}
	return Film{}, false
}

// FileName is "<Title> (<Year>)<ext>", which the movie scanner reads as the
// film's title and year.
func (f Film) FileName() string {
	return f.Title + " (" + strconv.Itoa(f.Year) + ")" + path.Ext(f.File)
}

// Poster is the archive item's own picture.
func (f Film) Poster() string { return iarchive.CoverURL(f.ArchiveID) }

// DetailsURL is the film's page on the Internet Archive.
func (f Film) DetailsURL() string { return iarchive.DetailsURL(f.ArchiveID) }

// SizeMB is the download size in megabytes.
func (f Film) SizeMB() int64 { return f.Size >> 20 }
