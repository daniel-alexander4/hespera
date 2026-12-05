package textbooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// OTLBook is one Open Textbook Library result.
type OTLBook struct {
	Title, Author, License, Year, Href string
}

// otlPage is a book's page on the Open Textbook Library: the only link a
// result opens.
var otlPage = regexp.MustCompile(`^https://open\.umn\.edu/opentextbooks/textbooks/[A-Za-z0-9-]{1,120}$`)

// OTLHome is the Open Textbook Library's front page.
const OTLHome = "https://" + OTLHost + "/opentextbooks/"

// OTLSearchURL is the Open Textbook Library's own search, for "More".
func OTLSearchURL(q string) string {
	return "https://" + OTLHost + "/opentextbooks/textbooks?" + url.Values{"q": {q}}.Encode()
}

// maxOTLQuery bounds what is sent as a search.
const maxOTLQuery = 100

// SearchOTL searches the Open Textbook Library. It returns its first page of
// results (ten) and how many it found in all.
func (c *Client) SearchOTL(ctx context.Context, q string) ([]OTLBook, int, error) {
	q = clean(q)
	if r := []rune(q); len(r) > maxOTLQuery {
		q = string(r[:maxOTLQuery])
	}
	if q == "" {
		return nil, 0, nil
	}
	resp, err := c.get(ctx, otlBase+"/opentextbooks/textbooks.json?"+url.Values{"q": {q}}.Encode(), "The Open Textbook Library")
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var buf strings.Builder
	if err := copyCapped(&buf, resp.Body, maxSearchBytes); err != nil {
		return nil, 0, err
	}
	return parseOTL([]byte(buf.String()))
}

func parseOTL(data []byte) ([]OTLBook, int, error) {
	var raw struct {
		Data []struct {
			Title        string `json:"title"`
			URL          string `json:"url"`
			License      string `json:"license"`
			Year         int    `json:"copyright_year"`
			Contributors []struct {
				Contribution string `json:"contribution"`
				First        string `json:"first_name"`
				Middle       string `json:"middle_name"`
				Last         string `json:"last_name"`
			} `json:"contributors"`
		} `json:"data"`
		Links struct {
			Total int `json:"total_count"`
		} `json:"links"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, 0, errors.New("the Open Textbook Library sent an answer Hespera couldn't read")
	}
	out := make([]OTLBook, 0, len(raw.Data))
	for _, d := range raw.Data {
		title := clean(d.Title)
		if title == "" || !otlPage.MatchString(d.URL) {
			continue
		}
		b := OTLBook{Title: title, Href: d.URL}
		if d.License != "" {
			b.License = ShortLicense(d.License)
		}
		if d.Year > 0 {
			b.Year = strconv.Itoa(d.Year)
		}
		for _, c := range d.Contributors {
			if c.Contribution != "Author" {
				continue
			}
			if b.Author = clean(c.First + " " + c.Middle + " " + c.Last); b.Author != "" {
				break
			}
		}
		out = append(out, b)
	}
	return out, raw.Links.Total, nil
}
