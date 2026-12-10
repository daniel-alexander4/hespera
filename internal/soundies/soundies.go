// Package soundies is TV → Free shows' view of the Soundies (the 1940s
// jukebox music films) and the Snader Telescriptions that followed them in
// the early 1950s: the copies on the Internet Archive marked public domain,
// found and fetched through internal/iarchive (its rules apply). Every film
// added joins one local show in TV, ordered by year, the way Prelinger's do.
// Rules: CLAUDE.md beside this file.
package soundies

import (
	"context"
	"errors"
	"io"
	"strings"

	"hespera/internal/iarchive"
	"hespera/internal/prelinger"
)

// Filter is the archive's public-domain Soundies and Telescriptions: 41
// items on 2026-12-09, 35 of them the Prelinger collection's. The words are
// matched in the title or the subject only — anywhere else they pull in
// features and TV shows that merely mention a Soundie.
const Filter = `(title:(soundie OR soundies OR telescription OR telescriptions) OR subject:(soundie OR soundies OR telescription OR telescriptions)) AND licenseurl:*publicdomain* AND mediatype:(movies)`

// ShowName is the local show every film joins. CoverID is the archive item
// whose picture is that show's poster: there is no collection item of its
// own, so it is the best-known public-domain Soundie, never whichever film
// happened to be added first.
const (
	ShowName = "Soundies"
	CoverID  = "WhosYourHoot"
)

// MaxFilmBytes caps one film's download. The copies measured were 15–30 MB
// for two to three minutes; the longest item runs about six.
const MaxFilmBytes int64 = 1 << 30

// ErrNoVideo says the item has no copy a browser can play.
var ErrNoVideo = errors.New("this film has no copy Hespera can play")

// Film is one film on the archive. It is Prelinger's type: the same fields,
// the same year-first file name.
type Film = prelinger.Film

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

// playable is the formats a browser plays as they are, best first. Unlike
// Prelinger's, these items come from several uploaders and are named
// anything ("Ja-Da.ia.mp4", "hut_sut_song.mp4"), so the pick goes by format,
// never by name: the archive's H.264 derivative, its "h.264 IA" one, an
// uploaded MPEG4, then the 240-line 512 kb copy. The "HiRes MPEG4" edits are
// MPEG-4 Part 2 and are never taken.
var playable = []string{"h.264", "h.264 IA", "MPEG4", "512Kb MPEG4"}

// PickFile is the copy of an item to download: the best playable format it
// has, the largest file of that format (a second one is a trailer or a
// fragment), and only an .mp4 with a size and a SHA-1.
func PickFile(files []iarchive.File) (iarchive.File, error) {
	for _, format := range playable {
		var best iarchive.File
		for _, f := range files {
			if f.Format != format || !strings.HasSuffix(strings.ToLower(f.Name), ".mp4") || f.Size <= 0 || f.SHA1 == "" {
				continue
			}
			if f.Size > best.Size {
				best = f
			}
		}
		if best.Name != "" {
			return best, nil
		}
	}
	return iarchive.File{}, ErrNoVideo
}

// Client finds the public-domain Soundies and fetches them.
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

// Lookup finds the film with identifier id among the public-domain
// Soundies; ok is false for any other item.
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
