// Package ocw is TV → Free shows' view of MIT OpenCourseWare: the course
// videos MIT uploads to the Internet Archive itself, found and fetched
// through internal/iarchive (its rules apply). A course becomes a local show
// in TV, one lecture per episode. Rules: CLAUDE.md beside this file.
package ocw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"hespera/internal/bookscan"
	"hespera/internal/gutenberg"
	"hespera/internal/iarchive"
)

// Filter is MIT's own video uploads. The uploader is the trust anchor: MIT
// OpenCourseWare uploads as ocw-prod@mit.edu (447 video items, 2026-12-05),
// and nobody else's re-uploads of a course share it.
const Filter = `uploader:"ocw-prod@mit.edu" AND mediatype:(movies)`

// Folder is where courses go in the TV library.
const Folder = "MIT OpenCourseWare"

const (
	// MaxLectureBytes caps one lecture's download. The largest measured was
	// under 400 MB (the 2026-12-05 sample of the 40 most watched courses).
	MaxLectureBytes int64 = 4 << 30
	// MaxCaptionBytes caps one .srt file.
	MaxCaptionBytes int64 = 8 << 20
	// MaxLectures refuses an item too big to be a course (8.01 Fall 2016, of
	// 215 short clips, is the largest measured).
	MaxLectures = 400
)

// ErrNoLectures says the item has no lecture video Hespera can add.
var ErrNoLectures = errors.New("this course has no lecture videos to add")

// Course is one course on the archive.
type Course struct {
	ID, Title, Year string
	Downloads       int64
}

func fromDoc(d iarchive.Doc) Course {
	return Course{ID: d.ID, Title: d.Title, Year: d.Year, Downloads: d.Downloads}
}

// Cover is the archive's picture for the course.
func (c Course) Cover() string { return iarchive.CoverURL(c.ID) }

// DetailsURL is the course's page on the archive.
func (c Course) DetailsURL() string { return iarchive.DetailsURL(c.ID) }

// FolderName is the course's folder under Folder: its title, with the
// identifier so two uploads of one course never share a folder.
func (c Course) FolderName() string {
	return gutenberg.SafeName(c.Title, c.ID) + " [" + c.ID + "]"
}

// Lecture is one lecture video, with the captions file MIT published beside
// it (zero when there is none).
type Lecture struct {
	File     iarchive.File
	Title    string
	Captions iarchive.File
}

// FileName is the lecture's file name in its course folder: its place in
// the course, so the folder lists in course order, and its title.
func (l Lecture) FileName(i, n int) string {
	width := len(strconv.Itoa(n))
	if width < 2 {
		width = 2
	}
	return fmt.Sprintf("%0*d - %s.mp4", width, i+1, gutenberg.SafeName(l.Title, fmt.Sprintf("Lecture %d", i+1)))
}

// Lectures picks a course's lecture videos from its file list, in course
// order: the MP4 files MIT uploaded, each with its title and its .srt
// captions file when there is one. Only when MIT uploaded no MP4 at all — the
// 2002–2007 courses it published as RealMedia, QuickTime or MPEG-1 — are the
// archive's own MP4 copies of those uploads taken instead (derivedLectures).
//
// The order is the lectures' own numbers when every title starts with one
// ("Lecture 01: …", "1. …", "L1.2 …", "Ses 3: …"), else the file names in
// natural order. Neither alone is right: file names follow lecture order in
// most courses but not all (6.046's are dated), and many courses' titles
// carry no number (measured over the 40 most watched, 2026-12-05).
func Lectures(files []iarchive.File) ([]Lecture, error) {
	byName := make(map[string]iarchive.File, len(files))
	for _, f := range files {
		byName[f.Name] = f
	}
	var out []Lecture
	for _, f := range files {
		if f.Source != "original" || !isMP4(f) || !checkable(f) {
			continue
		}
		l := Lecture{File: f, Title: strings.TrimSpace(f.Title)}
		if c, ok := byName[baseName(f.Name)+".srt"]; ok && c.Size > 0 {
			l.Captions = c
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		out = derivedLectures(files, byName)
	}
	if len(out) == 0 {
		return nil, ErrNoLectures
	}
	if len(out) > MaxLectures {
		return nil, fmt.Errorf("this item has %d videos, more than a course", len(out))
	}
	// Only a title the archive gave decides the order by number: one made
	// from a file name below ("lec01") never does.
	nums := make([][]int, len(out))
	numbered := true
	for i, l := range out {
		if nums[i] = titleNumber(l.Title); nums[i] == nil {
			numbered = false
		}
	}
	prefix := commonPrefix(out)
	for i := range out {
		if out[i].Title == "" {
			out[i].Title = nameTitle(out[i].File.Name, prefix)
		}
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		i, j := idx[a], idx[b]
		if numbered {
			if c := compareInts(nums[i], nums[j]); c != 0 {
				return c < 0
			}
		}
		return bookscan.NaturalLess(out[i].File.Name, out[j].File.Name)
	})
	sorted := make([]Lecture, len(out))
	for k, i := range idx {
		sorted[k] = out[i]
	}
	return sorted, nil
}

func isMP4(f iarchive.File) bool { return strings.ToLower(path.Ext(f.Name)) == ".mp4" }

// checkable is a file an add can download and verify: a size and a SHA-1.
func checkable(f iarchive.File) bool { return f.Size > 0 && f.SHA1 != "" }

func baseName(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }

// derivFormats ranks the archive's MP4 copies of one upload, best first: its
// H.264 copy, then the smaller 512 kb one (internal/prelinger prefers them
// the same way); any other MP4 copy comes after both.
var derivFormats = map[string]int{"h.264": 0, "512Kb MPEG4": 1}

func derivRank(f iarchive.File) int {
	if r, ok := derivFormats[f.Format]; ok {
		return r
	}
	return len(derivFormats)
}

// maxChain bounds the walk from a copy back to the upload it was made from:
// an MP4 can be a copy of an .ogv that is itself a copy of the .rm.
const maxChain = 8

// upload is the file MIT uploaded that copy f was made from, following the
// archive's "original" field through copies of copies; the last file reached
// when the chain leads somewhere the file list doesn't name.
func upload(f iarchive.File, byName map[string]iarchive.File) iarchive.File {
	for i := 0; i < maxChain && f.Source != "original" && f.Original != ""; i++ {
		next, ok := byName[f.Original]
		if !ok {
			break
		}
		f = next
	}
	return f
}

// lectureKey is a file's name without its folder, extension or rate tag, so
// the uploads of one lecture at several rates share it
// ("mit-ocw-18.03-lec1-05feb2003-56k.rm" → "mit-ocw-18.03-lec1-05feb2003").
func lectureKey(name string) string {
	return rateTag.ReplaceAllString(baseName(path.Base(name)), "")
}

// derivedLectures is one lecture per lecture MIT uploaded, from the archive's
// MP4 copies (each with a size and a SHA-1), for a course whose uploads hold
// no MP4. MIT often uploaded one lecture more than once — the same .rm at
// 56k, 80k and 220k, or as an .rm and an .ogv — and the archive makes two
// MP4s of each (H.264 and 512 kb), so copies are grouped by their upload's
// lectureKey and each group yields one file: a copy of the group's largest
// upload (the best source), in derivFormats' order, then by name. The title
// is the first one the group's copies or uploads carry (some items title the
// .rm, not its copies); the captions are an .srt named like the chosen copy.
// The originals were checked first, so every MP4 left with a size and a
// SHA-1 is one of the archive's copies.
func derivedLectures(files []iarchive.File, byName map[string]iarchive.File) []Lecture {
	type cand struct{ f, up iarchive.File }
	groups := map[string][]cand{}
	var keys []string
	for _, f := range files {
		if !isMP4(f) || !checkable(f) {
			continue
		}
		up := upload(f, byName)
		key := lectureKey(up.Name)
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], cand{f, up})
	}
	out := make([]Lecture, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		sort.SliceStable(g, func(a, b int) bool {
			if g[a].up.Size != g[b].up.Size {
				return g[a].up.Size > g[b].up.Size
			}
			if ra, rb := derivRank(g[a].f), derivRank(g[b].f); ra != rb {
				return ra < rb
			}
			return g[a].f.Name < g[b].f.Name
		})
		l := Lecture{File: g[0].f}
		for _, c := range g {
			for _, t := range []string{c.f.Title, c.up.Title} {
				if l.Title == "" {
					l.Title = strings.TrimSpace(t)
				}
			}
		}
		if c, ok := byName[baseName(l.File.Name)+".srt"]; ok && c.Size > 0 {
			l.Captions = c
		}
		out = append(out, l)
	}
	return out
}

// titleLead is a number at the head of a lecture title, after an optional
// word naming the kind of video: "Lecture 01:", "Lec 1:", "1.", "L1.2",
// "Ses 3:", "Session 1:", "Recitation 2".
var titleLead = regexp.MustCompile(`(?i)^\s*(?:lecture|lec|session|ses|recitation|rec|part|l)?\s*(\d+(?:\.\d+)*)\b`)

// titleNumber is the number a title starts with ("2.11.10" → [2 11 10]), nil
// when it doesn't start with one.
func titleNumber(title string) []int {
	m := titleLead.FindStringSubmatch(title)
	if m == nil {
		return nil
	}
	var out []int
	for _, p := range strings.Split(m[1], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func compareInts(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

// rateTag is the bitrate or format tag MIT ends its file names with.
var rateTag = regexp.MustCompile(`(?i)[_-](?:\d+k|\d+p|ipod)$`)

// nameTitle is a title for a lecture whose upload has none: its file name
// without the course's shared prefix, the extension or the rate tag
// ("MIT6_00SCS11_lec01_300k.mp4" → "lec01").
func nameTitle(name, prefix string) string {
	base := strings.TrimSuffix(path.Base(name), path.Ext(name))
	if rest := strings.TrimPrefix(base, prefix); rest != "" {
		base = rest
	}
	base = rateTag.ReplaceAllString(base, "")
	return strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(base))
}

// commonPrefix is the lectures' shared file-name prefix, cut back to a
// separator so a lecture number never loses a digit ("…_lec0" → "…_").
func commonPrefix(ls []Lecture) string {
	if len(ls) < 2 {
		return ""
	}
	p := path.Base(ls[0].File.Name)
	for _, l := range ls[1:] {
		n := path.Base(l.File.Name)
		for !strings.HasPrefix(n, p) {
			p = p[:len(p)-1]
		}
	}
	if i := strings.LastIndexAny(p, "_- "); i >= 0 {
		return p[:i+1]
	}
	return ""
}

// Client finds MIT's courses on the Internet Archive and fetches their files.
type Client struct {
	IA *iarchive.Client
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client { return &Client{IA: iarchive.NewClient(userAgent)} }

// Search is page page (from 1) of the courses whose title holds q's words —
// all courses when q has none — n to a page, with how many match. sort is an
// iarchive.SortParam value; "" is most watched first.
func (c *Client) Search(ctx context.Context, q, sort string, n, page int) ([]Course, int, error) {
	docs, total, err := c.IA.SearchSorted(ctx, Filter, iarchive.Terms(q), sort, n, page)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Course, 0, len(docs))
	for _, d := range docs {
		out = append(out, fromDoc(d))
	}
	return out, total, nil
}

// Lookup finds the course with identifier id among MIT's uploads; ok is
// false for any other item.
func (c *Client) Lookup(ctx context.Context, id string) (Course, bool, error) {
	d, ok, err := c.IA.Lookup(ctx, Filter, id)
	return fromDoc(d), ok, err
}

// Files lists the course's files.
func (c *Client) Files(ctx context.Context, id string) ([]iarchive.File, error) {
	return c.IA.Files(ctx, id)
}

// Download copies one of the course's files into w.
func (c *Client) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	return c.IA.Download(ctx, id, name, w, max)
}
