// Package museums is Free Resources → Museum art: public-domain paintings,
// prints and objects from the Art Institute of Chicago and The Metropolitan
// Museum of Art, both CC0 with keyless JSON APIs. A work is found through the
// museum's own search, and an add downloads one screen-sized picture of it.
// Rules: internal/museums/CLAUDE.md.
package museums

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"hespera/internal/gutenberg"
)

// The hosts a client ever talks to. Everything else — a redirect, an image
// URL a museum's answer names — is refused.
const (
	AICHost      = "api.artic.edu"
	AICImageHost = "www.artic.edu"
	MetHost      = "collectionapi.metmuseum.org"
	MetImageHost = "images.metmuseum.org"
)

// Sources, as a work's key names them ("aic-28560", "met-10065").
const (
	AIC = "aic"
	Met = "met"
)

const (
	// MaxImageBytes caps one downloaded picture. The Met's originals measured
	// 2.3–3.6 MB (2026-12-09), AIC's 1686-wide copy 0.9 MB.
	MaxImageBytes = 40 << 20
	// MaxPreviewBytes caps one card picture fetched for the page.
	MaxPreviewBytes = 4 << 20
	// maxAPIBytes caps one JSON answer (an AIC page of 60 is ~40 KB).
	maxAPIBytes = 4 << 20
	// apiTimeout bounds one search or object request.
	apiTimeout = 20 * time.Second
	// AICMaxResults is how far AIC pages: past 10,000 results it answers 403
	// (page 167 of 60, measured 2026-12-09).
	AICMaxResults = 10000
	// MetPageSize is the Met's page: its search returns ids only, each work
	// is one more request, and those took a median 3.8–5.1 s (2026-12-09).
	MetPageSize = 24
	// metFanOut is how many object requests run at once (the Met asks for no
	// more than 80 a second).
	metFanOut = 12
	// metCacheMax bounds the in-memory object cache.
	metCacheMax = 5000
)

// AICPreviewWidth and AICImageWidth are the IIIF widths asked for: AIC's
// documentation names 843 and 1686 as the sizes its cache keeps, and the full
// image is refused (403). A picture narrower than the width asked for is
// refused too (IIIF won't enlarge: a 557-pixel work answered 403 to 1686,
// measured 2026-12-09), so AICWidth asks for its own width instead.
const (
	AICPreviewWidth = 400
	AICImageWidth   = 1686
)

// ErrTooLarge is a picture past the cap.
var ErrTooLarge = errors.New("the picture is larger than Hespera will download")

// Work is one artwork. ImageID is AIC's IIIF identifier; ImageURL and
// PreviewURL are the Met's original and web-large pictures.
type Work struct {
	Source, ID           string
	Title, Artist, Date  string
	ImageID              string
	ImageURL, PreviewURL string
	// Width is an AIC picture's full width in pixels (thumbnail.width, which
	// is the IIIF image's own), 0 when the museum didn't say.
	Width int
}

// AICWidth is the IIIF width to ask for when want is wanted and the picture
// is full pixels wide: want, or the picture's own width when it is narrower.
// An unknown width (0) asks for want.
func AICWidth(want, full int) int {
	if full > 0 && full < want {
		return full
	}
	return want
}

// Key is the work's id across both sources: "aic-<id>" or "met-<id>".
func (w Work) Key() string { return w.Source + "-" + w.ID }

// Museum is the source's name, as its credit line gives it.
func (w Work) Museum() string {
	if w.Source == Met {
		return "The Metropolitan Museum of Art"
	}
	return "The Art Institute of Chicago"
}

// Folder is the source's folder inside the Museum art library.
func (w Work) Folder() string { return FolderFor(w.Source) }

// FolderFor is a source's folder inside the Museum art library.
func FolderFor(source string) string {
	if source == Met {
		return "The Met"
	}
	return "Art Institute of Chicago"
}

// Caption is the credit AIC asks for — "Artist. Title, Date. The Art
// Institute of Chicago." — and the same form for The Met. A part that is
// empty is left out.
func Caption(title, artist, date, museum string) string {
	var b strings.Builder
	if artist != "" {
		b.WriteString(strings.TrimRight(artist, "."))
		b.WriteString(". ")
	}
	t := strings.TrimSpace(title)
	if t == "" {
		t = "Untitled"
	}
	b.WriteString(t)
	if date != "" {
		b.WriteString(", ")
		b.WriteString(date)
	}
	b.WriteString(". ")
	b.WriteString(museum)
	b.WriteString(".")
	return b.String()
}

// Caption is the work's credit line.
func (w Work) Caption() string { return Caption(w.Title, w.Artist, w.Date, w.Museum()) }

// FileName is the picture's name in its source folder:
// "<Artist> - <Title> (<Date>) [aic-<id>].jpg". The key in the name keeps two
// works of one title apart and makes "already added" a stat.
func (w Work) FileName() string {
	name := strings.TrimSpace(w.Title)
	if name == "" {
		name = "Untitled"
	}
	if w.Artist != "" {
		name = w.Artist + " - " + name
	}
	if w.Date != "" {
		name += " (" + w.Date + ")"
	}
	return gutenberg.SafeName(name, "Untitled") + " [" + w.Key() + "].jpg"
}

var keyPattern = regexp.MustCompile(`^(aic|met)-([1-9][0-9]{0,9})$`)

// ParseKey reads "aic-<id>" or "met-<id>".
func ParseKey(key string) (source, id string, ok bool) {
	m := keyPattern.FindStringSubmatch(key)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

var nameKey = regexp.MustCompile(` \[((?:aic|met)-[0-9]+)\]$`)

// KeyInName is the work key a downloaded picture's name carries, and the name
// without it ("Vincent van Gogh - The Bedroom (1889)"); key is "" for any
// other picture.
func KeyInName(base string) (key, rest string) {
	m := nameKey.FindStringSubmatchIndex(base)
	if m == nil {
		return "", base
	}
	return base[m[2]:m[3]], base[:m[0]]
}

var imageIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidImageID reports whether s is an AIC IIIF identifier (a UUID).
func ValidImageID(s string) bool { return imageIDPattern.MatchString(s) }

// Client talks to the two museums and nothing else.
type Client struct {
	hc                         *http.Client
	ua                         string
	aicBase, metBase, iiifBase string

	mu    sync.Mutex
	works map[string]metEntry // the Met's object answers, by id
}

type metEntry struct {
	w  Work
	ok bool
}

// NewClient builds the client; userAgent names the app and its project page.
// AIC answers 403 to a request without an AIC-User-Agent header, and to a
// User-Agent it takes for a bot's (measured 2026-12-09), so both carry it.
func NewClient(userAgent string) *Client {
	c := &Client{
		ua:       userAgent,
		aicBase:  "https://" + AICHost,
		metBase:  "https://" + MetHost,
		iiifBase: "https://" + AICImageHost + "/iiif/2",
	}
	c.hc = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if !Allowed(req.URL) {
			return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return c
}

// Allowed: https, no credentials, to one of the four museum hosts.
func Allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case AICHost, AICImageHost, MetHost, MetImageHost:
		return true
	}
	return false
}

func (c *Client) get(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("AIC-User-Agent", c.ua)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &StatusError{Code: resp.StatusCode}
	}
	return resp, nil
}

// StatusError is a museum's answer other than 200.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return "the museum answered " + strconv.Itoa(e.Code) }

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
		return errors.New("the museum sent an answer Hespera couldn't read")
	}
	return nil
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

// Search is one page of the source's public-domain works with a picture: q
// "" lists the source's own default (AIC's relevance order; the Met's
// highlights). It returns the works and how many the search matched.
func (c *Client) Search(ctx context.Context, source string, q Query, page int) ([]Work, int, error) {
	q = q.Clean()
	if source == Met {
		return c.searchMet(ctx, q, page)
	}
	return c.searchAIC(ctx, q, page)
}

// Query is one search of a museum: the words (Text), where to look for them
// (In: "" everything, "artist", "title"), a kind of work (Type, a Types key),
// the years it was made between (From, To; 0 is open, negative years are
// BCE), and the order (Order: "" best match, "oldest", "newest" — the Art
// Institute only; The Met's search has no order). The zero Query is browsing.
type Query struct {
	Text, In, Type string
	From, To       int
	Order          string
}

// The years a Query takes: the oldest works in either collection are a few
// thousand years BCE.
const (
	MinYear = -8000
	MaxYear = 2100
)

// Clean drops what isn't one of the choices: an unknown In, Type or Order
// becomes "", years are kept inside MinYear..MaxYear and put in order.
func (q Query) Clean() Query {
	q.Text = strings.TrimSpace(q.Text)
	if q.In != "artist" && q.In != "title" {
		q.In = ""
	}
	if _, ok := TypeByKey(q.Type); !ok {
		q.Type = ""
	}
	if q.Order != "oldest" && q.Order != "newest" {
		q.Order = ""
	}
	clamp := func(y int) int { return min(max(y, MinYear), MaxYear) }
	if q.From != 0 {
		q.From = clamp(q.From)
	}
	if q.To != 0 {
		q.To = clamp(q.To)
	}
	if q.From != 0 && q.To != 0 && q.From > q.To {
		q.From, q.To = q.To, q.From
	}
	return q
}

// Filtered says whether anything beyond the words narrows the search.
func (q Query) Filtered() bool {
	return q.In != "" || q.Type != "" || q.From != 0 || q.To != 0 || q.Order != ""
}

// Browsing is the zero query: each museum's own order (the Art Institute's
// list, The Met's highlights).
func (q Query) Browsing() bool {
	return q.Text == "" && q.Type == "" && q.From == 0 && q.To == 0 && q.Order == ""
}

// WorkType is a kind of work as both museums name it: the Art Institute's
// artwork_type_title and The Met's medium (its classification).
type WorkType struct {
	Key, Label, AIC, Met string
}

// Types are the kinds a search can narrow to, with both museums' names for
// each (counts of public-domain works, 2026-12-09: AIC Print 25,351, Drawing
// and Watercolor 8,348, Textile 5,897, Photograph 4,224, Ceramics 2,893,
// Painting 2,027, Sculpture 1,407; The Met's search answers each medium).
var Types = []WorkType{
	{"paintings", "Paintings", "Painting", "Paintings"},
	{"drawings", "Drawings and watercolors", "Drawing and Watercolor", "Drawings"},
	{"prints", "Prints", "Print", "Prints"},
	{"photographs", "Photographs", "Photograph", "Photographs"},
	{"sculpture", "Sculpture", "Sculpture", "Sculpture"},
	{"textiles", "Textiles", "Textile", "Textiles"},
	{"ceramics", "Ceramics", "Ceramics", "Ceramics"},
}

// TypeByKey is the WorkType with that key.
func TypeByKey(key string) (WorkType, bool) {
	for _, t := range Types {
		if t.Key == key {
			return t, true
		}
	}
	return WorkType{}, false
}

// Lookup is one work by its source and id, ok=false unless it is public
// domain with a picture — the only works an add downloads.
func (c *Client) Lookup(ctx context.Context, source, id string) (Work, bool, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return Work{}, false, nil
	}
	if source == Met {
		return c.metObject(ctx, id)
	}
	if source == AIC {
		return c.aicWork(ctx, id)
	}
	return Work{}, false, nil
}

// --- the Art Institute of Chicago --------------------------------------------

// AICPageSize is one AIC page.
const AICPageSize = 60

const aicFields = "id,title,artist_title,artist_display,date_display,image_id,is_public_domain,thumbnail"

type aicArtwork struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	ArtistTitle    string `json:"artist_title"`
	ArtistDisplay  string `json:"artist_display"`
	DateDisplay    string `json:"date_display"`
	ImageID        string `json:"image_id"`
	IsPublicDomain bool   `json:"is_public_domain"`
	Thumbnail      *struct {
		Width int `json:"width"`
	} `json:"thumbnail"`
}

func (a aicArtwork) work() (Work, bool) {
	if !a.IsPublicDomain || !ValidImageID(a.ImageID) || a.ID <= 0 {
		return Work{}, false
	}
	artist := strings.TrimSpace(a.ArtistTitle)
	if artist == "" {
		// No named artist: the first line of the display ("India",
		// "Ancient Roman") is the maker as the museum gives it.
		artist, _, _ = strings.Cut(strings.TrimSpace(a.ArtistDisplay), "\n")
		artist = strings.TrimSpace(artist)
	}
	return Work{
		Source: AIC, ID: strconv.FormatInt(a.ID, 10),
		Title: strings.TrimSpace(a.Title), Artist: artist, Date: strings.TrimSpace(a.DateDisplay),
		ImageID: a.ImageID, Width: a.width(),
	}, true
}

func (a aicArtwork) width() int {
	if a.Thumbnail == nil {
		return 0
	}
	return a.Thumbnail.Width
}

// aicTextFields are where the Art Institute looks for a search's words, by
// Query.In. Everything: the title and artist first, then the museum's own
// terms, subjects, styles, classifications and medium.
var aicTextFields = map[string][]string{
	"":       {"title^3", "artist_title^2", "artist_display", "term_titles", "subject_titles", "style_titles", "classification_titles", "medium_display"},
	"artist": {"artist_title", "artist_display"},
	"title":  {"title"},
}

// aicParams is the Elasticsearch query AIC's search takes as params=. The
// words must all match (cross_fields + and, so "monet water lilies" may find
// Monet in the artist and the rest in the title); everything else is a
// filter. The plain q= parameter was used until v0.71.2 and never narrowed
// anything: next to the public-domain term it only ranked, so every search
// answered the whole collection (62,317) and a word nothing matched listed
// it all in AIC's order (measured 2026-12-09).
func aicParams(q Query) map[string]any {
	filter := []any{map[string]any{"term": map[string]any{"is_public_domain": true}}}
	if t, ok := TypeByKey(q.Type); ok {
		filter = append(filter, map[string]any{"term": map[string]any{"artwork_type_title.keyword": t.AIC}})
	}
	// Made between From and To: the work's own span overlaps the asked one.
	if q.To != 0 {
		filter = append(filter, map[string]any{"range": map[string]any{"date_start": map[string]any{"lte": q.To}}})
	}
	if q.From != 0 {
		filter = append(filter, map[string]any{"range": map[string]any{"date_end": map[string]any{"gte": q.From}}})
	}
	boolQ := map[string]any{"filter": filter}
	if q.Text != "" {
		boolQ["must"] = []any{map[string]any{"multi_match": map[string]any{
			"query": q.Text, "type": "cross_fields", "operator": "and", "fields": aicTextFields[q.In],
		}}}
	}
	out := map[string]any{"query": map[string]any{"bool": boolQ}}
	switch q.Order {
	case "oldest":
		out["sort"] = []any{map[string]any{"date_start": "asc"}}
	case "newest":
		out["sort"] = []any{map[string]any{"date_start": "desc"}}
	}
	return out
}

func (c *Client) searchAIC(ctx context.Context, q Query, page int) ([]Work, int, error) {
	if page < 1 {
		page = 1
	}
	if page*AICPageSize > AICMaxResults {
		return nil, AICMaxResults, nil
	}
	params, err := json.Marshal(aicParams(q))
	if err != nil {
		return nil, 0, err
	}
	v := url.Values{}
	v.Set("params", string(params))
	v.Set("limit", strconv.Itoa(AICPageSize))
	v.Set("page", strconv.Itoa(page))
	v.Set("fields", aicFields)
	var ans struct {
		Pagination struct {
			Total int `json:"total"`
		} `json:"pagination"`
		Data []aicArtwork `json:"data"`
	}
	if err := c.getJSON(ctx, c.aicBase+"/api/v1/artworks/search?"+v.Encode(), &ans); err != nil {
		return nil, 0, err
	}
	out := make([]Work, 0, len(ans.Data))
	for _, a := range ans.Data {
		if w, ok := a.work(); ok {
			out = append(out, w)
		}
	}
	total := ans.Pagination.Total
	if total > AICMaxResults {
		total = AICMaxResults
	}
	return out, total, nil
}

func (c *Client) aicWork(ctx context.Context, id string) (Work, bool, error) {
	var ans struct {
		Data aicArtwork `json:"data"`
	}
	err := c.getJSON(ctx, c.aicBase+"/api/v1/artworks/"+id+"?fields="+aicFields, &ans)
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return Work{}, false, nil
	}
	if err != nil {
		return Work{}, false, err
	}
	w, ok := ans.Data.work()
	return w, ok, nil
}

// --- The Metropolitan Museum of Art -------------------------------------------

type metObject struct {
	ObjectID          int64  `json:"objectID"`
	IsPublicDomain    bool   `json:"isPublicDomain"`
	PrimaryImage      string `json:"primaryImage"`
	PrimaryImageSmall string `json:"primaryImageSmall"`
	Title             string `json:"title"`
	ArtistDisplayName string `json:"artistDisplayName"`
	Culture           string `json:"culture"`
	ObjectDate        string `json:"objectDate"`
}

// MetImageURL reports whether u is one of the Met's own pictures — the only
// URL from a Met answer the client ever fetches.
func MetImageURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && Allowed(p) && strings.EqualFold(p.Hostname(), MetImageHost)
}

func (o metObject) work() (Work, bool) {
	if !o.IsPublicDomain || o.ObjectID <= 0 || !MetImageURL(o.PrimaryImage) {
		return Work{}, false
	}
	artist := strings.TrimSpace(o.ArtistDisplayName)
	if artist == "" {
		artist = strings.TrimSpace(o.Culture)
	}
	preview := o.PrimaryImageSmall
	if !MetImageURL(preview) {
		preview = ""
	}
	return Work{
		Source: Met, ID: strconv.FormatInt(o.ObjectID, 10),
		Title: strings.TrimSpace(o.Title), Artist: artist, Date: strings.TrimSpace(o.ObjectDate),
		ImageURL: o.PrimaryImage, PreviewURL: preview,
	}, true
}

func (c *Client) searchMet(ctx context.Context, q Query, page int) ([]Work, int, error) {
	if page < 1 {
		page = 1
	}
	v := metParams(q)
	v.Set("offset", strconv.Itoa((page-1)*MetPageSize))
	v.Set("limit", strconv.Itoa(MetPageSize))
	var ans struct {
		Total     int     `json:"total"`
		ObjectIDs []int64 `json:"objectIDs"`
	}
	// The v1 search was retired on 2026-10-01 (410); v1.1 pages by offset.
	if err := c.getJSON(ctx, c.metBase+"/public/collection/v1.1/search?"+v.Encode(), &ans); err != nil {
		return nil, 0, err
	}
	if len(ans.ObjectIDs) > MetPageSize {
		ans.ObjectIDs = ans.ObjectIDs[:MetPageSize]
	}
	works := make([]Work, len(ans.ObjectIDs))
	oks := make([]bool, len(ans.ObjectIDs))
	sem := make(chan struct{}, metFanOut)
	var wg sync.WaitGroup
	for i, id := range ans.ObjectIDs {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// One slow object costs only itself: it is left off the page.
			w, ok, err := c.metObject(ctx, id)
			works[i], oks[i] = w, ok && err == nil
		}(i, strconv.FormatInt(id, 10))
	}
	wg.Wait()
	out := make([]Work, 0, len(works))
	for i, w := range works {
		if oks[i] {
			out = append(out, w)
		}
	}
	return out, ans.Total, nil
}

func (c *Client) metObject(ctx context.Context, id string) (Work, bool, error) {
	c.mu.Lock()
	e, hit := c.works[id]
	c.mu.Unlock()
	if hit {
		return e.w, e.ok, nil
	}
	var o metObject
	// Objects are still served under v1 (v1.1 has no objects path).
	err := c.getJSON(ctx, c.metBase+"/public/collection/v1/objects/"+id, &o)
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		c.remember(id, metEntry{})
		return Work{}, false, nil
	}
	if err != nil {
		return Work{}, false, err
	}
	w, ok := o.work()
	c.remember(id, metEntry{w: w, ok: ok})
	return w, ok, nil
}

func (c *Client) remember(id string, e metEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.works == nil || len(c.works) >= metCacheMax {
		c.works = map[string]metEntry{}
	}
	c.works[id] = e
}

// metParams is The Met's v1.1 search for q. Browsing is its highlights; a
// search with filters but no words asks for "*" (every object, which it
// answers — 371,706 public-domain ones with pictures, 2026-12-09). artistOrCulture / title narrow where the words are looked
// for; medium is its classification; dateBegin and dateEnd go together, so an
// open side is the collection's own limit. It has no order (q.Order is the
// Art Institute's alone).
func metParams(q Query) url.Values {
	v := url.Values{}
	v.Set("hasImages", "true")
	v.Set("isPublicDomain", "true")
	switch {
	case q.Browsing():
		v.Set("isHighlight", "true")
	case q.Text == "":
		v.Set("q", "*")
	default:
		v.Set("q", q.Text)
	}
	if q.Text != "" {
		switch q.In {
		case "artist":
			v.Set("artistOrCulture", "true")
		case "title":
			v.Set("title", "true")
		}
	}
	if t, ok := TypeByKey(q.Type); ok {
		v.Set("medium", t.Met)
	}
	if q.From != 0 || q.To != 0 {
		from, to := q.From, q.To
		if from == 0 {
			from = MinYear
		}
		if to == 0 {
			to = MaxYear
		}
		v.Set("dateBegin", strconv.Itoa(from))
		v.Set("dateEnd", strconv.Itoa(to))
	}
	return v
}

// --- pictures ----------------------------------------------------------------

// Image copies the work's picture into w, refusing more than max bytes: AIC's
// IIIF copy AICImageWidth wide (or its own width when narrower), or the Met's
// original.
func (c *Client) Image(ctx context.Context, wk Work, w io.Writer, max int64) error {
	var u string
	switch wk.Source {
	case AIC:
		if !ValidImageID(wk.ImageID) {
			return errors.New("not an Art Institute of Chicago picture")
		}
		u = c.iiifBase + "/" + wk.ImageID + "/full/" + strconv.Itoa(AICWidth(AICImageWidth, wk.Width)) + ",/0/default.jpg"
	case Met:
		if !MetImageURL(wk.ImageURL) {
			return errors.New("not one of The Met's pictures")
		}
		u = wk.ImageURL
	default:
		return errors.New("not a museum picture")
	}
	return c.copyURL(ctx, u, w, max)
}

// Preview copies AIC's AICPreviewWidth-wide picture for imageID into w, or one
// width wide when the picture is narrower than that (width is the picture's
// full width, 0 when unknown; a larger one never asks for more). The
// browser can't load AIC's pictures itself (they answer 403 without the
// AIC-User-Agent header, measured 2026-12-09), so the page's cards go through
// Hespera.
func (c *Client) Preview(ctx context.Context, imageID string, width int, w io.Writer, max int64) error {
	if !ValidImageID(imageID) {
		return errors.New("not an Art Institute of Chicago picture")
	}
	return c.copyURL(ctx, c.iiifBase+"/"+imageID+"/full/"+strconv.Itoa(AICWidth(AICPreviewWidth, width))+",/0/default.jpg", w, max)
}

func (c *Client) copyURL(ctx context.Context, u string, w io.Writer, max int64) error {
	resp, err := c.get(ctx, u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > max {
		return ErrTooLarge
	}
	return copyCapped(w, resp.Body, max)
}

// Transport swaps the HTTP transport — a test's fake museums.
func (c *Client) Transport(rt http.RoundTripper) { c.hc.Transport = rt }
