package comics

import (
	"context"
	"net/url"

	"hespera/internal/iarchive"
)

// ArchiveItem is one Internet Archive item in the comics collection.
type ArchiveItem struct {
	ID, Title, Creator, Year string
}

// DetailsURL is the item's page on archive.org, opened in the user's browser,
// where they download it. "" for an identifier of the wrong shape.
func (a ArchiveItem) DetailsURL() string { return iarchive.DetailsURL(a.ID) }

// ArchiveSearchURL is archive.org's own search of the comics collection.
func ArchiveSearchURL(q string) string {
	return "https://" + iarchive.Host + "/search?" + url.Values{"query": {q}, "and[]": {`collection:"comics"`}}.Encode()
}

// archiveFilter is the comics collection's printed comics.
const archiveFilter = `collection:(comics) AND mediatype:(texts)`

// ArchiveSearch searches the Internet Archive's comics collection, most
// downloaded first. Every item's copyright status is what its uploader said,
// which is often wrong; the page says so, and Hespera never downloads one.
func (c *Client) ArchiveSearch(ctx context.Context, q string, limit int) ([]ArchiveItem, error) {
	terms := iarchive.Terms(q)
	if terms == "" {
		return nil, nil
	}
	docs, err := c.ia.Search(ctx, archiveFilter, terms, limit)
	if err != nil {
		return nil, err
	}
	items := make([]ArchiveItem, 0, len(docs))
	for _, d := range docs {
		items = append(items, ArchiveItem{ID: d.ID, Title: d.Title, Creator: d.Creator, Year: d.Year})
	}
	return items, nil
}
