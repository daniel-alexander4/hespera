// Package iarchive is Hespera's one client for the Internet Archive
// (archive.org): its search API, an item's file list, and file downloads.
// Books → Comics searches it (and opens results in the user's browser);
// Audiobooks → Free audiobooks searches LibriVox's uploads and downloads their
// m4b files; TV → Free shows searches MIT OpenCourseWare's and the Prelinger
// Archives' uploads and downloads their videos.
//
// Every request goes to archive.org over https. A download answers with a
// redirect to whichever storage server holds the file (dn710308.ca.archive.org,
// ia800300.us.archive.org, …), so a redirect may go to archive.org or any host
// under it, over https, and nowhere else.
package iarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Host is the Internet Archive's site; downloads may be redirected to hosts
// under it.
const Host = "archive.org"

const (
	// maxAPIBytes bounds one search answer or one item's metadata (a large
	// LibriVox item's file list is ~150 KB).
	maxAPIBytes = 8 << 20
	// apiTimeout bounds a search or metadata request; a download is bounded by
	// its caller's context instead (an audiobook runs to 600 MB).
	apiTimeout = 30 * time.Second
)

// MaxResults is as deep as the search pages: asking for a page that reaches
// past the 10,000th result is refused with DEEP_PAGING (measured
// 2026-12-05).
const MaxResults = 10000

// ErrTooLarge reports a download or answer past its cap.
var ErrTooLarge = errors.New("download is larger than the size limit")

// idPattern is an Internet Archive identifier: the only thing a URL is built
// from.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// ValidID reports whether id has the shape of an Internet Archive identifier.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// DetailsURL is the item's page on archive.org, "" for an identifier of the
// wrong shape.
func DetailsURL(id string) string {
	if !ValidID(id) {
		return ""
	}
	return "https://" + Host + "/details/" + url.PathEscape(id)
}

// CoverURL is archive.org's own picture for the item (its cover, for a
// LibriVox book), "" for an identifier of the wrong shape.
func CoverURL(id string) string {
	if !ValidID(id) {
		return ""
	}
	return "https://" + Host + "/services/img/" + url.PathEscape(id)
}

// Terms keeps a query's words and drops search syntax (quotes, brackets,
// colons, wildcards), so what the user typed is searched as words and can
// never turn into a query of its own.
func Terms(q string) string {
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

// Doc is one search result.
type Doc struct {
	ID, Title, Creator, Year, Language, Runtime string
	Downloads                                   int64
}

// File is one file of an item. Source is "original" for a file the uploader
// sent and "derivative" for one the archive made from it; Original is, for a
// derivative, the name of the file it was made from (itself possibly a
// derivative); SHA1 is the archive's checksum of the file, so a download can
// be checked against it. Track, Album and Length are an audio file's tags as
// the archive read them ("01" or "3/12", "06/23/44, episode 1", "1785.68"
// seconds or "29:45"), "" when it has none.
type File struct {
	Name, Format, Source, Title, Original, SHA1 string
	Track, Album, Length                        string
	Size                                        int64
}

// Item is an item's own description and its files, from its metadata.
// Description is the uploader's text, often HTML; LicenseURL is the licence
// the uploader named, "" when none.
type Item struct {
	Title, Creator, Description, LicenseURL string
	// Date is the item's own date as the uploader wrote it ("1977-05-08",
	// sometimes with a time); a concert's is the night it was played.
	Date  string
	Files []File
}

// Client talks to archive.org and nothing else.
type Client struct {
	base string
	hc   *http.Client
	ua   string
}

// NewClient builds the client; userAgent names the app and its project page.
func NewClient(userAgent string) *Client { return NewClientAt("https://"+Host, userAgent) }

// NewClientAt is NewClient against another base URL — a test's server.
func NewClientAt(base, userAgent string) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"),
		ua:   userAgent,
		hc: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if !redirectAllowed(req.URL) {
					return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
				}
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
}

// Transport swaps the HTTP transport — a test's TLS server's.
func (c *Client) Transport(rt http.RoundTripper) { c.hc.Transport = rt }

// redirectAllowed: https, to archive.org or a host under it. A redirect
// anywhere else would fetch a URL nobody checked.
func redirectAllowed(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == Host || strings.HasSuffix(h, "."+Host)
}

func (c *Client) get(ctx context.Context, rawURL string) (*http.Response, error) {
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
			return nil, errors.New("the Internet Archive has no such file")
		}
		return nil, fmt.Errorf("the Internet Archive answered %s", resp.Status)
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	resp, err := c.get(ctx, rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var buf strings.Builder
	if err := copyCapped(&buf, resp.Body, maxAPIBytes); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(buf.String()), v); err != nil {
		return errors.New("the Internet Archive sent an answer Hespera couldn't read")
	}
	return nil
}

// Search runs filter — a fixed query of Hespera's own, never user text — and,
// when terms is not empty, narrows it to items where each word is in the
// title or the creator ("pride austen" finds Jane Austen's Pride and
// Prejudice). terms must already be Terms' output. Results come most
// downloaded first.
func (c *Client) Search(ctx context.Context, filter, terms string, rows int) ([]Doc, error) {
	docs, _, err := c.SearchPage(ctx, filter, terms, rows, 1)
	return docs, err
}

// SearchPage is Search's page-th page (from 1) of rows results, with the
// number of items the whole search matches.
func (c *Client) SearchPage(ctx context.Context, filter, terms string, rows, page int) ([]Doc, int, error) {
	return c.SearchSorted(ctx, filter, terms, "", rows, page)
}

// Sort keys a list view may ask the archive to order by, mapped to the
// archive's own sort fields. Anything else is the default, most downloaded
// first, so a value from a URL can never reach the query as written.
var sortFields = map[string]string{
	"title":     "titleSorter",
	"creator":   "creatorSorter",
	"year":      "year",
	"downloads": "downloads",
}

// SortParam is the archive's sort[] value for key (see sortFields), or
// "downloads desc" for an unknown or empty key.
func SortParam(key string, desc bool) string {
	f, ok := sortFields[key]
	if !ok {
		return "downloads desc"
	}
	if desc {
		return f + " desc"
	}
	return f + " asc"
}

// SearchSorted is SearchPage ordered by sort, a SortParam value; "" is
// most downloaded first. Downloads break ties so a page boundary is stable.
func (c *Client) SearchSorted(ctx context.Context, filter, terms, sort string, rows, page int) ([]Doc, int, error) {
	if sort == "" {
		sort = "downloads desc"
	}
	sorts := []string{sort}
	if !strings.HasPrefix(sort, "downloads ") {
		sorts = append(sorts, "downloads desc")
	}
	if page < 1 {
		page = 1
	}
	q := filter
	if clauses := wordClauses(terms); clauses != "" {
		q = clauses + " AND " + filter
	}
	v := url.Values{
		"q":      {q},
		"fl[]":   {"identifier", "title", "creator", "year", "language", "runtime", "downloads"},
		"sort[]": sorts,
		"rows":   {fmt.Sprint(rows)},
		"page":   {fmt.Sprint(page)},
		"output": {"json"},
	}
	var out struct {
		Response struct {
			NumFound int `json:"numFound"`
			Docs     []struct {
				ID        string          `json:"identifier"`
				Title     json.RawMessage `json:"title"`
				Creator   json.RawMessage `json:"creator"`
				Year      json.RawMessage `json:"year"`
				Language  json.RawMessage `json:"language"`
				Runtime   json.RawMessage `json:"runtime"`
				Downloads json.RawMessage `json:"downloads"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := c.getJSON(ctx, c.base+"/advancedsearch.php?"+v.Encode(), &out); err != nil {
		return nil, 0, err
	}
	docs := make([]Doc, 0, len(out.Response.Docs))
	for _, d := range out.Response.Docs {
		if !ValidID(d.ID) {
			continue
		}
		doc := Doc{ID: d.ID, Title: FirstString(d.Title), Creator: FirstString(d.Creator),
			Year: FirstString(d.Year), Language: FirstString(d.Language), Runtime: FirstString(d.Runtime)}
		fmt.Sscan(FirstString(d.Downloads), &doc.Downloads)
		if doc.Title == "" {
			doc.Title = d.ID
		}
		docs = append(docs, doc)
	}
	return docs, out.Response.NumFound, nil
}

// Lookup finds the item with identifier id among filter's results. ok is
// false for anything else on archive.org: an add downloads only what this
// returns, so the browser can't point it at any other item.
func (c *Client) Lookup(ctx context.Context, filter, id string) (Doc, bool, error) {
	if !ValidID(id) {
		return Doc{}, false, nil
	}
	// ValidID's alphabet holds no quote, so id can't leave the phrase.
	docs, err := c.Search(ctx, filter+` AND identifier:"`+id+`"`, "", 2)
	if err != nil {
		return Doc{}, false, err
	}
	for _, d := range docs {
		if d.ID == id {
			return d, true, nil
		}
	}
	return Doc{}, false, nil
}

// wordClauses is one "(title:(w) OR creator:(w))" per word of terms, joined
// by AND. Title or creator only: a bare query matches descriptions too, and
// sorted by downloads that put "Top Gun" first for "spirit" (live,
// 2026-12-05). Words are lowercased so a typed AND/OR/NOT is a word and not
// an operator (the archive's search is case-blind), and lose a leading
// "-" so one can't negate.
func wordClauses(terms string) string {
	var clauses []string
	for _, w := range strings.Fields(strings.ToLower(terms)) {
		if w = strings.TrimLeft(w, "-'."); w != "" {
			clauses = append(clauses, "(title:("+w+") OR creator:("+w+"))")
		}
	}
	return strings.Join(clauses, " AND ")
}

// Files lists an item's files, as its metadata names them.
func (c *Client) Files(ctx context.Context, id string) ([]File, error) {
	it, err := c.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	return it.Files, nil
}

// Item reads an item's metadata: its title, creator, description and licence,
// and its files. A file whose name holds ".." or starts with "/" is dropped.
func (c *Client) Item(ctx context.Context, id string) (Item, error) {
	if !ValidID(id) {
		return Item{}, errors.New("not an Internet Archive identifier")
	}
	var out struct {
		Metadata struct {
			Title       json.RawMessage `json:"title"`
			Creator     json.RawMessage `json:"creator"`
			Description json.RawMessage `json:"description"`
			LicenseURL  json.RawMessage `json:"licenseurl"`
			Date        json.RawMessage `json:"date"`
		} `json:"metadata"`
		Files []struct {
			Name     string          `json:"name"`
			Format   string          `json:"format"`
			Source   string          `json:"source"`
			Title    json.RawMessage `json:"title"`
			Original json.RawMessage `json:"original"`
			SHA1     string          `json:"sha1"`
			Size     json.RawMessage `json:"size"`
			Track    json.RawMessage `json:"track"`
			Album    json.RawMessage `json:"album"`
			Length   json.RawMessage `json:"length"`
		} `json:"files"`
	}
	if err := c.getJSON(ctx, c.base+"/metadata/"+url.PathEscape(id), &out); err != nil {
		return Item{}, err
	}
	m := out.Metadata
	it := Item{Title: FirstString(m.Title), Creator: FirstString(m.Creator),
		Description: FirstString(m.Description), LicenseURL: FirstString(m.LicenseURL),
		Date: FirstString(m.Date)}
	it.Files = make([]File, 0, len(out.Files))
	for _, f := range out.Files {
		if f.Name == "" || strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") {
			continue
		}
		file := File{Name: f.Name, Format: f.Format, Source: f.Source, Title: FirstString(f.Title),
			Original: FirstString(f.Original), SHA1: strings.ToLower(f.SHA1),
			Track: FirstString(f.Track), Album: FirstString(f.Album), Length: FirstString(f.Length)}
		fmt.Sscan(FirstString(f.Size), &file.Size)
		it.Files = append(it.Files, file)
	}
	return it, nil
}

// FileURL is the https address of one of item id's files, each path segment
// escaped ("#", "?" and "&" occur in real names), "" for an identifier or a
// name Download would refuse. The address answers with a redirect to the
// storage server that holds the file.
func FileURL(id, name string) string {
	if !ValidID(id) || name == "" || strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
		return ""
	}
	return "https://" + Host + "/download/" + url.PathEscape(id) + "/" + escapePath(name)
}

func escapePath(name string) string {
	segs := strings.Split(name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// Download copies one of item id's files into w, refusing more than max bytes.
// name is one of Files' names; each path segment is escaped.
func (c *Client) Download(ctx context.Context, id, name string, w io.Writer, max int64) error {
	if !ValidID(id) || name == "" || strings.Contains(name, "..") {
		return errors.New("not an Internet Archive file")
	}
	resp, err := c.get(ctx, c.base+"/download/"+url.PathEscape(id)+"/"+escapePath(name))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > max {
		return ErrTooLarge
	}
	return copyCapped(w, resp.Body, max)
}

// Cover copies archive.org's own picture for item id (CoverURL's image: a
// course's or film's thumbnail, a collection's logo) into w, refusing more
// than max bytes. The bytes are whatever the archive sent: a caller checks
// they are an image before keeping them.
func (c *Client) Cover(ctx context.Context, id string, w io.Writer, max int64) error {
	if !ValidID(id) {
		return errors.New("not an Internet Archive identifier")
	}
	resp, err := c.get(ctx, c.base+"/services/img/"+url.PathEscape(id))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > max {
		return ErrTooLarge
	}
	return copyCapped(w, resp.Body, max)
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

// FirstString reads a field the API sends as a string, a number, or a list of
// strings (creator, often), keeping the first.
func FirstString(raw json.RawMessage) string {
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
