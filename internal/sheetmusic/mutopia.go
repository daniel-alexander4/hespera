// Package sheetmusic is Books → Sheet music: the Mutopia Project's catalog
// (kept locally and searched here, like Project Gutenberg's), and the two
// libraries Hespera can only search and link to — IMSLP and CPDL.
//
// Rules for this package live in its CLAUDE.md.
package sheetmusic

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Piece is one Mutopia score, as its catalog file describes it.
type Piece struct {
	ID int
	// Dir and Name locate the piece's files under /ftp/ on the Mutopia host:
	// Dir is the composer folder with a trailing slash ("BachJS/BWV1007/"),
	// Name the piece's own folder. Both are checked at parse time against
	// pathPart, so neither can carry "..", a scheme or a query.
	Dir, Name string
	// The file names in that folder. LetterPDF is what Add downloads; it ends
	// in .zip for a multi-part piece (one PDF per part or movement).
	A4PDF, LetterPDF, Preview string

	Title, Composer, Opus, Lyricist, Instruments, Date, Style, Arranger, Source, Licence string
}

// Zipped reports whether the piece comes as a zip of PDFs.
func (p Piece) Zipped() bool { return strings.HasSuffix(strings.ToLower(p.LetterPDF), ".zip") }

// ComposerName is the composer without the life dates the catalog appends:
// "J. S. Bach (1685–1750)" → "J. S. Bach".
func (p Piece) ComposerName() string {
	c := strings.TrimSpace(p.Composer)
	if i := strings.LastIndex(c, " ("); i > 0 && strings.HasSuffix(c, ")") {
		c = strings.TrimSpace(c[:i])
	}
	return c
}

// The catalog file (datafiles/musiccache.dat) is the one the Mutopia site's
// own piece-info.cgi reads: a 12-digit byte offset on the first line, a jump
// table, then from that offset one record per piece, each introduced by a
// line of ten asterisks and made of a fixed sequence of lines.
const (
	recordSep = "**********\n"
	// recordLines is how many lines piece-info.cgi reads per record; the
	// fields Hespera uses are the first 23.
	recordLines = 23
	// MaxCatalogPieces bounds a parse (2,124 pieces in Dec 2026).
	MaxCatalogPieces = 50000
)

const (
	fID = iota
	fDir
	fName
	fLy
	fMidi
	fA4PS
	fA4PDF
	fLetPS
	fLetPDF
	fPreview
	fPreviewH
	fPreviewW
	fTitle
	fComposer
	fOpus
	fLyricist
	fFor
	fDate
	fStyle
	fMetre
	fArranger
	fSource
	fLicence
)

var (
	// dirPart is a composer folder path: one or more plain segments, each
	// ending in "/". fileName is one plain file or folder name.
	dirPart  = regexp.MustCompile(`^(?:[A-Za-z0-9_+-][A-Za-z0-9_.+-]*/)+$`)
	fileName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9_.+-]*$`)
)

func pathPart(s string) bool { return fileName.MatchString(s) && !strings.Contains(s, "..") }

// ParseCatalog reads a musiccache.dat file. A record whose paths are not plain
// names, or whose download is not a PDF or zip, is skipped and counted, never
// fatal: one bad row must not cost the user the catalog.
func ParseCatalog(data []byte) (pieces []Piece, skipped int, err error) {
	nl := bytes.IndexByte(data, '\n')
	if nl < 0 {
		return nil, 0, errors.New("not a Mutopia catalog: no header line")
	}
	off, err := strconv.Atoi(strings.TrimSpace(string(data[:nl])))
	if err != nil || off <= nl || off > len(data) {
		return nil, 0, errors.New("not a Mutopia catalog: bad record offset")
	}
	seen := map[int]bool{}
	for _, rec := range strings.Split(string(data[off:]), recordSep) {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		p, ok := parseRecord(rec)
		if !ok || seen[p.ID] {
			skipped++
			continue
		}
		seen[p.ID] = true
		pieces = append(pieces, p)
		if len(pieces) > MaxCatalogPieces {
			return nil, skipped, fmt.Errorf("the Mutopia catalog has more than %d pieces", MaxCatalogPieces)
		}
	}
	if len(pieces) == 0 {
		return nil, skipped, errors.New("the Mutopia catalog had no pieces in it")
	}
	return pieces, skipped, nil
}

func parseRecord(rec string) (Piece, bool) {
	ln := strings.Split(rec, "\n")
	if len(ln) < recordLines {
		return Piece{}, false
	}
	field := func(i int) string { return strings.TrimSpace(html.UnescapeString(ln[i])) }
	id, err := strconv.Atoi(strings.TrimSpace(ln[fID]))
	if err != nil || id <= 0 {
		return Piece{}, false
	}
	p := Piece{
		ID:          id,
		Dir:         strings.TrimSpace(ln[fDir]),
		Name:        strings.TrimSpace(ln[fName]),
		A4PDF:       strings.TrimSpace(ln[fA4PDF]),
		LetterPDF:   strings.TrimSpace(ln[fLetPDF]),
		Preview:     strings.TrimSpace(ln[fPreview]),
		Title:       field(fTitle),
		Composer:    field(fComposer),
		Opus:        field(fOpus),
		Lyricist:    field(fLyricist),
		Instruments: field(fFor),
		Date:        field(fDate),
		Style:       field(fStyle),
		Arranger:    field(fArranger),
		Source:      field(fSource),
		Licence:     field(fLicence),
	}
	if !dirPart.MatchString(p.Dir) || strings.Contains(p.Dir, "..") || !pathPart(p.Name) {
		return Piece{}, false
	}
	low := strings.ToLower(p.LetterPDF)
	if !pathPart(p.LetterPDF) || !(strings.HasSuffix(low, ".pdf") || strings.HasSuffix(low, ".zip")) {
		return Piece{}, false
	}
	if p.Preview != "" && !pathPart(p.Preview) {
		p.Preview = ""
	}
	if p.Title == "" {
		p.Title = p.Name
	}
	return p, true
}

// --- searching ------------------------------------------------------------------

// Facet kinds: the lists the page can show.
const (
	KindComposer   = "composer"
	KindInstrument = "instrument"
	KindStyle      = "style"
)

// Facet is a composer, instrumentation or style with how many pieces it holds.
type Facet struct {
	Value string
	Count int
}

// Catalog is a parsed catalog, held in memory: 2,124 pieces is a slice scan in
// well under a millisecond, so there is no index to keep. It is immutable once
// built — a refresh builds a new one — so readers need no lock.
type Catalog struct {
	pieces []Piece // sorted by title
	keys   []string
	byID   map[int]int
}

// NewCatalog sorts pieces by title, the order every list shows.
func NewCatalog(pieces []Piece) *Catalog {
	c := &Catalog{pieces: append([]Piece(nil), pieces...), byID: map[int]int{}}
	sort.SliceStable(c.pieces, func(i, j int) bool {
		a, b := SortKey(c.pieces[i].Title), SortKey(c.pieces[j].Title)
		if a != b {
			return a < b
		}
		return c.pieces[i].ID < c.pieces[j].ID
	})
	c.keys = make([]string, len(c.pieces))
	for i, p := range c.pieces {
		c.byID[p.ID] = i
		c.keys[i] = strings.ToLower(p.Title + "\x00" + p.Composer + "\x00" + p.Opus + "\x00" + p.Instruments + "\x00" + p.Lyricist)
	}
	return c
}

// Len is the number of pieces.
func (c *Catalog) Len() int { return len(c.pieces) }

// Piece looks one piece up by its Mutopia number — the check that an Add
// names a real catalog entry before anything is fetched.
func (c *Catalog) Piece(id int) (Piece, bool) {
	i, ok := c.byID[id]
	if !ok {
		return Piece{}, false
	}
	return c.pieces[i], true
}

// sortSkip is what a title's sort key skips at the front, matching
// gutenberg.TitleSort: quote marks, brackets, ellipses and dashes. Articles
// are kept.
const sortSkip = `"'“”‘’„«»()[]{}.…-–—_*¡¿ `

// SortKey is the order titles list in.
func SortKey(title string) string {
	return strings.ToLower(strings.TrimLeft(title, sortSkip))
}

// Search pages through pieces whose title, composer, opus, instrumentation or
// lyricist contains q; titles that start with q come first.
func (c *Catalog) Search(q string, limit, offset int) ([]Piece, int) {
	q = strings.ToLower(strings.TrimSpace(q))
	var first, rest []Piece
	for i, p := range c.pieces {
		if !strings.Contains(c.keys[i], q) {
			continue
		}
		if strings.HasPrefix(SortKey(p.Title), q) {
			first = append(first, p)
		} else {
			rest = append(rest, p)
		}
	}
	return page(append(first, rest...), limit, offset)
}

// List pages through the pieces carrying one exact composer, instrumentation
// or style, by title.
func (c *Catalog) List(kind, value string, limit, offset int) ([]Piece, int) {
	var out []Piece
	for _, p := range c.pieces {
		if facetValue(p, kind) == value {
			out = append(out, p)
		}
	}
	return page(out, limit, offset)
}

// Facets lists every value of kind with its count, largest first.
func (c *Catalog) Facets(kind string) []Facet {
	return c.MatchFacets(kind, "", 0)
}

// MatchFacets finds values of kind containing q (all when q is empty), most
// pieces first; limit 0 means no limit.
func (c *Catalog) MatchFacets(kind, q string, limit int) []Facet {
	q = strings.ToLower(strings.TrimSpace(q))
	counts := map[string]int{}
	for _, p := range c.pieces {
		v := facetValue(p, kind)
		if v == "" || (q != "" && !strings.Contains(strings.ToLower(v), q)) {
			continue
		}
		counts[v]++
	}
	out := make([]Facet, 0, len(counts))
	for v, n := range counts {
		out = append(out, Facet{Value: v, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func facetValue(p Piece, kind string) string {
	switch kind {
	case KindComposer:
		return p.Composer
	case KindInstrument:
		return p.Instruments
	case KindStyle:
		return p.Style
	}
	return ""
}

func page(all []Piece, limit, offset int) ([]Piece, int) {
	total := len(all)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return nil, total
	}
	end := total
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return all[offset:end], total
}

// --- where a piece lands ----------------------------------------------------------

// Folder is where sheet music went inside the user's own Books library before
// Free Resources; Hespera moves it out once (internal/web).
const Folder = "Sheet Music"

// RelPath is where a piece lands inside the Sheet music library:
// "<Composer>/<Title> (mutopia-<id>).pdf", or a folder of that
// name (no extension) for a zipped multi-part piece. The Mutopia number keeps
// two settings of one title apart and makes "already in your library" a stat.
// name is the safe-name function (gutenberg.SafeName), passed in so the two
// Books sources share one definition of a safe path component.
func RelPath(p Piece, name func(s, fallback string) string) []string {
	dir := name(p.ComposerName(), "Unknown composer")
	base := fmt.Sprintf("%s (mutopia-%d)", name(p.Title, "Untitled"), p.ID)
	if !p.Zipped() {
		base += ".pdf"
	}
	return []string{dir, base}
}

// IsPDF reports whether b starts like a PDF file.
func IsPDF(b []byte) bool { return bytes.HasPrefix(b, []byte("%PDF-")) }

// cleanText collapses whitespace and drops control characters.
func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
