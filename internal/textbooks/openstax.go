package textbooks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Folder is where textbooks go under a Books library.
const Folder = "Textbooks"

// Book is one OpenStax textbook in the saved catalog.
type Book struct {
	Slug     string   `json:"slug"`
	Title    string   `json:"title"`
	Authors  []string `json:"authors,omitempty"`
	Subjects []string `json:"subjects,omitempty"`
	License  string   `json:"license,omitempty"`
	PDF      string   `json:"pdf"`
	Cover    string   `json:"cover,omitempty"`
	// UUID is the book's id in OpenStax's content archive, which the EPUB is
	// built from. Empty in a catalog saved before the EPUB path existed, and
	// for a book the CMS gives none (one of 130 in Dec 2026): such a book is
	// added as its PDF.
	UUID string `json:"uuid,omitempty"`
}

// slugPattern is an OpenStax book slug, the Add form's key. Lowercase letters
// in any script: the Spanish editions' slugs are accented ("cálculo-volumen-1").
var slugPattern = regexp.MustCompile(`^[\p{Ll}\p{Nd}][\p{Ll}\p{Nd}-]{0,99}$`)

// Byline is the first two authors, then "and others".
func (b Book) Byline() string {
	switch len(b.Authors) {
	case 0:
		return ""
	case 1, 2:
		return strings.Join(b.Authors, " and ")
	}
	return b.Authors[0] + ", " + b.Authors[1] + " and others"
}

// ShortLicense names a Creative Commons licence the way its badge does
// ("Creative Commons Attribution-NonCommercial-ShareAlike License" →
// "CC BY-NC-SA"). Anything else comes back as given.
func ShortLicense(name string) string {
	n := strings.ToLower(name)
	if !strings.Contains(n, "attribution") {
		return clean(name)
	}
	parts := []string{"CC BY"}
	if strings.Contains(n, "noncommercial") || strings.Contains(n, "non-commercial") {
		parts = append(parts, "NC")
	}
	if strings.Contains(n, "noderiv") || strings.Contains(n, "no derivatives") {
		parts = append(parts, "ND")
	}
	if strings.Contains(n, "sharealike") || strings.Contains(n, "share alike") {
		parts = append(parts, "SA")
	}
	return strings.Join(parts, "-")
}

// catalogQuery is the one catalog request: every book, with only the fields
// the tab uses.
func catalogQuery() string {
	return "/apps/cms/api/v2/pages/?" + url.Values{
		"type":   {"books.Book"},
		"fields": {"title,book_state,cover_url,high_resolution_pdf_url,authors,book_subjects,license_name,book_uuid"},
		"limit":  {"250"},
	}.Encode()
}

// Catalog downloads OpenStax's book list, as sent, into w.
func (c *Client) Catalog(ctx context.Context, w io.Writer) error {
	resp, err := c.get(ctx, openStaxBase+catalogQuery(), "OpenStax")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxCatalogBytes)
}

// PDF downloads book b's PDF into w. Only a URL on OpenStax's own asset host
// is fetched.
func (c *Client) PDF(ctx context.Context, b Book, w io.Writer) error {
	if !onAssets(b.PDF) {
		return errors.New("that book's PDF isn't on OpenStax")
	}
	resp, err := c.get(ctx, b.PDF, "OpenStax")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxPDFBytes)
}

// ParseCatalog reads OpenStax's answer into the books Hespera offers: live
// ones only, each with a slug of the expected shape and a PDF on OpenStax's
// asset host, sorted by title. A catalog with none is an error, so a bad
// download never replaces a good list.
func ParseCatalog(data []byte) ([]Book, error) {
	var raw struct {
		Items []struct {
			Meta struct {
				Slug string `json:"slug"`
			} `json:"meta"`
			Title   string `json:"title"`
			State   string `json:"book_state"`
			Cover   string `json:"cover_url"`
			PDF     string `json:"high_resolution_pdf_url"`
			License string `json:"license_name"`
			UUID    string `json:"book_uuid"`
			Authors []struct {
				Value struct {
					Name string `json:"name"`
				} `json:"value"`
			} `json:"authors"`
			Subjects []struct {
				Name string `json:"subject_name"`
			} `json:"book_subjects"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("OpenStax sent a catalog Hespera couldn't read")
	}
	seen := map[string]bool{}
	var out []Book
	for _, it := range raw.Items {
		title := clean(it.Title)
		if it.State != "live" || title == "" || !slugPattern.MatchString(it.Meta.Slug) ||
			seen[it.Meta.Slug] || !onAssets(it.PDF) {
			continue
		}
		seen[it.Meta.Slug] = true
		b := Book{Slug: it.Meta.Slug, Title: title, License: clean(it.License), PDF: it.PDF}
		if onAssets(it.Cover) {
			b.Cover = it.Cover
		}
		if u := strings.ToLower(strings.TrimSpace(it.UUID)); uuidPattern.MatchString(u) {
			b.UUID = u
		}
		for _, a := range it.Authors {
			if n := clean(a.Value.Name); n != "" && len(b.Authors) < 8 {
				b.Authors = append(b.Authors, n)
			}
		}
		for _, s := range it.Subjects {
			if n := clean(s.Name); n != "" && !contains(b.Subjects, n) {
				b.Subjects = append(b.Subjects, n)
			}
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		return nil, errors.New("OpenStax's catalog had no books in it")
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out, nil
}

// onAssets reports whether u is a plain https URL on OpenStax's asset host:
// the only place a PDF is downloaded from or a cover is shown from.
func onAssets(u string) bool {
	if !strings.HasPrefix(u, assetsBase) || strings.ContainsAny(u, " \"'<>\\\r\n\t") {
		return false
	}
	p, err := url.Parse(u)
	return err == nil && p.User == nil && p.Host != ""
}

// clean collapses whitespace and drops control characters.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Matches reports whether b's title, authors or subjects hold every word of q.
func (b Book) Matches(q string) bool {
	hay := strings.ToLower(b.Title + " " + strings.Join(b.Authors, " ") + " " + strings.Join(b.Subjects, " "))
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}
