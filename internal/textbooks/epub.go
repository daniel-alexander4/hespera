package textbooks

// An OpenStax book as an EPUB, built from the publisher's own online edition
// rather than converted from its PDF. OpenStax's web reader is fed by a
// content archive on openstax.org: a release file names the archive and each
// book's current version, the book's JSON carries its table of contents and
// licence, and every section is a well-formed XHTML page whose equations are
// real MathML. Packing those pages into an EPUB 3 keeps every formula, inline
// ones included, which no PDF conversion can (OpenStax's PDFs draw maths as
// vector shapes). See CLAUDE.md.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// maxReleaseBytes bounds rex's release file (about 10 KB in Dec 2026).
	maxReleaseBytes = 4 << 20
	// maxTreeBytes bounds one book's JSON (81 KB for Calculus Volume 1).
	maxTreeBytes = 16 << 20
	// maxPageBytes bounds one section page (the largest seen ran ~400 KB).
	maxPageBytes = 32 << 20
	// maxResourceBytes bounds one figure.
	maxResourceBytes = 32 << 20
	// maxEPUBPages and maxEPUBResources bound how many requests one book
	// may make (Calculus Volume 1 has 85 pages).
	maxEPUBPages     = 2000
	maxEPUBResources = 20000
	// epubFetchers is how many archive requests run at once.
	epubFetchers = 4
)

var (
	uuidPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	versionPattern   = regexp.MustCompile(`^[0-9a-f]{5,40}$`)
	archivePattern   = regexp.MustCompile(`^/apps/archive/[0-9][0-9.]{0,30}$`)
	resourcePattern  = regexp.MustCompile(`^\.\./resources/([0-9a-f]{40})$`)
	tagPattern       = regexp.MustCompile(`<[^>]*>`)
	mathMLNamespace  = "http://www.w3.org/1998/Math/MathML"
	errNoOnlineBook  = errors.New("OpenStax has no online edition of this book")
	errArchiveFormat = errors.New("OpenStax's online edition wasn't in the expected form")
)

// archiveNode is one entry of a book's table of contents: a page when it has
// no contents, a chapter or unit when it has.
type archiveNode struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Contents []archiveNode `json:"contents"`
}

// archiveBook is the part of a book's JSON the EPUB needs.
type archiveBook struct {
	Title    string `json:"title"`
	Language string `json:"language"`
	License  struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	} `json:"license"`
	Tree archiveNode `json:"tree"`
}

// epubPage is one section, in reading order.
type epubPage struct {
	id    string // the page's uuid, also its file name
	title string
	body  []byte // the page's XHTML <body> contents, rewritten
	math  bool
}

func (c *Client) fetch(ctx context.Context, rawURL string, max int64) ([]byte, error) {
	resp, err := c.get(ctx, rawURL, "OpenStax")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if err := copyCapped(&buf, resp.Body, max); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EPUB builds book b as an EPUB 3 from OpenStax's online edition and writes
// it to w. It needs the book's uuid, which the catalog carries since the
// EPUB path was added.
func (c *Client) EPUB(ctx context.Context, b Book, w io.Writer) error {
	if !uuidPattern.MatchString(b.UUID) {
		return errNoOnlineBook
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 1. Which archive, and which version of this book.
	rel, err := c.fetch(ctx, openStaxBase+"/rex/release.json", maxReleaseBytes)
	if err != nil {
		return err
	}
	var release struct {
		ArchiveURL string `json:"archiveUrl"`
		Books      map[string]struct {
			DefaultVersion string `json:"defaultVersion"`
			Retired        bool   `json:"retired"`
		} `json:"books"`
	}
	if json.Unmarshal(rel, &release) != nil || !archivePattern.MatchString(release.ArchiveURL) {
		return errArchiveFormat
	}
	entry, ok := release.Books[b.UUID]
	if !ok || entry.Retired {
		return errNoOnlineBook
	}
	if !versionPattern.MatchString(entry.DefaultVersion) {
		return errArchiveFormat
	}
	base := openStaxBase + release.ArchiveURL
	bookRef := b.UUID + "@" + entry.DefaultVersion

	// 2. The table of contents.
	raw, err := c.fetch(ctx, base+"/contents/"+bookRef+".json", maxTreeBytes)
	if err != nil {
		return err
	}
	var book archiveBook
	if json.Unmarshal(raw, &book) != nil {
		return errArchiveFormat
	}
	pages, err := flattenTree(book.Tree)
	if err != nil {
		return err
	}
	inBook := make(map[string]bool, len(pages))
	for _, p := range pages {
		inBook[p.id] = true
	}

	// 3. Every page, a few at a time.
	bodies := make([][]byte, len(pages))
	err = c.parallel(ctx, len(pages), func(i int) error {
		data, err := c.fetch(ctx, base+"/contents/"+bookRef+":"+pages[i].id+".xhtml", maxPageBytes)
		if err != nil {
			return fmt.Errorf("section %q: %w", pages[i].title, err)
		}
		body, err := pageBody(data)
		if err == nil {
			// Checked here as well as after the rewrite, so a broken page
			// fails the build before any figure is fetched.
			err = wellFormed(body)
		}
		if err != nil {
			return fmt.Errorf("section %q: %w", pages[i].title, err)
		}
		bodies[i] = body
		return nil
	})
	if err != nil {
		return err
	}

	// 4. The figures every page uses, each once.
	var hashes []string
	seen := map[string]bool{}
	for _, body := range bodies {
		for _, h := range pageResources(body) {
			if !seen[h] {
				seen[h] = true
				hashes = append(hashes, h)
			}
		}
	}
	if len(hashes) > maxEPUBResources {
		return fmt.Errorf("the book has %d figures, more than Hespera will fetch", len(hashes))
	}
	images := make([]epubImage, len(hashes))
	var total int64
	var totalMu sync.Mutex
	err = c.parallel(ctx, len(hashes), func(i int) error {
		data, err := c.fetch(ctx, base+"/resources/"+hashes[i], maxResourceBytes)
		if err != nil {
			// One missing figure must not cost the whole book: the page
			// keeps its caption and loses the picture.
			if errors.Is(err, ErrTooLarge) || ctx.Err() != nil {
				return err
			}
			return nil
		}
		mt, ext := imageType(data)
		if mt == "" {
			return nil
		}
		totalMu.Lock()
		total += int64(len(data))
		over := total > MaxPDFBytes
		totalMu.Unlock()
		if over {
			return ErrTooLarge
		}
		images[i] = epubImage{name: "images/" + hashes[i] + ext, mediaType: mt, data: data}
		return nil
	})
	if err != nil {
		return err
	}
	imageFor := map[string]string{}
	for i, img := range images {
		if img.name != "" {
			imageFor[hashes[i]] = img.name
		}
	}

	// 5. Rewrite each page against what was fetched.
	for i := range pages {
		body, err := rewritePage(bodies[i], imageFor, bookRef, inBook)
		if err != nil {
			return fmt.Errorf("section %q: %w", pages[i].title, err)
		}
		pages[i].body = body
		pages[i].math = bytes.Contains(body, []byte("<math"))
	}

	var cover *epubImage
	if onAssets(b.Cover) {
		if data, err := c.fetch(ctx, b.Cover, maxResourceBytes); err == nil {
			if mt, ext := imageType(data); mt != "" {
				cover = &epubImage{name: "images/cover" + ext, mediaType: mt, data: data}
			}
		}
	}
	return writeEPUB(w, b, book, pages, images, cover)
}

// parallel runs fn for 0..n-1 on epubFetchers workers and returns the first
// error, cancelling nothing itself: each fn sees ctx, which the caller
// cancels on return.
func (c *Client) parallel(ctx context.Context, n int, fn func(i int) error) error {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
		next  int
	)
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if first != nil || next >= n || ctx.Err() != nil {
			return 0, false
		}
		i := next
		next++
		return i, true
	}
	for w := 0; w < epubFetchers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i, ok := take()
				if !ok {
					return
				}
				if err := fn(i); err != nil {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

// flattenTree lists the book's pages in reading order. A node with contents
// is a chapter or unit; one without is a page, whose id is "<uuid>@<version>"
// (the version may be empty).
func flattenTree(root archiveNode) ([]epubPage, error) {
	var out []epubPage
	var walk func(n archiveNode, depth int) error
	walk = func(n archiveNode, depth int) error {
		if depth > 8 {
			return errArchiveFormat
		}
		if len(n.Contents) > 0 {
			for _, c := range n.Contents {
				if err := walk(c, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		id, _, _ := strings.Cut(n.ID, "@")
		if !uuidPattern.MatchString(id) {
			return errArchiveFormat
		}
		out = append(out, epubPage{id: id, title: plainTitle(n.Title)})
		if len(out) > maxEPUBPages {
			return fmt.Errorf("the book has more than %d sections", maxEPUBPages)
		}
		return nil
	}
	if err := walk(root, 0); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errArchiveFormat
	}
	return out, nil
}

// plainTitle turns a table-of-contents title, which is markup
// ("<span class="os-number">1.1</span>…"), into text.
func plainTitle(s string) string {
	return clean(html.UnescapeString(tagPattern.ReplaceAllString(s, " ")))
}

// pageBody is what lies between a page's <body> and </body>.
func pageBody(page []byte) ([]byte, error) {
	start := bytes.Index(page, []byte("<body"))
	if start < 0 {
		return nil, errArchiveFormat
	}
	open := bytes.IndexByte(page[start:], '>')
	end := bytes.LastIndex(page, []byte("</body>"))
	if open < 0 || end < start+open {
		return nil, errArchiveFormat
	}
	return page[start+open+1 : end], nil
}

// skipElements are dropped with everything inside them: nothing in a book
// may run, load from elsewhere, or take input. annotation-xml goes too:
// OpenStax repeats each formula there as "MathML-Content" that is really
// presentation markup, which EPUB's MathML schema refuses (EPUBCheck: 37,876
// errors in Calculus Volume 1) and which no renderer shows.
var skipElements = map[string]bool{
	"annotation-xml": true,
	"script":         true, "style": true, "iframe": true, "object": true, "embed": true,
	"form": true, "input": true, "button": true, "textarea": true, "select": true,
	"audio": true, "video": true, "source": true, "track": true, "link": true,
	"meta": true, "base": true, "frame": true, "frameset": true, "applet": true,
}

// pageResources lists the archive figures a page body refers to.
func pageResources(body []byte) []string {
	var out []string
	walkTags(body, func(t *tag) {
		for _, a := range t.attrs {
			if a.name == "src" {
				if m := resourcePattern.FindStringSubmatch(a.value); m != nil {
					out = append(out, m[1])
				}
			}
		}
	}, nil)
	return out
}

// rewritePage makes a page body safe and self-contained: figures point into
// the EPUB (or lose their src when they weren't fetched), links to the
// book's own pages point at its files, links nowhere else survive but
// absolute http(s) ones and in-page anchors, every <math> declares MathML's
// namespace (the archive leaves it to HTML parsing; an EPUB is XML), and
// nothing executable or loading remains. The result must parse as XML.
func rewritePage(body []byte, imageFor map[string]string, bookRef string, inBook map[string]bool) ([]byte, error) {
	pagePrefix := "./" + bookRef + ":"
	out := walkTags(body, func(t *tag) {
		kept := t.attrs[:0]
		hasXMLNS := false
		for _, a := range t.attrs {
			n := strings.ToLower(a.name)
			switch {
			case strings.HasPrefix(n, "on"):
				continue
			case n == "src":
				m := resourcePattern.FindStringSubmatch(a.value)
				if m == nil || imageFor[m[1]] == "" {
					continue
				}
				a.value = imageFor[m[1]]
			case n == "href" || n == "xlink:href":
				v, ok := rewriteHref(a.value, pagePrefix, inBook)
				if !ok {
					continue
				}
				a.value = v
			case n == "srcset" || n == "style" || n == "formaction" || n == "action":
				continue
			case n == "valign" || n == "group-by" || n == "use-subtitle" || (n == "itemprop" && a.value == ""):
				// Legacy table markup and OpenStax's own build attributes,
				// which EPUB's schema refuses (EPUBCheck: 1,452 errors in
				// Calculus Volume 1) and no reader uses.
				continue
			case n == "xmlns":
				hasXMLNS = true
			}
			kept = append(kept, a)
		}
		t.attrs = kept
		if t.name == "math" && !hasXMLNS {
			t.attrs = append(t.attrs, attr{name: "xmlns", value: mathMLNamespace})
		}
	}, skipElements)
	if err := wellFormed(out); err != nil {
		return nil, err
	}
	return out, nil
}

// rewriteHref maps one link; false drops it.
func rewriteHref(v, pagePrefix string, inBook map[string]bool) (string, bool) {
	switch {
	case strings.HasPrefix(v, "#"):
		return v, true
	case strings.HasPrefix(v, pagePrefix):
		rest := strings.TrimPrefix(v, pagePrefix)
		file, frag, _ := strings.Cut(rest, "#")
		id := strings.TrimSuffix(file, ".xhtml")
		if !inBook[id] || !uuidPattern.MatchString(id) {
			return "", false
		}
		if frag != "" {
			return id + ".xhtml#" + frag, true
		}
		return id + ".xhtml", true
	case strings.HasPrefix(v, "https://"), strings.HasPrefix(v, "http://"):
		if strings.ContainsAny(v, " \"'<>\\\r\n\t") {
			return "", false
		}
		return v, true
	}
	return "", false
}

// wellFormed reports whether body parses as XML inside a wrapper element.
func wellFormed(body []byte) error {
	var doc bytes.Buffer
	doc.WriteString(`<div xmlns="http://www.w3.org/1999/xhtml" xmlns:m="` + mathMLNamespace + `" xmlns:epub="http://www.idpf.org/2007/ops">`)
	doc.Write(body)
	doc.WriteString(`</div>`)
	d := xml.NewDecoder(&doc)
	d.Strict = true
	for {
		_, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the page isn't well-formed XHTML: %w", err)
		}
	}
}

// --- a tag-level XHTML walker ---------------------------------------------------

type attr struct{ name, value string }

type tag struct {
	name  string
	attrs []attr
}

// walkTags copies src, handing each start tag to fn (which may change its
// attributes) and dropping every element named in skip together with its
// contents. Text, comments and CDATA between tags pass through unchanged, so
// a "src=" inside a code sample is never touched. src is well-formed XHTML
// (the caller checks the result).
func walkTags(src []byte, fn func(*tag), skip map[string]bool) []byte {
	var out bytes.Buffer
	out.Grow(len(src))
	skipping := 0 // depth inside a skipped element
	i := 0
	for i < len(src) {
		lt := bytes.IndexByte(src[i:], '<')
		if lt < 0 {
			if skipping == 0 {
				out.Write(src[i:])
			}
			break
		}
		if skipping == 0 {
			out.Write(src[i : i+lt])
		}
		i += lt
		rest := src[i:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			end := bytes.Index(rest, []byte("-->"))
			if end < 0 {
				end = len(rest) - 3
			}
			if skipping == 0 {
				out.Write(rest[:end+3])
			}
			i += end + 3
			continue
		case bytes.HasPrefix(rest, []byte("<![CDATA[")):
			end := bytes.Index(rest, []byte("]]>"))
			if end < 0 {
				end = len(rest) - 3
			}
			if skipping == 0 {
				out.Write(rest[:end+3])
			}
			i += end + 3
			continue
		case bytes.HasPrefix(rest, []byte("<?")), bytes.HasPrefix(rest, []byte("<!")):
			end := bytes.IndexByte(rest, '>')
			if end < 0 {
				end = len(rest) - 1
			}
			i += end + 1 // declarations and processing instructions go
			continue
		}
		end := tagEnd(rest)
		raw := rest[:end]
		i += end
		if bytes.HasPrefix(raw, []byte("</")) {
			name := localName(strings.TrimSpace(string(raw[2 : len(raw)-1])))
			if skipping > 0 {
				if skip[name] {
					skipping--
				}
				continue
			}
			out.Write(raw)
			continue
		}
		t, selfClosing := parseTag(raw)
		local := localName(t.name)
		if skipping > 0 {
			if skip[local] && !selfClosing {
				skipping++
			}
			continue
		}
		if skip[local] {
			if !selfClosing {
				skipping = 1
			}
			continue
		}
		if fn != nil {
			fn(&t)
		}
		writeTag(&out, t, selfClosing)
	}
	return out.Bytes()
}

// tagEnd is the length of the tag at the start of s, quotes respected.
func tagEnd(s []byte) int {
	var q byte
	for j := 1; j < len(s); j++ {
		c := s[j]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '>':
			return j + 1
		}
	}
	return len(s)
}

// parseTag reads a start tag's name and attributes.
func parseTag(raw []byte) (tag, bool) {
	s := string(raw[1 : len(raw)-1])
	selfClosing := strings.HasSuffix(s, "/")
	s = strings.TrimSuffix(s, "/")
	nameEnd := strings.IndexAny(s, " \t\r\n")
	if nameEnd < 0 {
		nameEnd = len(s)
	}
	t := tag{name: s[:nameEnd]}
	s = s[nameEnd:]
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		name := strings.TrimSpace(s[:eq])
		s = strings.TrimLeft(s[eq+1:], " \t\r\n")
		if s == "" || (s[0] != '"' && s[0] != '\'') {
			break
		}
		q := s[0]
		close := strings.IndexByte(s[1:], q)
		if close < 0 {
			break
		}
		// Values stay as written (entity-escaped); a rewrite only ever puts
		// back a value made of safe characters.
		t.attrs = append(t.attrs, attr{name: name, value: s[1 : close+1]})
		s = s[close+2:]
	}
	return t, selfClosing
}

func writeTag(out *bytes.Buffer, t tag, selfClosing bool) {
	out.WriteByte('<')
	out.WriteString(t.name)
	for _, a := range t.attrs {
		out.WriteByte(' ')
		out.WriteString(a.name)
		out.WriteString(`="`)
		out.WriteString(strings.ReplaceAll(a.value, `"`, "&quot;"))
		out.WriteByte('"')
	}
	if selfClosing {
		out.WriteString("/>")
		return
	}
	out.WriteByte('>')
}

// localName drops a namespace prefix ("m:math" → "math").
func localName(n string) string {
	if i := strings.IndexByte(n, ':'); i >= 0 {
		return n[i+1:]
	}
	return n
}

// --- packaging ----------------------------------------------------------------

type epubImage struct {
	name, mediaType string
	data            []byte
}

// imageType sniffs a figure; "" for anything that isn't a picture.
func imageType(data []byte) (string, string) {
	switch http.DetectContentType(data) {
	case "image/jpeg":
		return "image/jpeg", ".jpg"
	case "image/png":
		return "image/png", ".png"
	case "image/gif":
		return "image/gif", ".gif"
	case "image/webp":
		return "image/webp", ".webp"
	}
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	if bytes.Contains(head, []byte("<svg")) {
		return "image/svg+xml", ".svg"
	}
	return "", ""
}

const epubCSS = `body { line-height: 1.5; }
img { max-width: 100%; height: auto; }
figure { margin: 1em 0; text-align: center; }
figcaption, .os-caption-container { font-size: 0.9em; }
table { border-collapse: collapse; max-width: 100%; }
td, th { border: 1px solid #888; padding: 0.25em 0.5em; }
math[display="block"] { display: block; margin: 0.75em 0; }
[data-type="note"], .os-note-body, [data-type="example"], [data-type="exercise"] {
  border-left: 3px solid #888; padding-left: 0.75em; margin: 1em 0; }
.os-title, .os-number { font-weight: bold; }
.attribution { font-size: 0.9em; }
`

// writeEPUB packs the book: the mimetype entry first and uncompressed, as
// the format requires, then the container, package, contents, a title page
// that carries OpenStax's licence and attribution, the sections and figures.
func writeEPUB(w io.Writer, b Book, book archiveBook, pages []epubPage, images []epubImage, cover *epubImage) error {
	zw := zip.NewWriter(w)
	mt, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	io.WriteString(mt, "application/epub+zip")
	add := func(name string, data []byte) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	if err := add("META-INF/container.xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>
`)); err != nil {
		return err
	}
	title := b.Title
	if title == "" {
		title = plainTitle(book.Title)
	}
	lang := book.Language
	if lang == "" || strings.ContainsAny(lang, " \"<>&") {
		lang = "en"
	}
	esc := html.EscapeString

	// Package document.
	var opf bytes.Buffer
	opf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid" xml:lang="` + esc(lang) + `">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="bookid">urn:uuid:` + b.UUID + `</dc:identifier>
    <dc:title>` + esc(title) + `</dc:title>
    <dc:language>` + esc(lang) + `</dc:language>
`)
	for _, a := range b.Authors {
		opf.WriteString(`    <dc:creator>` + esc(a) + `</dc:creator>` + "\n")
	}
	opf.WriteString(`    <dc:publisher>OpenStax</dc:publisher>
    <dc:source>https://openstax.org/details/books/` + esc(b.Slug) + `</dc:source>
    <dc:rights>` + esc(licenseLine(b, book)) + `</dc:rights>
    <meta property="dcterms:modified">` + time.Now().UTC().Format("2006-01-02T15:04:05Z") + `</meta>
`)
	if cover != nil {
		opf.WriteString(`    <meta name="cover" content="cover-image"/>` + "\n")
	}
	opf.WriteString(`  </metadata>
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="css" href="book.css" media-type="text/css"/>
    <item id="titlepage" href="titlepage.xhtml" media-type="application/xhtml+xml"/>
`)
	for _, p := range pages {
		props := ""
		if p.math {
			props = ` properties="mathml"`
		}
		opf.WriteString(`    <item id="p-` + p.id + `" href="` + p.id + `.xhtml" media-type="application/xhtml+xml"` + props + `/>` + "\n")
	}
	if cover != nil {
		opf.WriteString(`    <item id="cover-image" href="` + cover.name + `" media-type="` + cover.mediaType + `" properties="cover-image"/>` + "\n")
	}
	names := make([]string, 0, len(images))
	byName := map[string]epubImage{}
	for _, img := range images {
		if img.name != "" {
			names = append(names, img.name)
			byName[img.name] = img
		}
	}
	sort.Strings(names)
	for i, n := range names {
		opf.WriteString(fmt.Sprintf(`    <item id="img-%d" href="%s" media-type="%s"/>`+"\n", i, n, byName[n].mediaType))
	}
	opf.WriteString("  </manifest>\n  <spine>\n    <itemref idref=\"titlepage\"/>\n")
	for _, p := range pages {
		opf.WriteString(`    <itemref idref="p-` + p.id + `"/>` + "\n")
	}
	opf.WriteString("  </spine>\n</package>\n")
	if err := add("OEBPS/content.opf", opf.Bytes()); err != nil {
		return err
	}
	if err := add("OEBPS/book.css", []byte(epubCSS)); err != nil {
		return err
	}

	// Contents, nested the way the book is.
	var nav bytes.Buffer
	nav.WriteString(xhtmlHead(lang, "Contents") + `<nav epub:type="toc" id="toc"><h1>Contents</h1>` + "\n")
	nav.WriteString(`<ol><li><a href="titlepage.xhtml">` + esc(title) + `</a></li>`)
	writeNav(&nav, book.Tree.Contents, 0)
	nav.WriteString("</ol></nav>\n</body>\n</html>\n")
	if err := add("OEBPS/nav.xhtml", nav.Bytes()); err != nil {
		return err
	}

	// Title page: what the book is, whose it is, and its licence.
	var tp bytes.Buffer
	tp.WriteString(xhtmlHead(lang, title) + `<section class="titlepage">` + "\n")
	if cover != nil {
		tp.WriteString(`<p><img src="` + cover.name + `" alt=""/></p>` + "\n")
	}
	tp.WriteString(`<h1>` + esc(title) + `</h1>` + "\n")
	if by := b.Byline(); by != "" {
		tp.WriteString(`<p>` + esc(by) + `</p>` + "\n")
	}
	tp.WriteString(`<p class="attribution">Published by OpenStax, Rice University. Access for free at <a href="https://openstax.org/details/books/` + esc(b.Slug) + `">openstax.org</a>.</p>` + "\n")
	tp.WriteString(`<p class="attribution">` + esc(licenseLine(b, book)) + `</p>` + "\n")
	tp.WriteString(`<p class="attribution">This copy was made by Hespera from OpenStax's online edition.</p>` + "\n")
	tp.WriteString("</section>\n</body>\n</html>\n")
	if err := add("OEBPS/titlepage.xhtml", tp.Bytes()); err != nil {
		return err
	}

	for _, p := range pages {
		var doc bytes.Buffer
		doc.WriteString(xhtmlHead(lang, p.title))
		doc.Write(p.body)
		doc.WriteString("\n</body>\n</html>\n")
		if err := add("OEBPS/"+p.id+".xhtml", doc.Bytes()); err != nil {
			return err
		}
	}
	if cover != nil {
		if err := add("OEBPS/"+cover.name, cover.data); err != nil {
			return err
		}
	}
	for _, n := range names {
		if err := add("OEBPS/"+n, byName[n].data); err != nil {
			return err
		}
	}
	return zw.Close()
}

func xhtmlHead(lang, title string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:m="` + mathMLNamespace + `" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="` + html.EscapeString(lang) + `" lang="` + html.EscapeString(lang) + `">
<head><meta charset="utf-8"/><title>` + html.EscapeString(title) + `</title><link rel="stylesheet" type="text/css" href="book.css"/></head>
<body>
`
}

// writeNav writes the table of contents below the book's root.
func writeNav(out *bytes.Buffer, nodes []archiveNode, depth int) {
	if depth > 8 {
		return
	}
	for _, n := range nodes {
		t := html.EscapeString(plainTitle(n.Title))
		if len(n.Contents) == 0 {
			id, _, _ := strings.Cut(n.ID, "@")
			if uuidPattern.MatchString(id) {
				out.WriteString(`<li><a href="` + id + `.xhtml">` + t + `</a></li>`)
			}
			continue
		}
		// A chapter links to its first page; EPUB nav needs every entry to
		// lead somewhere or be a heading over a list.
		out.WriteString(`<li><span>` + t + `</span><ol>`)
		writeNav(out, n.Contents, depth+1)
		out.WriteString(`</ol></li>`)
	}
	out.WriteString("\n")
}

// licenseLine names the book's licence, preferring the archive's own words.
func licenseLine(b Book, book archiveBook) string {
	name := clean(book.License.Name)
	if name == "" {
		name = b.License
	}
	if name == "" {
		return "Licensed by OpenStax."
	}
	if u := clean(book.License.URL); strings.HasPrefix(u, "http://creativecommons.org/") || strings.HasPrefix(u, "https://creativecommons.org/") {
		return "Licensed under the " + name + " (" + u + ")."
	}
	return "Licensed under the " + name + "."
}
