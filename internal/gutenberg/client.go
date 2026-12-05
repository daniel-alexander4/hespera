package gutenberg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Host is the only host this client contacts.
const Host = "www.gutenberg.org"

// catalogURL is a package var so a test can point it at an httptest server
// (the githubLatestURL / itunesSearchURL seam).
var catalogURL = "https://" + Host + "/cache/epub/feeds/pg_catalog.csv.gz"

// EPUBURL is the download for one ebook: the EPUB3 edition with images, from
// Gutenberg's file cache. Going straight to the cache skips the /ebooks/
// redirect hop the website uses.
func EPUBURL(id int) string {
	return fmt.Sprintf("https://%s/cache/epub/%d/pg%d-images-3.epub", Host, id, id)
}

// CoverURL is the cover image a browser shows on a result card. The server
// never fetches it: the browser hotlinks it with no referrer, the way podcast
// art and un-owned TMDB posters are shown.
func CoverURL(id int) string {
	return fmt.Sprintf("https://%s/cache/epub/%d/pg%d.cover.medium.jpg", Host, id, id)
}

const (
	// MaxCatalogBytes bounds the compressed catalog (5.6 MB in Nov 2026).
	MaxCatalogBytes = 32 << 20
	// MaxBookBytes bounds one EPUB. Most are under 1 MB; heavily illustrated
	// ones run to tens of MB.
	MaxBookBytes = 100 << 20
)

// ErrTooLarge reports a download past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// Client fetches from www.gutenberg.org and nothing else.
type Client struct {
	hc *http.Client
	ua string
}

// NewClient builds the client. userAgent must identify the app and give a way
// to reach its developer: Gutenberg blocks automated clients it cannot
// identify.
func NewClient(userAgent string) *Client {
	return &Client{
		ua: userAgent,
		hc: &http.Client{
			Timeout: 3 * time.Minute,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" || req.URL.Host != Host {
					return fmt.Errorf("refusing redirect off %s to %s", Host, req.URL.Redacted())
				}
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
}

func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("Project Gutenberg has no EPUB file for this book")
		}
		return nil, fmt.Errorf("Project Gutenberg answered %s", resp.Status)
	}
	return resp, nil
}

// Catalog streams the compressed catalog into w, capped at MaxCatalogBytes.
func (c *Client) Catalog(ctx context.Context, w io.Writer) error {
	resp, err := c.get(ctx, catalogURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxCatalogBytes)
}

// EPUB streams one book into w, capped at MaxBookBytes.
func (c *Client) EPUB(ctx context.Context, id int, w io.Writer) error {
	if id <= 0 {
		return fmt.Errorf("invalid ebook number %d", id)
	}
	resp, err := c.get(ctx, EPUBURL(id))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxBookBytes)
}

func copyCapped(w io.Writer, r io.Reader, max int64) error {
	n, err := io.Copy(w, io.LimitReader(r, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return ErrTooLarge
	}
	return nil
}
