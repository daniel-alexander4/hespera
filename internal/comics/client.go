// Package comics is Books → Comics' view of the outside: Pepper&Carrot (whose
// episodes Hespera downloads and packs into CBZs), the Internet Archive's
// comics collection (searched through its API, opened in the user's browser),
// and links into the Digital Comic Museum and Comic Book Plus. Those two sit
// behind a Cloudflare browser check and an account; Hespera never contacts
// them — the user's own browser does, and Hespera picks the finished download
// out of their Downloads folder (internal/incoming). See CLAUDE.md.
package comics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"hespera/internal/iarchive"
)

// PepperCarrotHost is the one host this package's own client contacts; the
// Internet Archive is reached through internal/iarchive.
const PepperCarrotHost = "www.peppercarrot.com"

// Package vars so a test can point them at an httptest server.
var (
	pepperCarrotBase = "https://" + PepperCarrotHost
	archiveBase      = "https://" + iarchive.Host
)

const (
	// MaxEpisodeListBytes bounds Pepper&Carrot's episodes.json (35 KB in
	// Dec 2026).
	MaxEpisodeListBytes = 4 << 20
	// MaxPageBytes bounds one Pepper&Carrot page image (~450 KB at low-res).
	MaxPageBytes = 20 << 20
)

// ErrTooLarge reports a download past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// Client fetches from the Pepper&Carrot host and the Internet Archive's search
// API, and nothing else.
type Client struct {
	hc *http.Client
	ia *iarchive.Client
	ua string
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client {
	return &Client{
		ua: userAgent,
		ia: iarchive.NewClientAt(archiveBase, userAgent),
		hc: &http.Client{
			Timeout: 2 * time.Minute,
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

// --- the two sites only the user's browser visits ---------------------------------

// DCMHome is the Digital Comic Museum, where the user signs in.
const DCMHome = "https://digitalcomicmuseum.com/"

// DCMSearchAction is where the Digital Comic Museum's own search form posts
// (multipart, one field: "terms"). Its search has no GET form, so the tab
// renders the same form and the user's browser submits it.
const DCMSearchAction = "https://digitalcomicmuseum.com/index.php?ACT=dosearch"

// CBPHome is Comic Book Plus, where the user signs in.
const CBPHome = "https://comicbookplus.com/"

// CBPSearchURL searches Comic Book Plus for q. The site's own search box is a
// Google custom search, so this is the same search through Google, limited to
// the site.
func CBPSearchURL(q string) string {
	return "https://www.google.com/search?" + url.Values{"q": {"site:comicbookplus.com " + q}}.Encode()
}
