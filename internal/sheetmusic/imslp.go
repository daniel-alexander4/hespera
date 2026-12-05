package sheetmusic

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Work is one IMSLP work page found by a search.
type Work struct {
	Title    string // the page title, e.g. "Cello Suite No.1, BWV 1007 (Bach, Johann Sebastian)"
	Name     string // the title without the composer: "Cello Suite No.1, BWV 1007"
	Composer string // "Johann Sebastian Bach"
}

// ScoreFile is one score file listed on a work page.
type ScoreFile struct {
	Name        string // the wiki file name, e.g. "PMLP1458-Beethoven_sonata.pdf"
	Description string // "Complete Score", "Violin part", …
	Copyright   string // IMSLP's own label: "Public Domain", "Non-PD US", a Creative Commons licence…
	Edition     string // the publisher line, cleaned of wiki markup
}

// SplitWorkTitle separates IMSLP's "<work> (<Last>, <First>)" page title.
func SplitWorkTitle(title string) (name, composer string) {
	name = title
	if i := strings.LastIndex(title, " ("); i > 0 && strings.HasSuffix(title, ")") {
		name = title[:i]
		c := title[i+2 : len(title)-1]
		if last, first, ok := strings.Cut(c, ", "); ok {
			c = first + " " + last
		}
		composer = c
	}
	return name, composer
}

// IMSLPSearch finds up to limit work pages matching q, in IMSLP's own
// relevance order. Redirect pages (an alternative title such as "Moonlight
// sonata") are resolved to the work they point at, and a work reached twice
// is listed once.
func (c *Client) IMSLPSearch(ctx context.Context, q string, limit int) ([]Work, error) {
	var res struct {
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := c.api(ctx, url.Values{
		"action":      {"query"},
		"list":        {"search"},
		"srsearch":    {q},
		"srnamespace": {"0"},
		"srlimit":     {strconv.Itoa(limit)},
	}, &res); err != nil {
		return nil, err
	}
	titles := make([]string, 0, len(res.Query.Search))
	var redirects []string
	for _, s := range res.Query.Search {
		titles = append(titles, s.Title)
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(s.Snippet)), "#REDIRECT") {
			redirects = append(redirects, s.Title)
		}
	}
	target := map[string]string{}
	if len(redirects) > 0 {
		var rr struct {
			Query struct {
				Redirects []struct {
					From string `json:"from"`
					To   string `json:"to"`
				} `json:"redirects"`
			} `json:"query"`
		}
		// One request resolves them all; a failure just lists the redirect
		// pages as they are (IMSLP serves them, landing on the work).
		if err := c.api(ctx, url.Values{
			"action":    {"query"},
			"titles":    {strings.Join(redirects, "|")},
			"redirects": {"1"},
		}, &rr); err == nil {
			for _, r := range rr.Query.Redirects {
				target[r.From] = r.To
			}
		}
	}
	seen := map[string]bool{}
	out := make([]Work, 0, len(titles))
	for _, t := range titles {
		if to, ok := target[t]; ok {
			t = to
		}
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		name, composer := SplitWorkTitle(t)
		out = append(out, Work{Title: t, Name: name, Composer: composer})
	}
	return out, nil
}

// ErrNoWork is returned for a title IMSLP has no page for.
var ErrNoWork = errors.New("IMSLP has no page with that title")

// IMSLPWork lists the score files on one work page. Audio files are not
// listed; nor is anything else — this reads the page's file templates only.
func (c *Client) IMSLPWork(ctx context.Context, title string) ([]ScoreFile, error) {
	var res struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
		Parse struct {
			Wikitext struct {
				Text string `json:"*"`
			} `json:"wikitext"`
		} `json:"parse"`
	}
	if err := c.api(ctx, url.Values{
		"action":    {"parse"},
		"page":      {title},
		"prop":      {"wikitext"},
		"redirects": {"1"},
	}, &res); err != nil {
		return nil, err
	}
	if res.Error != nil {
		if res.Error.Code == "missingtitle" {
			return nil, ErrNoWork
		}
		return nil, errors.New("IMSLP couldn't read that page (" + res.Error.Code + ")")
	}
	return ParseWorkFiles(res.Parse.Wikitext.Text), nil
}

// maxWorkFiles bounds one work's list; the busiest pages hold a few hundred.
const maxWorkFiles = 500

var fileField = regexp.MustCompile(`^\|\s*File (Name|Description) (\d+)\s*=(.*)$`)

// ParseWorkFiles reads the {{#fte:imslpfile …}} blocks of a work page's
// wikitext. A block is one edition: one copyright label and publisher line,
// and one or more numbered files.
func ParseWorkFiles(wikitext string) []ScoreFile {
	var out []ScoreFile
	blocks := strings.Split(wikitext, "{{#fte:imslpfile")
	for _, b := range blocks[1:] {
		if i := strings.Index(b, "{{#fte:"); i >= 0 {
			b = b[:i] // the next template (an audio block, the page footer)
		}
		names := map[int]string{}
		descs := map[int]string{}
		var copyright, edition string
		var order []int
		for _, line := range strings.Split(b, "\n") {
			line = strings.TrimSpace(line)
			if m := fileField.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[2])
				v := strings.TrimSpace(m[3])
				if m[1] == "Name" {
					if _, dup := names[n]; !dup {
						order = append(order, n)
					}
					names[n] = v
				} else {
					descs[n] = v
				}
				continue
			}
			if v, ok := strings.CutPrefix(line, "|Copyright="); ok {
				copyright = StripWiki(v)
			} else if v, ok := strings.CutPrefix(line, "|Publisher Information="); ok {
				edition = publisherLine(v)
			}
		}
		for _, n := range order {
			name := strings.TrimSpace(names[n])
			if name == "" || strings.ContainsAny(name, "\n|{}[]") {
				continue
			}
			out = append(out, ScoreFile{
				Name:        name,
				Description: StripWiki(descs[n]),
				Copyright:   copyright,
				Edition:     edition,
			})
			if len(out) >= maxWorkFiles {
				return out
			}
		}
	}
	return out
}

var (
	wikiTemplate = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	wikiLink     = regexp.MustCompile(`\[\[(?:[^\]|]*\|)?([^\]]*)\]\]`)
	extLink      = regexp.MustCompile(`\[https?://[^\s\]]+\s*([^\]]*)\]`)
	htmlTag      = regexp.MustCompile(`<[^>]*>`)
	publisherTpl = regexp.MustCompile(`^\{\{P\|([^{}]*)\}\}`)
)

// StripWiki reduces a field to its plain text: templates dropped, links to
// their label, tags and emphasis quotes removed. Good enough for a label; it
// is never parsed further and is always rendered escaped.
func StripWiki(s string) string {
	for i := 0; i < 5 && strings.Contains(s, "{{"); i++ {
		s = wikiTemplate.ReplaceAllString(s, "")
	}
	s = wikiLink.ReplaceAllString(s, "$1")
	s = extLink.ReplaceAllString(s, "$1")
	s = htmlTag.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "'''", "")
	s = strings.ReplaceAll(s, "''", "")
	return cleanText(s)
}

// publisherLine turns IMSLP's {{P|Publisher|Imprint|City|Date|…}} into
// "Imprint, City, Date", or "Publisher, City, Date" when the imprint is
// empty; fields past the date are dropped. Anything that isn't the template
// is stripped like any other field.
func publisherLine(v string) string {
	if m := publisherTpl.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
		parts := strings.Split(m[1], "|")
		var keep []string
		// Fields: publisher (a link key), imprint, city, date, …
		for i, p := range parts {
			p = StripWiki(p)
			if p == "" || i == 0 && len(parts) > 1 && parts[1] != "" || i > 3 {
				continue
			}
			keep = append(keep, p)
		}
		return strings.Join(keep, ", ")
	}
	return StripWiki(v)
}

func decodeJSON(s string, out any) error {
	if err := json.Unmarshal([]byte(s), out); err != nil {
		return errors.New("IMSLP sent an answer Hespera couldn't read")
	}
	return nil
}
