// Package librivox is Audiobooks → Free audiobooks' view of LibriVox: public
// domain books read by volunteers, which LibriVox uploads to the Internet
// Archive. The catalog is the Internet Archive's search over LibriVox's own
// uploads (librivox.org's API caps each request and can't sort by
// popularity), and a book is added from the m4b files the archive keeps
// beside the MP3s: one file per book, or two or three parts for a long one.
// See CLAUDE.md.
package librivox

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
	"unicode"

	"hespera/internal/iarchive"
)

// Filter is every recording LibriVox itself uploaded to its collection. The
// uploader, not the item's licence field, is the trust anchor: about 3,400
// LibriVox items carry no licence field at all, and 18 items in the
// collection are other people's bundles (Dec 2026). mediatype keeps out
// LibriVox's own cover bundles ("Librivox M4b Collection Audiobooks Main" is
// an image item, and was fourth most downloaded). LibriVox: "all our
// recordings are public domain in the USA".
const Filter = `collection:(librivoxaudio) AND uploader:"info@librivox.org" AND mediatype:(audio)`

// Folder is where added audiobooks go inside the Audiobooks library.
const Folder = "LibriVox"

const (
	// MaxPartBytes bounds one m4b part. The largest of 40 sampled books was
	// 596 MB in three parts (Dec 2026).
	MaxPartBytes = 2 << 30
	// MaxParts bounds how many parts one book may have.
	MaxParts = 12
	// MaxCoverBytes bounds the cover picture written into the book.
	MaxCoverBytes = 20 << 20
)

// ErrNoM4B reports an item with no m4b file to add.
var ErrNoM4B = errors.New("this recording has no m4b file to add")

// Book is one LibriVox recording. Year and Downloads are the archive's own
// fields for the item ("" and 0 when it gives none).
type Book struct {
	ID, Title, Author, Language, Runtime, Year string
	Downloads                                  int64
}

// Cover is archive.org's picture for the book.
func (b Book) Cover() string { return iarchive.CoverURL(b.ID) }

// DetailsURL is the book's page on archive.org.
func (b Book) DetailsURL() string { return iarchive.DetailsURL(b.ID) }

// RuntimeText is "6h 46m" (or "47m") from the archive's "6:46:12", "" when
// it can't be read.
func (b Book) RuntimeText() string {
	parts := strings.Split(b.Runtime, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return ""
	}
	n := make([]int, len(parts))
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || v < 0 {
			return ""
		}
		n[i] = v
	}
	h, m := 0, n[0]
	if len(n) == 3 {
		h, m = n[0], n[1]
	}
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

// languages names the archive's codes for the languages LibriVox reads most.
var languages = map[string]string{
	"ger": "German", "deu": "German", "fre": "French", "fra": "French", "spa": "Spanish",
	"ita": "Italian", "dut": "Dutch", "nld": "Dutch", "por": "Portuguese", "rus": "Russian",
	"lat": "Latin", "chi": "Chinese", "zho": "Chinese", "jpn": "Japanese", "pol": "Polish",
	"gre": "Greek", "ell": "Greek", "grc": "Ancient Greek", "fin": "Finnish", "swe": "Swedish",
	"dan": "Danish", "heb": "Hebrew", "hun": "Hungarian", "nor": "Norwegian", "tag": "Tagalog",
	"bul": "Bulgarian", "cze": "Czech", "ces": "Czech", "ukr": "Ukrainian", "tur": "Turkish",
	"ara": "Arabic", "kor": "Korean", "rum": "Romanian", "ron": "Romanian", "epo": "Esperanto",
	"mul": "Several languages",
}

// LanguageName is the book's language when it isn't English, "" when it is
// (or isn't given). An unknown code is shown as it came.
func (b Book) LanguageName() string {
	code := strings.ToLower(strings.TrimSpace(b.Language))
	switch code {
	case "", "eng", "en", "english":
		return ""
	}
	if name, ok := languages[code]; ok {
		return name
	}
	return b.Language
}

// LanguageText is the book's language for the list view: English named
// too, "" only when the archive gives none.
func (b Book) LanguageText() string {
	switch strings.ToLower(strings.TrimSpace(b.Language)) {
	case "":
		return ""
	case "eng", "en", "english":
		return "English"
	}
	return b.LanguageName()
}

// fromDoc reads one search result. LibriVox titles often end ", by <author>";
// the card shows the author on its own line, so that tail goes.
func fromDoc(d iarchive.Doc) Book {
	title := d.Title
	if d.Creator != "" {
		title = strings.TrimSuffix(title, ", by "+d.Creator)
	}
	return Book{ID: d.ID, Title: strings.TrimSpace(title), Author: d.Creator, Language: d.Language, Runtime: d.Runtime,
		Year: strings.TrimSpace(d.Year), Downloads: d.Downloads}
}

// Client finds LibriVox books on the Internet Archive and fetches their files.
type Client struct {
	IA *iarchive.Client
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client { return &Client{IA: iarchive.NewClient(userAgent)} }

// Search is page page (from 1) of the most downloaded books whose title or
// author holds q's words, or of the most downloaded books of all when q has
// none, n to a page, with how many books match in all. order is an
// iarchive.SortParam value ordering the whole result ("" is most downloaded
// first).
func (c *Client) Search(ctx context.Context, q, order string, n, page int) ([]Book, int, error) {
	docs, total, err := c.IA.SearchSorted(ctx, Filter, iarchive.Terms(q), order, n, page)
	if err != nil {
		return nil, 0, err
	}
	books := make([]Book, 0, len(docs))
	for _, d := range docs {
		books = append(books, fromDoc(d))
	}
	return books, total, nil
}

// Lookup finds the book with identifier id among LibriVox's uploads. ok is
// false for anything else on archive.org: Add downloads only what this
// returns, so the browser can't point it at any other item.
func (c *Client) Lookup(ctx context.Context, id string) (Book, bool, error) {
	if !iarchive.ValidID(id) {
		return Book{}, false, nil
	}
	// ValidID's alphabet holds no quote, so id can't leave the phrase.
	docs, err := c.IA.Search(ctx, Filter+` AND identifier:"`+id+`"`, "", 2)
	if err != nil {
		return Book{}, false, err
	}
	for _, d := range docs {
		if d.ID == id {
			return fromDoc(d), true, nil
		}
	}
	return Book{}, false, nil
}

// Files lists the book's files.
func (c *Client) Files(ctx context.Context, id string) ([]iarchive.File, error) {
	return c.IA.Files(ctx, id)
}

// Download copies one of the book's files into w.
func (c *Client) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	return c.IA.Download(ctx, id, name, w, max)
}

// Parts is the book's m4b files in reading order: by part number (…Part2…
// before …Part10…), then by name.
func Parts(files []iarchive.File) ([]iarchive.File, error) {
	var parts []iarchive.File
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f.Name), ".m4b") && !strings.Contains(f.Name, "/") {
			parts = append(parts, f)
		}
	}
	if len(parts) == 0 {
		return nil, ErrNoM4B
	}
	if len(parts) > MaxParts {
		return nil, fmt.Errorf("this recording is in %d parts, more than Hespera adds (%d)", len(parts), MaxParts)
	}
	sort.SliceStable(parts, func(i, j int) bool {
		a, b := partNumber(parts[i].Name), partNumber(parts[j].Name)
		if a != b {
			return a < b
		}
		return parts[i].Name < parts[j].Name
	})
	return parts, nil
}

// partPattern is LibriVox's "…Part2_librivox.m4b" (also "…Part2_32kb_…").
var partPattern = regexp.MustCompile(`(?i)part\s*(\d+)`)

// partNumber is the number after "Part" in name, or else the last number in
// it ("NaturalHistoryVolume1_19-35_librivox.m4b" → 35; the "4" of ".m4b"
// doesn't count); -1 for none.
func partNumber(name string) int {
	name = strings.TrimSuffix(name, path.Ext(name))
	if m := partPattern.FindAllStringSubmatch(name, -1); len(m) > 0 {
		if n, err := strconv.Atoi(m[len(m)-1][1]); err == nil {
			return n
		}
	}
	return lastNumber(name)
}

// lastNumber is the value of the last run of digits in name, -1 for none.
func lastNumber(name string) int {
	end := -1
	for i := len(name) - 1; i >= 0; i-- {
		if unicode.IsDigit(rune(name[i])) {
			end = i
			break
		}
	}
	if end < 0 {
		return -1
	}
	start := end
	for start > 0 && unicode.IsDigit(rune(name[start-1])) {
		start--
	}
	n, err := strconv.Atoi(name[start : end+1])
	if err != nil {
		return -1
	}
	return n
}

// CoverFile is the book's cover picture: its largest JPEG that isn't a
// thumbnail ("…_thumb.jpg", the archive's own "__ia_thumb.jpg"). "" when it
// has none; the book is added without a cover then.
func CoverFile(files []iarchive.File) string {
	best, bestSize := "", int64(-1)
	for _, f := range files {
		n := strings.ToLower(f.Name)
		if strings.Contains(n, "/") || strings.HasSuffix(n, "_thumb.jpg") {
			continue
		}
		if !strings.HasSuffix(n, ".jpg") && !strings.HasSuffix(n, ".jpeg") {
			continue
		}
		if f.Size > MaxCoverBytes {
			continue
		}
		if f.Size > bestSize {
			best, bestSize = f.Name, f.Size
		}
	}
	return best
}
