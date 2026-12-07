// Package oldradio is Podcasts → Old-time radio: the Old Time Radio
// Researchers Group's "Single Episodes" sets on the Internet Archive. Each set
// is one series (Escape, Dragnet, The Lone Ranger) kept as one MP3 per
// broadcast, and Hespera follows it the way it follows a podcast: the set
// becomes a show, its MP3s become episodes, and they stream through the
// episode proxy. Nothing is downloaded. See CLAUDE.md.
package oldradio

import (
	"context"
	"errors"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"hespera/internal/iarchive"
	"hespera/internal/podcast"
)

// Filter is every "Single Episodes" set the Old Time Radio Researchers Group
// keeps in its archive.org collection (210 on 2026-12-07). The group's other
// sets in the collection ("Certified", "Maintained") hold only ZIP files, so
// they have no episode to play; every single-episode set's identifier holds
// "Single" ("OTRR_Escape_Singles", "Singles_And_Doubles_Singles_A-C").
const Filter = `collection:(lumedwards) AND mediatype:(audio) AND creator:("Old Time Radio Researchers Group") AND identifier:*ingle*`

// Author is the credit every show carries: the group that collected,
// identified and published the recordings.
const Author = "Old Time Radio Researchers Group"

// MaxEpisodes bounds one show. The largest set, The Lone Ranger, holds 2,221
// episodes (2026-12-07); a podcast feed is held to 300, newest first, but a
// series is listened to from its first episode, so a radio show keeps them
// all.
const MaxEpisodes = 5000

// ErrNoEpisodes reports a set with no original MP3 to play (two of the 210:
// their files are only ZIPs).
var ErrNoEpisodes = errors.New("this set has no episodes Hespera can play")

// Show is one set as the search found it.
type Show struct {
	ID, Title string
	Downloads int64
}

// Cover is archive.org's picture for the set.
func (s Show) Cover() string { return iarchive.CoverURL(s.ID) }

// FeedURL is the address a followed set is stored under: its archive.org
// page. It is never fetched as a feed; IDFromFeedURL reads the set back out.
func FeedURL(id string) string { return iarchive.DetailsURL(id) }

// IDFromFeedURL is the set a FeedURL names, ok false for any other address.
func IDFromFeedURL(u string) (string, bool) {
	const prefix = "https://" + iarchive.Host + "/details/"
	id, found := strings.CutPrefix(u, prefix)
	if !found || !iarchive.ValidID(id) {
		return "", false
	}
	return id, true
}

// ShowName is a set's title without the collection's " - Single Episodes"
// ("Lux Radio Theatre - Single Episodes - Season 12" is "Lux Radio Theatre -
// Season 12").
func ShowName(title string) string {
	t := strings.TrimSpace(strings.ReplaceAll(title, " - Single Episodes", ""))
	if t == "" {
		return strings.TrimSpace(title)
	}
	return t
}

func fromDoc(d iarchive.Doc) Show {
	return Show{ID: d.ID, Title: ShowName(d.Title), Downloads: d.Downloads}
}

// Client finds the sets on the Internet Archive and reads one into a show.
type Client struct {
	IA *iarchive.Client
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client { return &Client{IA: iarchive.NewClient(userAgent)} }

// Search is page page (from 1) of the sets whose title holds q's words, or
// of every set when q has none, n to a page, with how many sets match in all.
// order is an iarchive.SortParam value ("" is most downloaded first).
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

// Lookup finds the set with identifier id among Filter's. ok is false for
// anything else on archive.org: a follow reads only what this returns, so
// the browser can't point it at any other item.
func (c *Client) Lookup(ctx context.Context, id string) (Show, bool, error) {
	d, ok, err := c.IA.Lookup(ctx, Filter, id)
	if err != nil || !ok {
		return Show{}, false, err
	}
	return fromDoc(d), true, nil
}

// Feed reads set id's metadata and builds its show. by says how the episodes
// were ordered ("track" or "name").
func (c *Client) Feed(ctx context.Context, id string) (*podcast.Feed, string, error) {
	it, err := c.IA.Item(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return BuildFeed(id, it)
}

// BuildFeed is set id as a podcast show: the set's name, description and
// picture, the group as author, its archive.org page (which states the
// set's licence) as the show's page, and its original MP3s as episodes in
// broadcast order, numbered from 1. by is "track" or "name" (Episodes).
func BuildFeed(id string, it iarchive.Item) (*podcast.Feed, string, error) {
	files, by := Episodes(it.Files)
	if len(files) == 0 {
		return nil, by, ErrNoEpisodes
	}
	if len(files) > MaxEpisodes {
		files = files[:MaxEpisodes]
	}
	f := &podcast.Feed{
		Title:       ShowName(it.Title),
		Description: podcast.Clean(it.Description),
		Author:      Author,
		Link:        iarchive.DetailsURL(id),
		ImageURL:    iarchive.CoverURL(id),
	}
	if f.Title == "" {
		f.Title = id
	}
	for i, file := range files {
		f.Episodes = append(f.Episodes, podcast.Episode{
			GUID:       file.Name,
			Title:      episodeTitle(file),
			AudioURL:   iarchive.FileURL(id, file.Name),
			AudioType:  "audio/mpeg",
			AudioBytes: file.Size,
			Duration:   podcast.ParseDuration(file.Length),
			Published:  airDateOf(file),
			EpisodeNo:  i + 1,
		})
	}
	return f, by, nil
}

// Episodes is a set's playable files in broadcast order: the originals
// (never the archive's derivatives, which repeat them at other bit rates)
// whose name ends .mp3. They are ordered by track number when every one has
// a number of its own (149 of the 208 sets with MP3s); otherwise by name,
// read with its numbers as numbers, which is broadcast order because the
// group's names carry the air date as YY-MM-DD. by is "track" or "name".
func Episodes(files []iarchive.File) (eps []iarchive.File, by string) {
	for _, f := range files {
		if f.Source == "original" && strings.EqualFold(path.Ext(f.Name), ".mp3") {
			eps = append(eps, f)
		}
	}
	tracks := make(map[string]int, len(eps))
	seen := make(map[int]bool, len(eps))
	byTrack := len(eps) > 0
	for _, f := range eps {
		n := trackNumber(f.Track)
		if n <= 0 || seen[n] {
			byTrack = false
			break
		}
		seen[n] = true
		tracks[f.Name] = n
	}
	if byTrack {
		sort.SliceStable(eps, func(i, j int) bool { return tracks[eps[i].Name] < tracks[eps[j].Name] })
		return eps, "track"
	}
	sort.SliceStable(eps, func(i, j int) bool { return naturalLess(eps[i].Name, eps[j].Name) })
	return eps, "name"
}

// trackNumber reads "07" or "7/250"; 0 when there is no number.
func trackNumber(t string) int {
	t, _, _ = strings.Cut(strings.TrimSpace(t), "/")
	n, err := strconv.Atoi(strings.TrimSpace(t))
	if err != nil {
		return 0
	}
	return n
}

// naturalLess orders names with their runs of digits compared as numbers
// ("ep9" before "ep10"), then byte by byte.
func naturalLess(a, b string) bool {
	for a != "" && b != "" {
		da, db := digitRun(a), digitRun(b)
		if da > 0 && db > 0 {
			na := strings.TrimLeft(a[:da], "0")
			nb := strings.TrimLeft(b[:db], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func digitRun(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// airDate is the group's YY-MM-DD, not the tail of a longer number. Digits
// may follow it: The Lone Ranger's and Boston Blackie's names run the
// episode number straight on ("TheLoneRanger42-01-231405CrystalCanyon").
var airDate = regexp.MustCompile(`(?:^|[^0-9])([0-9]{2})-([0-9]{2})-([0-9]{2})`)

// airDateOf is a file's broadcast date from its name, else from its title tag.
func airDateOf(f iarchive.File) time.Time {
	if t := AirDate(f.Name); !t.IsZero() {
		return t
	}
	return AirDate(f.Title)
}

// AirDate is the broadcast date in a file name or title ("Escape_47-07-07_…"
// is 7 July 1947), the zero time when there is none or it isn't a real date
// ("49-xx-xx", "50-02-30"). Every year is read as 19YY: the recordings are
// from radio's network era, which ended long before 2000.
func AirDate(name string) time.Time {
	m := airDate.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	t := time.Date(1900+y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != 1900+y || int(t.Month()) != mo || t.Day() != d {
		return time.Time{}
	}
	return t
}

// episodeTitle is the file's own title tag, else its name without the
// extension, underscores read as spaces.
func episodeTitle(f iarchive.File) string {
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
