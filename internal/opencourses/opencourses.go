// Package opencourses is TV → Free shows' fixed list of college courses from
// three schools that publish whole lecture series under Creative Commons:
// Open Yale Courses (its videos on the Internet Archive), Harvard's CS50
// (cdn.cs50.net) and Stanford Engineering Everywhere (see.stanford.edu). The
// lists are generated from the sources' own pages (gen/catalog.py) and fixed
// in the binary, so nothing is searched and an add can only fetch a lecture
// the list names. Rules: CLAUDE.md beside this file.
package opencourses

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
)

// The two hosts the client downloads from. Yale's lectures come through
// internal/iarchive instead.
const (
	CS50Host     = "cdn.cs50.net"
	StanfordHost = "see.stanford.edu"
)

const (
	// MaxLectureBytes caps one lecture's download. The largest listed is CS50
	// SQL's sixth lecture at 7.4 GB (720p, Dec 2026).
	MaxLectureBytes int64 = 12 << 30
	// MaxCaptionBytes caps one .srt file.
	MaxCaptionBytes int64 = 8 << 20
)

// Source is one school's list.
type Source struct {
	Key  string // the tab's ?src= value
	Name string
	// Folder is where its courses go in the TV library.
	Folder string
	// Licence is the short name shown on the page; LicenceURL its deed.
	Licence, LicenceURL string
	// Site is the source's own home page.
	Site    string
	Courses []Course
}

// Course is one course and every lecture of it the add downloads.
type Course struct {
	Key, Title string
	Lecturer   string
	// Page is the course's page on its school's site.
	Page string
	// ArchiveID is the Internet Archive item holding a Yale course's videos.
	ArchiveID string
	// Image is a picture of the course on its school's site, if it has one.
	Image    string
	Lectures []Lecture
}

// Lecture is one lecture video.
type Lecture struct {
	// N is the lecture's place in the course (Yale's own lecture number, so
	// a lecture missing from the archive leaves a gap rather than renumbering
	// the rest).
	N     int
	Title string
	// File and SHA1 name a Yale lecture's archive file; URL is a CS50 or
	// Stanford lecture's video, Captions a CS50 lecture's English .srt.
	File, SHA1    string
	URL, Captions string
	// Size is the video's length in bytes when the list was made. A Yale
	// download must match it; for CS50 and Stanford it is what the page shows,
	// and the download is held to the server's own length.
	Size int64
}

// Sources are the three lists in the order the tab shows them.
var Sources = []Source{
	{
		Key: "yale", Name: "Open Yale Courses", Folder: "Open Yale Courses",
		Licence: "Creative Commons BY-NC-SA 3.0", LicenceURL: "https://creativecommons.org/licenses/by-nc-sa/3.0/us/",
		Site: "https://oyc.yale.edu/", Courses: yaleCourses,
	},
	{
		Key: "cs50", Name: "Harvard CS50", Folder: "Harvard CS50",
		Licence: "Creative Commons BY-NC-SA 4.0", LicenceURL: "https://creativecommons.org/licenses/by-nc-sa/4.0/",
		Site: "https://cs50.harvard.edu/", Courses: cs50Courses,
	},
	{
		Key: "stanford", Name: "Stanford Engineering Everywhere", Folder: "Stanford Engineering Everywhere",
		Licence: "Creative Commons BY-NC-SA 4.0", LicenceURL: "https://creativecommons.org/licenses/by-nc-sa/4.0/",
		Site: "https://see.stanford.edu/", Courses: stanfordCourses,
	},
}

// SourceByKey is the list whose ?src= value is key.
func SourceByKey(key string) (Source, bool) {
	for _, s := range Sources {
		if s.Key == key {
			return s, true
		}
	}
	return Source{}, false
}

// Find is the course key in the list src.
func Find(src, key string) (Source, Course, bool) {
	s, ok := SourceByKey(src)
	if !ok {
		return Source{}, Course{}, false
	}
	for _, c := range s.Courses {
		if c.Key == key {
			return s, c, true
		}
	}
	return Source{}, Course{}, false
}

// Cover is the course's picture: the archive item's for Yale, the school's
// own when it has one, else "".
func (c Course) Cover() string {
	if c.ArchiveID != "" {
		return iarchive.CoverURL(c.ArchiveID)
	}
	return c.Image
}

// FolderName is the course's folder under its source's Folder.
func (c Course) FolderName() string { return gutenberg.SafeName(c.Title, c.Key) }

// Size is the whole course.
func (c Course) Size() int64 {
	var n int64
	for _, l := range c.Lectures {
		n += l.Size
	}
	return n
}

// FileName is the lecture's file name in its course folder: its number, so
// the folder lists in course order, and its title.
func (l Lecture) FileName(n int) string {
	width := len(strconv.Itoa(n))
	if width < 2 {
		width = 2
	}
	return fmt.Sprintf("%0*d - %s.mp4", width, l.N, gutenberg.SafeName(l.Title, fmt.Sprintf("Lecture %d", l.N)))
}

// ErrTooLarge reports a download past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// Allowed reports whether raw is a URL the client may fetch: https on one of
// its two hosts, with nothing that could steer it elsewhere.
func Allowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Host == CS50Host || u.Host == StanfordHost
}

// Client downloads CS50's and Stanford's lecture files, and nothing else.
type Client struct {
	hc *http.Client
	ua string
	// allowed is Allowed, a field only so a test can admit its httptest
	// server.
	allowed func(string) bool
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client {
	return &Client{
		ua:      userAgent,
		allowed: Allowed,
		hc: &http.Client{
			// A whole lecture streams through one request; the add's own
			// deadline bounds it, so the client sets none.
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 60 * time.Second,
			},
			// A redirect may only stay on the host the request went to, over
			// https: following one elsewhere would fetch a URL nobody listed.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
					return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
				}
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
}

// Fetch copies the file at rawURL into w, refusing a URL off the two hosts,
// an answer longer than max (before reading it, when the server declares its
// length), and one that ends before the length the server declared.
func (c *Client) Fetch(ctx context.Context, rawURL string, w io.Writer, max int64) error {
	if !c.allowed(rawURL) {
		return fmt.Errorf("not a CS50 or Stanford file: %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	if resp.ContentLength > max {
		return ErrTooLarge
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return ErrTooLarge
	}
	// An answer that ends short of its Content-Length is already an error
	// here: net/http's body reader returns io.ErrUnexpectedEOF for it.
	return nil
}

// Label is a lecture's file for a log line or an error: its archive file
// name or the last part of its URL.
func (l Lecture) Label() string {
	if l.File != "" {
		return l.File
	}
	return l.URL[strings.LastIndex(l.URL, "/")+1:]
}
