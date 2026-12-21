// Package concerts is Free Resources → Concerts: the Live Music Archive's
// recordings on the Internet Archive (its etree collection), each concert read
// as a podcast show whose episodes are its tracks in set order. They stream
// from the archive through Hespera; nothing is downloaded. Every archive.org
// request goes through internal/iarchive. Rules: CLAUDE.md beside this file.
package concerts

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"
	"unicode"

	"hespera/internal/iarchive"
	"hespera/internal/podcast"
)

// Filter is every Live Music Archive recording, and nothing else on
// archive.org: a follow reads only an item Lookup finds inside it.
const Filter = `collection:(etree) AND mediatype:(etree)`

// MaxTracks bounds how many tracks a concert keeps. The largest seen are
// multi-night sets of a few hundred; a cap keeps a mislabelled item from
// filling the database.
const MaxTracks = 500

// trackFormat is the archive's own MP3 of each original (FLAC or Shorten,
// neither of which every browser plays). Every recording carries it, the
// Grateful Dead's stream-only soundboards included.
const trackFormat = "VBR MP3"

// ErrNoTracks is a recording with nothing Hespera can play.
var ErrNoTracks = errors.New("this recording has no tracks Hespera can play")

// Show is one recording in a search: Title is the archive's own ("Grateful
// Dead Live at Barton Hall, Cornell University on 1977-05-08"), Band its
// creator.
type Show struct {
	ID, Title, Band, Year string
	Downloads             int64
}

// Cover is the recording's picture on the archive, hotlinked.
func (s Show) Cover() string { return iarchive.CoverURL(s.ID) }

// FeedURL is the address stored as a followed concert's feed_url: its
// archive.org page, never fetched as a feed.
func FeedURL(id string) string { return iarchive.DetailsURL(id) }

// IDFromFeedURL is the recording a FeedURL names, ok false for any other
// address.
func IDFromFeedURL(u string) (string, bool) { return iarchive.IDFromDetailsURL(u) }

func fromDoc(d iarchive.Doc) Show {
	return Show{ID: d.ID, Title: strings.TrimSpace(d.Title), Band: strings.TrimSpace(d.Creator),
		Year: d.Year, Downloads: d.Downloads}
}

// Client reads the Live Music Archive through the one archive.org client.
type Client struct {
	IA *iarchive.Client
}

// NewClient builds the client; userAgent names the app.
func NewClient(userAgent string) *Client { return &Client{IA: iarchive.NewClient(userAgent)} }

// Search finds recordings by words (band, venue, city, date), ordered by
// order (an iarchive.SortParam value; "" = most downloaded first).
func (c *Client) Search(ctx context.Context, q, order string, n, page int) ([]Show, int, error) {
	docs, total, err := c.IA.SearchSorted(ctx, Filter, iarchive.Terms(q), order, n, page)
	if err != nil {
		return nil, 0, err
	}
	shows := make([]Show, 0, len(docs))
	for _, d := range docs {
		shows = append(shows, fromDoc(d))
	}
	return shows, total, nil
}

// Lookup is id, ok only when it is one of the Live Music Archive's.
func (c *Client) Lookup(ctx context.Context, id string) (Show, bool, error) {
	d, ok, err := c.IA.Lookup(ctx, Filter, id)
	if err != nil || !ok {
		return Show{}, false, err
	}
	return fromDoc(d), true, nil
}

// Feed reads a recording and builds its show; by says how its tracks were
// ordered ("track" or "name").
func (c *Client) Feed(ctx context.Context, id string) (*podcast.Feed, string, error) {
	it, err := c.IA.Item(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return BuildFeed(id, it)
}

// BuildFeed is a recording as a show: the band as its author, its notes
// (usually the set list and the source) as its description, and one episode
// per track, every one dated the night of the show.
func BuildFeed(id string, it iarchive.Item) (*podcast.Feed, string, error) {
	files, by := Tracks(it.Files)
	if len(files) == 0 {
		return nil, by, ErrNoTracks
	}
	if len(files) > MaxTracks {
		files = files[:MaxTracks]
	}
	f := &podcast.Feed{
		Title:       strings.TrimSpace(it.Title),
		Description: podcast.Clean(it.Description),
		Author:      strings.TrimSpace(it.Creator),
		Link:        iarchive.DetailsURL(id),
		ImageURL:    iarchive.CoverURL(id),
	}
	if f.Title == "" {
		f.Title = id
	}
	played := PlayedOn(it.Date)
	for i, file := range files {
		f.Episodes = append(f.Episodes, podcast.Episode{
			GUID:       file.Name,
			Title:      trackTitle(file),
			AudioURL:   iarchive.FileURL(id, file.Name),
			AudioType:  "audio/mpeg",
			AudioBytes: file.Size,
			Duration:   podcast.ParseDuration(file.Length),
			Published:  played,
			EpisodeNo:  i + 1,
		})
	}
	return f, by, nil
}

// Tracks is a recording's playable files in set order: the archive's VBR MP3
// of each original. A recording uploaded as MP3 with no such copy plays its
// original MP3s instead. by is "track" or "name" (iarchive.SortTracks).
func Tracks(files []iarchive.File) (tracks []iarchive.File, by string) {
	for _, f := range files {
		if f.Format == trackFormat && isMP3(f.Name) {
			tracks = append(tracks, f)
		}
	}
	if len(tracks) == 0 {
		for _, f := range files {
			if f.Source == "original" && isMP3(f.Name) {
				tracks = append(tracks, f)
			}
		}
	}
	return tracks, iarchive.SortTracks(tracks)
}

func isMP3(name string) bool { return strings.EqualFold(path.Ext(name), ".mp3") }

// PlayedOn is the night of a recording from the item's date ("1977-05-08",
// sometimes "1977-05-08T00:00:00Z"); zero when it doesn't read as a date.
func PlayedOn(date string) time.Time {
	date = strings.TrimSpace(date)
	if len(date) < 10 {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", date[:10])
	if err != nil {
		return time.Time{}
	}
	return t
}

// trackTitle is the song as the archive read it from the file, else the file
// name made readable.
func trackTitle(f iarchive.File) string {
	if t := strings.TrimSpace(f.Title); t != "" {
		return t
	}
	name := strings.TrimSuffix(path.Base(f.Name), path.Ext(f.Name))
	name = strings.Map(func(r rune) rune {
		if r == '_' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	return strings.Join(strings.Fields(name), " ")
}
