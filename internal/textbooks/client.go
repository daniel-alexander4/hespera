// Package textbooks is Books → Textbooks' view of the outside: OpenStax
// (Rice University's open college textbooks, whose catalog Hespera downloads
// and whose books it adds to the library as EPUBs built from OpenStax's
// online edition, or as the PDF when there is none) and the Open Textbook Library (the
// University of Minnesota's catalog of open textbooks, searched through its
// JSON API and opened in the user's browser, because each book lives on
// whatever site published it). See CLAUDE.md.
package textbooks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// The three hosts this package's client contacts.
const (
	OpenStaxHost       = "openstax.org"
	OpenStaxAssetsHost = "assets.openstax.org"
	OTLHost            = "open.umn.edu"
)

// Package vars so a test can point them at an httptest server.
var (
	openStaxBase = "https://" + OpenStaxHost
	otlBase      = "https://" + OTLHost
	// assetsBase is the only place a catalog's PDF or cover URL may point.
	assetsBase = "https://" + OpenStaxAssetsHost + "/"
)

const (
	// MaxCatalogBytes bounds OpenStax's catalog answer (1.0 MB for 130 books
	// in Dec 2026).
	MaxCatalogBytes = 16 << 20
	// MaxPDFBytes bounds one textbook PDF (the largest live in Dec 2026 ran
	// about 120 MB).
	MaxPDFBytes = 500 << 20
	// maxSearchBytes bounds one Open Textbook Library search answer.
	maxSearchBytes = 4 << 20
)

// ErrTooLarge reports a download past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// Client fetches from OpenStax and the Open Textbook Library, and nothing
// else.
type Client struct {
	hc *http.Client
	ua string
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client {
	return &Client{
		ua: userAgent,
		hc: &http.Client{
			// A textbook PDF can be a few hundred MB on a slow line.
			Timeout: 30 * time.Minute,
			// A redirect may only stay on the host the request went to, over
			// https: following one elsewhere would fetch a URL nobody checked.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
					return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
				}
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
}

func (c *Client) get(ctx context.Context, rawURL, site string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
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
			return nil, fmt.Errorf("%s has no such file", site)
		}
		return nil, fmt.Errorf("%s answered %s", site, resp.Status)
	}
	return resp, nil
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
