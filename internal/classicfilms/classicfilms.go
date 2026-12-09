// Package classicfilms is Movies → Free movies' view of the Internet
// Archive's Feature Films collection: the full-length films marked public
// domain, found and fetched through internal/iarchive (its rules apply).
// An added film is an ordinary file in the Movies library, matched to TMDB
// like any other. Rules: CLAUDE.md beside this file.
package classicfilms

import (
	"context"
	"errors"
	"io"
	"strings"

	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
)

// Filter is the collection's films marked public domain: 7,667 of its
// 30,705 on 2026-12-08. Unlike the Prelinger Archives, the mark is the
// uploader's, not a curator's — see CLAUDE.md.
const Filter = `collection:(feature_films) AND licenseurl:*publicdomain* AND mediatype:(movies)`

// Folder is where films go in the Movies library. CollectionID is the
// collection's own archive item, linked from the page.
const (
	Folder       = "Classic Films"
	CollectionID = "feature_films"
)

// MaxFilmBytes caps one film's download. The H.264 copies measured were
// 0.4–0.85 GB for 70–110 minutes.
const MaxFilmBytes int64 = 4 << 30

var (
	// ErrNoVideo says the item has no copy a browser can play.
	ErrNoVideo = errors.New("this film has no copy Hespera can play")
	// ErrSeveralParts says the item holds more than one film or reel at the
	// best quality it has, so no one file is the film.
	ErrSeveralParts = errors.New("this item holds several films or parts, so it can't be added as one film")
)

// Film is one film on the archive.
type Film struct {
	ID, Title, Year, Runtime string
	Downloads                int64
}

func fromDoc(d iarchive.Doc) Film {
	f := Film{ID: d.ID, Title: strings.TrimSpace(d.Title), Runtime: d.Runtime, Downloads: d.Downloads}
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

// DetailsURL is the film's page on the archive, which states its licence.
func (f Film) DetailsURL() string { return "https://" + iarchive.Host + "/details/" + f.ID }

// FileName is the film's file name in Folder, "<Title> (<Year>).mp4", the
// shape the movie scanner reads a title and year from (a title that already
// ends in its own year doesn't get it twice). Two uploads of one film share a
// name, so a second add of the same film finds it already in the library.
func (f Film) FileName() string {
	name := f.Title
	if f.Year != "" {
		name = strings.TrimSpace(strings.TrimSuffix(name, "("+f.Year+")")) + " (" + f.Year + ")"
	}
	return gutenberg.SafeName(name, f.ID) + ".mp4"
}

// playable is the formats a browser plays as they are, best first, each
// only as an .mp4: the archive's H.264 copy, an uploaded MPEG-4 (H.264 in
// every one probed), then the archive's 240-line 512 kb copy. The other
// originals (MPEG-2, DivX, MPEG-1) would be transcoded on every play.
var playable = []string{"h.264", "MPEG4", "512Kb MPEG4"}

// PickFile is the copy of the film to download: the one file of the best
// playable format, with a size and a SHA-1. An item with more than one file
// at that format is a compilation or a film in reels (ErrSeveralParts).
func PickFile(files []iarchive.File) (iarchive.File, error) {
	for _, format := range playable {
		var found []iarchive.File
		for _, f := range files {
			if f.Format == format && strings.HasSuffix(strings.ToLower(f.Name), ".mp4") && f.Size > 0 && f.SHA1 != "" {
				found = append(found, f)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		default:
			return iarchive.File{}, ErrSeveralParts
		}
	}
	return iarchive.File{}, ErrNoVideo
}

// Client finds the public-domain feature films and fetches them.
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
