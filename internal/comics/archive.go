package comics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ArchiveItem is one Internet Archive item in the comics collection.
type ArchiveItem struct {
	ID, Title, Creator, Year string
}

// archiveID is an Internet Archive identifier: the only thing DetailsURL will
// build a link from.
var archiveID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// DetailsURL is the item's page on archive.org, opened in the user's browser,
// where they download it. "" for an identifier of the wrong shape.
func (a ArchiveItem) DetailsURL() string {
	if !archiveID.MatchString(a.ID) {
		return ""
	}
	return "https://" + ArchiveHost + "/details/" + url.PathEscape(a.ID)
}

// ArchiveSearchURL is archive.org's own search of the comics collection.
func ArchiveSearchURL(q string) string {
	return "https://" + ArchiveHost + "/search?" + url.Values{"query": {q}, "and[]": {`collection:"comics"`}}.Encode()
}

// archiveTerms keeps a query's words and drops search syntax (quotes,
// brackets, colons, wildcards), so what the user typed is searched as words
// and can never turn into a query of its own.
func archiveTerms(q string) string {
	var b strings.Builder
	for _, r := range q {
		switch {
		case r == ' ' || r == '-' || r == '\'' || r == '.':
			b.WriteRune(r)
		case r < 128 && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// ArchiveSearch searches the Internet Archive's comics collection, most
// downloaded first. Every item's copyright status is what its uploader said,
// which is often wrong; the page says so, and Hespera never downloads one.
func (c *Client) ArchiveSearch(ctx context.Context, q string, limit int) ([]ArchiveItem, error) {
	terms := archiveTerms(q)
	if terms == "" {
		return nil, nil
	}
	v := url.Values{
		// Title or creator only: a bare query matches descriptions too, and
		// sorted by downloads that put "Top Gun" first for "spirit" (live,
		// 2026-12-05).
		"q":      {"(title:(" + terms + ") OR creator:(" + terms + `)) AND collection:(comics) AND mediatype:(texts)`},
		"fl[]":   {"identifier", "title", "creator", "year"},
		"sort[]": {"downloads desc"},
		"rows":   {fmt.Sprint(limit)},
		"output": {"json"},
	}
	resp, err := c.get(ctx, archiveBase+"/advancedsearch.php?"+v.Encode(), "The Internet Archive")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var buf strings.Builder
	if err := copyCapped(&buf, resp.Body, maxAPIBytes); err != nil {
		return nil, err
	}
	var out struct {
		Response struct {
			Docs []struct {
				ID      string          `json:"identifier"`
				Title   json.RawMessage `json:"title"`
				Creator json.RawMessage `json:"creator"`
				Year    json.RawMessage `json:"year"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(buf.String()), &out); err != nil {
		return nil, errors.New("the Internet Archive sent an answer Hespera couldn't read")
	}
	items := make([]ArchiveItem, 0, len(out.Response.Docs))
	for _, d := range out.Response.Docs {
		if !archiveID.MatchString(d.ID) {
			continue
		}
		it := ArchiveItem{ID: d.ID, Title: firstString(d.Title), Creator: firstString(d.Creator), Year: firstString(d.Year)}
		if it.Title == "" {
			it.Title = d.ID
		}
		items = append(items, it)
	}
	return items, nil
}

// firstString reads a field the API sends as a string, a number, or a list
// of strings (creator, often), keeping the first.
func firstString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
		return strings.TrimSpace(list[0])
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}
