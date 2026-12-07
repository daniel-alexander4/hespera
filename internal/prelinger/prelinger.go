// Package prelinger is TV → Free shows' view of the Prelinger Archives:
// Rick Prelinger's collection of advertising, educational, industrial and
// amateur films, the ones marked public domain, found and fetched through
// internal/iarchive (its rules apply). Every film added joins one local show
// in TV, ordered by year. Rules: CLAUDE.md beside this file.
package prelinger

import (
	"context"
	"errors"
	"io"
	"strings"

	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
)

// Filter is the collection's public-domain films: 1,876 of its 10,580
// items on 2026-12-05. The licence is the curator's label on the
// collection's own items, not an uploader's claim about somebody else's film.
const Filter = `collection:(prelinger) AND licenseurl:*publicdomain* AND mediatype:(movies)`

// Folder is where films go in the TV library, and ShowName the local show
// they all join. CollectionID is the collection's own archive item, whose
// picture is that show's poster: the show is the whole collection, not
// whichever film was added first.
const (
	Folder       = "Prelinger Archives"
	ShowName     = "Prelinger Archives"
	CollectionID = "prelinger"
)

// MaxFilmBytes caps one film's download. The H.264 copies measured were
// 60–120 MB for ten to twenty minutes.
const MaxFilmBytes int64 = 2 << 30

// ErrNoVideo says the item has no copy a browser can play.
var ErrNoVideo = errors.New("this film has no copy Hespera can play")

// Film is one film on the archive.
type Film struct {
	ID, Title, Year, Runtime string
	Downloads                int64
}

func fromDoc(d iarchive.Doc) Film {
	f := Film{ID: d.ID, Title: d.Title, Runtime: d.Runtime, Downloads: d.Downloads}
	if y := strings.TrimSpace(d.Year); len(y) >= 4 && isDigits(y[:4]) {
		f.Year = y[:4]
	}
	return f
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// Cover is the archive's picture for the film.
func (f Film) Cover() string { return iarchive.CoverURL(f.ID) }

// FileName is the film's file name in Folder: its year first, so the show
// lists the films in the order they were made, then its title, then its
// identifier so two films of one title and year never share a file
// (tvscan.LocalEpisodeTitle drops the identifier from the episode's name).
func (f Film) FileName() string {
	name := f.Title
	if f.Year != "" {
		name = f.Year + " - " + f.Title
	}
	return gutenberg.SafeName(name, f.ID) + " [" + f.ID + "].mp4"
}

// playable is the archive's copies of a film that a browser plays as they
// are, best first: its H.264 MP4 (640×480 for the films measured), then its
// smaller 512 kb one. The uploaded originals are MPEG-2 or, for the "HiRes"
// edit, MPEG-4 Part 2 at 320×240 — both would be transcoded on every play.
var playable = []struct{ suffix, format string }{
	{".mp4", "h.264"},
	{"_512kb.mp4", "512Kb MPEG4"},
}

// PickFile is the copy of film id to download.
func PickFile(id string, files []iarchive.File) (iarchive.File, error) {
	for _, p := range playable {
		for _, f := range files {
			if f.Name == id+p.suffix && f.Format == p.format && f.Size > 0 && f.SHA1 != "" {
				return f, nil
			}
		}
	}
	return iarchive.File{}, ErrNoVideo
}

// Client finds the Prelinger Archives' public-domain films and fetches them.
type Client struct {
	IA *iarchive.Client
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client { return &Client{IA: iarchive.NewClient(userAgent)} }

// Search is page page (from 1) of the films whose title holds q's words —
// all of them when q has none — n to a page, with how many match. sort is an
// iarchive.SortParam value; "" is most watched first.
func (c *Client) Search(ctx context.Context, q, sort string, n, page int) ([]Film, int, error) {
	docs, total, err := c.IA.SearchSorted(ctx, Filter, iarchive.Terms(q), sort, n, page)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Film, 0, len(docs))
	for _, d := range docs {
		out = append(out, fromDoc(d))
	}
	return out, total, nil
}

// Lookup finds the film with identifier id among the public-domain films;
// ok is false for any other item.
func (c *Client) Lookup(ctx context.Context, id string) (Film, bool, error) {
	d, ok, err := c.IA.Lookup(ctx, Filter, id)
	return fromDoc(d), ok, err
}

// Files lists the film's files.
func (c *Client) Files(ctx context.Context, id string) ([]iarchive.File, error) {
	return c.IA.Files(ctx, id)
}

// Download copies one of the film's files into w.
func (c *Client) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	return c.IA.Download(ctx, id, name, w, max)
}
