package sheetmusic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The two hosts this package's client contacts. CPDL is reached only by the
// user's browser, through a link (CPDLSearchURL): its site answers automated
// clients with a bot challenge, and so do IMSLP's file downloads, so neither
// is ever fetched from here. See CLAUDE.md.
const (
	MutopiaHost = "www.mutopiaproject.org"
	IMSLPHost   = "imslp.org"
)

// Package vars so a test can point them at an httptest server.
var (
	mutopiaBase = "https://" + MutopiaHost
	imslpAPI    = "https://" + IMSLPHost + "/api.php"
)

const (
	// MaxCatalogBytes bounds Mutopia's catalog file (1.0 MB in Dec 2026).
	MaxCatalogBytes = 16 << 20
	// MaxScoreBytes bounds one Mutopia download (PDF or zip of PDFs).
	MaxScoreBytes = 100 << 20
	// maxAPIBytes bounds one IMSLP API answer; a work page's wikitext runs to
	// tens of KB.
	maxAPIBytes = 8 << 20
)

// ErrTooLarge reports a download past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// Client fetches from the Mutopia host and the IMSLP API, and nothing else.
type Client struct {
	hc *http.Client
	ua string
}

// NewClient builds the client. userAgent identifies the app and its project
// page, the way Gutenberg's client does.
func NewClient(userAgent string) *Client {
	return &Client{
		ua: userAgent,
		hc: &http.Client{
			Timeout: 3 * time.Minute,
			// A redirect may only stay on the host the request went to, over
			// https: neither site needs more, and following one elsewhere would
			// make this client fetch a URL nobody checked.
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

// --- Mutopia ---------------------------------------------------------------------

// fileURL is a file in a piece's folder. Dir, Name and file are plain names
// (checked by ParseCatalog), so the URL cannot leave /ftp/ on the host.
func (p Piece) fileURL(base, file string) string {
	return base + "/ftp/" + p.Dir + p.Name + "/" + file
}

// PreviewURL is the piece's first-bars image, hotlinked by the browser with no
// referrer (the server never fetches it). "" when the piece has none.
func (p Piece) PreviewURL() string {
	if p.Preview == "" {
		return ""
	}
	return p.fileURL("https://"+MutopiaHost, p.Preview)
}

// PageURL is the piece's page on the Mutopia site.
func (p Piece) PageURL() string {
	return fmt.Sprintf("https://%s/cgibin/piece-info.cgi?id=%d", MutopiaHost, p.ID)
}

// MutopiaCatalog streams the catalog file into w, capped at MaxCatalogBytes.
func (c *Client) MutopiaCatalog(ctx context.Context, w io.Writer) error {
	resp, err := c.get(ctx, mutopiaBase+"/datafiles/musiccache.dat", "The Mutopia Project")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxCatalogBytes)
}

// MutopiaScore streams a piece's Letter-size PDF (or zip of PDFs) into w.
func (c *Client) MutopiaScore(ctx context.Context, p Piece, w io.Writer) error {
	if !pathPart(p.LetterPDF) || !dirPart.MatchString(p.Dir) || strings.Contains(p.Dir, "..") || !pathPart(p.Name) {
		return errors.New("not a valid Mutopia piece")
	}
	resp, err := c.get(ctx, p.fileURL(mutopiaBase, p.LetterPDF), "The Mutopia Project")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return copyCapped(w, resp.Body, MaxScoreBytes)
}

// --- IMSLP ---------------------------------------------------------------------------

// WorkURL is a work's page on IMSLP.
func WorkURL(title string) string {
	return "https://" + IMSLPHost + "/wiki/" + wikiPath(title)
}

// IMSLPFileURL is a score file's page on IMSLP — where the user's browser
// downloads it (IMSLP checks for a human there, so Hespera never does).
func IMSLPFileURL(name string) string {
	return "https://" + IMSLPHost + "/wiki/" + wikiPath("File:"+name)
}

// CPDLSearchURL is CPDL's own search page for q, opened in the user's browser.
func CPDLSearchURL(q string) string {
	return "https://www.cpdl.org/wiki/index.php?" + url.Values{"title": {"Special:Search"}, "search": {q}}.Encode()
}

// IMSLPSearchURL is IMSLP's own search page for q.
func IMSLPSearchURL(q string) string {
	return "https://" + IMSLPHost + "/index.php?" + url.Values{"title": {"Special:Search"}, "search": {q}}.Encode()
}

// wikiPath is a MediaWiki page title as a URL path segment: spaces become
// underscores and everything else is escaped, so a title can never add a
// path, query or fragment.
func wikiPath(title string) string {
	return url.PathEscape(strings.ReplaceAll(title, " ", "_"))
}

func (c *Client) api(ctx context.Context, params url.Values, out any) error {
	params.Set("format", "json")
	resp, err := c.get(ctx, imslpAPI+"?"+params.Encode(), "IMSLP")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var buf strings.Builder
	if err := copyCapped(&buf, resp.Body, maxAPIBytes); err != nil {
		return err
	}
	return decodeJSON(buf.String(), out)
}
