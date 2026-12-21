// Package gutenberg is Hespera's Project Gutenberg integration: the offline
// catalog parser and a client pinned to www.gutenberg.org.
//
// Search never touches the network. Gutenberg asks automated clients not to
// crawl its site and to use its machine-readable catalog instead, so Hespera
// downloads pg_catalog.csv.gz (~6 MB) once, stores it, and searches it locally.
// The only other request is the download of a book the user picked, built from
// its integer ebook number — a client never supplies a URL.
package gutenberg

import (
	"compress/gzip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Book is one text from the catalog. Authors holds only the credited authors —
// entries carrying a role ("[Illustrator]", "[Editor]", "[Translator]") are
// collaborators, and listing them as authors put "Howard Chandler Christy" among
// the Howards with 25 books he only drew for.
type Book struct {
	ID       int
	Title    string
	Language string
	// Issued is the date the book joined Gutenberg ("1998-06-01") as the
	// catalog writes it; "" when the row has none.
	Issued     string
	Authors    []string
	Subjects   []string
	Categories []string
}

// catalogHeader is the column set ParseCatalog depends on. A file whose header
// differs fails the parse rather than silently filling the wrong columns — a
// shifted Subjects column would turn every search into nonsense with no error.
var catalogHeader = []string{"Text#", "Type", "Issued", "Title", "Language", "Authors", "Subjects", "LoCC", "Bookshelves"}

// ErrHeader reports a catalog whose columns are not the ones this parser reads.
var ErrHeader = errors.New("gutenberg catalog: unexpected header")

// ParseCatalog reads pg_catalog.csv.gz and calls fn for every Text entry
// (audio books, datasets and images are skipped). It returns how many rows were
// malformed and skipped. Any fn error stops the parse and is returned.
func ParseCatalog(gz io.Reader, fn func(Book) error) (skipped int, err error) {
	zr, err := gzip.NewReader(gz)
	if err != nil {
		return 0, fmt.Errorf("gutenberg catalog: %w", err)
	}
	defer zr.Close()
	r := csv.NewReader(zr)
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	head, err := r.Read()
	if err != nil {
		return 0, fmt.Errorf("gutenberg catalog: %w", err)
	}
	if len(head) < len(catalogHeader) {
		return 0, ErrHeader
	}
	for i, name := range catalogHeader {
		if strings.TrimPrefix(head[i], "\ufeff") != name {
			return 0, fmt.Errorf("%w: column %d is %q, want %q", ErrHeader, i, head[i], name)
		}
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return skipped, nil
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				skipped++
				continue
			}
			return skipped, fmt.Errorf("gutenberg catalog: %w", err)
		}
		if len(rec) < len(catalogHeader) {
			skipped++
			continue
		}
		if rec[1] != "Text" {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSpace(rec[0]))
		if err != nil || id <= 0 {
			skipped++
			continue
		}
		b := Book{
			ID:       id,
			Title:    strings.TrimSpace(rec[3]),
			Language: strings.TrimSpace(rec[4]),
			Issued:   strings.TrimSpace(rec[2]),
		}
		for _, a := range splitList(rec[5]) {
			if !strings.Contains(a, "[") {
				b.Authors = append(b.Authors, a)
			}
		}
		b.Subjects = splitList(rec[6])
		for _, s := range splitList(rec[8]) {
			if c, ok := strings.CutPrefix(s, "Category: "); ok && c != "" {
				b.Categories = append(b.Categories, c)
			}
		}
		if err := fn(b); err != nil {
			return skipped, err
		}
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// HasLanguage reports whether a catalog language field ("en", "en; fr")
// includes code.
func HasLanguage(field, code string) bool {
	for _, l := range splitList(field) {
		if l == code {
			return true
		}
	}
	return false
}

// ShortTitle is the title's first line. Gutenberg stores subtitles after a
// newline ("Frankenstein\nOr, the Modern Prometheus"), which is right for the
// detail but too long for a card or a file name.
func ShortTitle(title string) string {
	first, _, cut := strings.Cut(title, "\n")
	first = strings.TrimSpace(first)
	if cut {
		// "My First Book:\nThe Experiences of …" — the colon introduced the
		// line that was cut, so it goes with it.
		first = strings.TrimRight(first, " :;,")
	}
	return first
}

var parenRe = regexp.MustCompile(`\s*\([^)]*\)`)

// DisplayName turns a catalog author ("Howard, Robert E. (Robert Ervin),
// 1906-1936") into the name a reader expects ("Robert E. Howard"): the
// expanded-forename parenthetical and the dates go, and "Surname, Forenames"
// flips. Anything without that shape ("Anonymous", "United States. Army") is
// returned as it stands.
func DisplayName(author string) string {
	s := parenRe.ReplaceAllString(author, "")
	var parts []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" || strings.ContainsAny(p, "0123456789") {
			continue
		}
		parts = append(parts, p)
	}
	switch len(parts) {
	case 0:
		return strings.TrimSpace(author)
	case 1:
		return parts[0]
	default:
		return parts[1] + " " + parts[0]
	}
}

// lifeRe is the dates part of a catalog author: "1775-1817", "1800?-1870",
// "?-1850", "1950-", "428? BCE-348? BCE". Each side is a year (a trailing ?
// marks it uncertain, BCE puts it before year 1) or a bare "?"; either side
// may be missing.
var lifeRe = regexp.MustCompile(`^(\d{1,4}\??(?: ?BCE)?|\?)? ?- ?(\d{1,4}\??(?: ?BCE)?|\?)?$`)

// Lifespan reads an author's years from a catalog author string ("Austen,
// Jane, 1775-1817"). text is how a list shows them ("1775–1817"); born is the
// birth year (negative before the common era) and hasBorn says the catalog
// gives one. A name with no dates, or dates in any other shape ("active 12th
// century"), gives text "": an unknown span is shown as unknown, never guessed.
func Lifespan(author string) (text string, born int, hasBorn bool) {
	parts := strings.Split(parenRe.ReplaceAllString(author, ""), ",")
	if len(parts) < 2 {
		return "", 0, false
	}
	m := lifeRe.FindStringSubmatch(strings.TrimSpace(parts[len(parts)-1]))
	if m == nil || !strings.ContainsAny(m[0], "0123456789") {
		return "", 0, false
	}
	from, to := spaceBCE(m[1]), spaceBCE(m[2])
	if strings.HasSuffix(from, " BCE") && strings.HasSuffix(to, " BCE") {
		// "428? BCE-348? BCE" reads once as "428?–348? BCE".
		from = strings.TrimSuffix(from, " BCE")
	}
	text = from + "–" + to
	if n, err := strconv.Atoi(strings.TrimRight(m[1], "? BCE")); err == nil && n > 0 {
		born, hasBorn = n, true
		if strings.HasSuffix(m[1], "BCE") {
			born = -n
		}
	}
	return text, born, hasBorn
}

// spaceBCE writes "428?BCE" as "428? BCE".
func spaceBCE(s string) string {
	if t, cut := strings.CutSuffix(s, "BCE"); cut {
		return strings.TrimSpace(t) + " BCE"
	}
	return s
}

// IssuedYear is the year of a catalog Issued date ("1998-06-01" → "1998"),
// "" when the date is missing or not in that shape.
func IssuedYear(issued string) string {
	if len(issued) < 4 {
		return ""
	}
	for _, c := range issued[:4] {
		if c < '0' || c > '9' {
			return ""
		}
	}
	if len(issued) > 4 && issued[4] != '-' {
		return ""
	}
	return issued[:4]
}

// maxNameBytes keeps each path component well inside every filesystem's
// 255-byte name limit, leaving room for the " (pg12345).epub" suffix.
const maxNameBytes = 120

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SafeName makes s usable as one path component on Linux, macOS and Windows:
// separators and the characters Windows forbids become spaces, control
// characters go, leading dots go (a dot-name is hidden, and the scanner and the
// watcher both skip hidden files), and trailing dots/spaces go (Windows strips
// them, so two names would collide). Empty input becomes fallback.
func SafeName(s, fallback string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune(' ')
		case unicode.IsControl(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if len(out) > maxNameBytes {
		cut := maxNameBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut]
	}
	out = strings.TrimLeft(out, ". ")
	out = strings.TrimRight(out, ". ")
	if out == "" {
		return fallback
	}
	if windowsReserved[strings.ToUpper(out)] {
		out += "_"
	}
	return out
}

// Folder is where books from Project Gutenberg went inside the user's own
// Books library before Free Resources; Hespera moves it out once (internal/web).
const Folder = "Project Gutenberg"

// RelPath is where a book lands inside the Free books library:
// "<Author>/<Title> (pg<id>).epub". The ebook number in the name keeps two
// editions of one title apart and makes "already in your library" a stat, not
// a search.
func RelPath(id int, title, author string) []string {
	dir := "Unknown author"
	if author != "" {
		dir = SafeName(DisplayName(author), dir)
	}
	name := SafeName(ShortTitle(title), "Untitled")
	return []string{dir, fmt.Sprintf("%s (pg%d).epub", name, id)}
}
