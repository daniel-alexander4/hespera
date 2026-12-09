// Package classicfilms is Movies → Free movies' view of the Internet
// Archive's Feature Films collection: the full-length films marked public
// domain, found and fetched through internal/iarchive (its rules apply).
// An added film is an ordinary file in the Movies library, matched to TMDB
// like any other; an item of several shorts or reels becomes a local show in
// the TV library, one episode per part. Rules: CLAUDE.md beside this file.
package classicfilms

import (
	"context"
	"errors"
	"io"
	"math"
	"path"
	"strconv"
	"strings"

	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
)

// Filter is the collection's films marked public domain: 7,667 of its
// 30,705 on 2026-12-08. Unlike the Prelinger Archives, the mark is the
// uploader's, not a curator's — see CLAUDE.md.
const Filter = `collection:(feature_films) AND licenseurl:*publicdomain* AND mediatype:(movies)`

// Folder is where films go in the Movies library, and shows of parts in the
// TV library. CollectionID is the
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
	// ErrSeveralParts says the item holds several files and the archive
	// gives no lengths to tell one film from several.
	ErrSeveralParts = errors.New("this item holds several files and the Internet Archive doesn't say how long they are, so Hespera can't tell one film from several")
	// ErrTooManyParts says the item's parts are more than a show takes.
	ErrTooManyParts = errors.New("this item holds too many films to add")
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

// ShowName is the show an item of parts becomes: its title, else its id.
func (f Film) ShowName() string {
	if f.Title != "" {
		return f.Title
	}
	return f.ID
}

// ShowFolder is the show's folder, under Folder in the TV library.
func (f Film) ShowFolder() string { return gutenberg.SafeName(f.ShowName(), f.ID) }

// PartFileName is a part's file name in the show's folder: the archive's own
// name, which the local show orders its episodes by (naturally) and names
// them from.
func PartFileName(p iarchive.File) string {
	base := path.Base(p.Name)
	return gutenberg.SafeName(strings.TrimSuffix(base, path.Ext(base)), "part") + ".mp4"
}

// playable is the formats a browser plays as they are, best first, each
// only as an .mp4: the archive's H.264 copy, an uploaded MPEG-4 (H.264 in
// every one probed), then the archive's 240-line 512 kb copy. The other
// originals (MPEG-2, DivX, MPEG-1) would be transcoded on every play.
var playable = []string{"h.264", "MPEG4", "512Kb MPEG4"}

// copyTolerance is how far apart, as a fraction of the longest, the lengths
// of several files may be for them to count as copies of one film. Copies
// measured (2026-12-08) agree to within a second in 90 minutes; the closest
// set of distinct films, the Three Stooges shorts, differs by 7%.
const copyTolerance = 0.005

// featureSeconds is the length from which files that agree are copies of a
// film even beside files that don't. Below it, equal lengths are as likely
// to be reels cut to one size (Nosferatu_DVD_quality's four 20-minute reels).
const featureSeconds = 40 * 60

// wholeTolerance is how far the other files together may differ from the
// film's length for them to be the film itself in pieces (DVD chapters:
// night_of_the_living_dead_dvd, 5,731 s against 5,726 s of parts).
const wholeTolerance = 0.02

// extrasFraction is how long, against the film, the other files together may
// be for them to be its extras (Sita_Sings_the_Blues: 1,871 s of extras to a
// 4,910 s film). Two shorts of nearly one length are two films, not a film
// and its extra.
const extrasFraction = 0.5

// MaxParts caps how many parts an item may add as a show; the parts
// together are capped at MaxFilmBytes.
const MaxParts = 24

// Choice is what an item adds as: one film, or parts that become the
// episodes of a show.
type Choice struct {
	Film  iarchive.File
	Parts []iarchive.File
}

// Pick chooses from the best playable format the item has, each candidate
// an .mp4 with a size and a SHA-1:
//
//   - one file is the film;
//   - several whose lengths all agree are copies of one film (two encodes, a
//     720p and a 1080p), and the largest is the film;
//   - the longest file is the film when the rest together are at most half
//     its length (extras) or within 2% of it (the film again, in pieces); the
//     copies of the longest file count as the film when it is feature length;
//   - anything else is parts — a compilation (3stooges, four shorts) or a
//     film in reels — up to MaxParts and MaxFilmBytes together
//     (ErrTooManyParts past either).
//
// Several files whose lengths the archive doesn't give can't be told apart
// (ErrSeveralParts); nothing playable is ErrNoVideo.
func Pick(files []iarchive.File) (Choice, error) {
	for _, format := range playable {
		var found []iarchive.File
		for _, f := range files {
			if f.Format == format && strings.HasSuffix(strings.ToLower(f.Name), ".mp4") && f.Size > 0 && f.SHA1 != "" {
				found = append(found, f)
			}
		}
		if len(found) == 0 {
			continue
		}
		if len(found) == 1 {
			return Choice{Film: found[0]}, nil
		}
		return pickAmong(found)
	}
	return Choice{}, ErrNoVideo
}

func pickAmong(found []iarchive.File) (Choice, error) {
	lengths := make([]float64, len(found))
	longest := 0
	for i, f := range found {
		n, ok := seconds(f.Length)
		if !ok {
			return Choice{}, ErrSeveralParts
		}
		lengths[i] = n
		if n > lengths[longest] {
			longest = i
		}
	}
	top := lengths[longest]
	var copies []int
	rest := 0.0
	for i, n := range lengths {
		if (top-n)/top <= copyTolerance {
			copies = append(copies, i)
		} else {
			rest += n
		}
	}
	if len(copies) < len(found) && top < featureSeconds && len(copies) > 1 {
		// Short files of one length beside others: reels, not copies.
		for _, i := range copies {
			if i != longest {
				rest += lengths[i]
			}
		}
		copies = []int{longest}
	}
	if rest <= top*extrasFraction || math.Abs(top-rest) <= top*wholeTolerance {
		best := found[copies[0]]
		for _, i := range copies[1:] {
			if found[i].Size > best.Size {
				best = found[i]
			}
		}
		return Choice{Film: best}, nil
	}
	var total int64
	for _, f := range found {
		total += f.Size
	}
	if len(found) > MaxParts || total > MaxFilmBytes {
		return Choice{}, ErrTooManyParts
	}
	return Choice{Parts: found}, nil
}

// seconds reads an archive length: seconds ("1014.36") or h:m:s / m:s.
func seconds(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	total := 0.0
	for _, part := range strings.Split(s, ":") {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		total = total*60 + n
	}
	return total, total > 0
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
