package bookscan

import (
	"bytes"
	"compress/zlib"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Bounds on what PDFMeta reads. Every read is a ReadAt of a bounded size; the
// file is never loaded whole.
const (
	// pdfMetaScanLimit is the head and tail window the fallback scan reads
	// when the cross-reference chain can't be followed.
	pdfMetaScanLimit = 256 << 10
	// pdfObjReadLimit caps one indirect object's bytes (a flat page tree's
	// /Kids array runs to hundreds of KB, so reads grow toward this).
	pdfObjReadLimit = 4 << 20
	// pdfStreamLimit caps an xref or object stream: compressed bytes read and
	// inflated bytes kept, each.
	pdfStreamLimit = 16 << 20
	// pdfXrefChainLimit caps the incremental-update sections followed via /Prev.
	pdfXrefChainLimit = 64
	// pdfMaxPages rejects an absurd /Count as corrupt.
	pdfMaxPages = 1_000_000
)

// PDFMeta best-effort extracts Title/Author from a PDF's Info dictionary and
// the page count from its page tree. It follows the file's own structure:
// the last startxref → the newest trailer's /Info and /Root → those objects,
// through classic xref tables, xref streams, /Prev chains (incremental
// updates — the reader's own Save writes one) and object streams. A big PDF's
// Info object can sit megabytes from either end, where no fixed window sees
// it; a window scan picked some other object's /Title instead (an optional-
// content layer's "Layer 1"). Only when the chain can't be followed (no
// startxref, a broken offset) does the old head+tail window scan run, and it
// skips dictionaries that aren't an Info dict. An encrypted file's strings
// are ciphertext, so it yields no title or author (the filename stands in).
// Empty strings mean "derive from the filename"; pages 0 means unknown.
func PDFMeta(filePath string) (title, author string, pages int) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", "", 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", "", 0
	}
	head := make([]byte, 8)
	if n, _ := f.ReadAt(head, 0); !bytes.HasPrefix(head[:n], []byte("%PDF")) {
		return "", "", 0
	}

	d := &pdfDoc{f: f, size: st.Size(), stms: map[int64]*pdfObjStm{}}
	if tr := d.loadXref(); tr != nil {
		pages = d.pageCount(tr)
		if dictGet(tr, "/Encrypt") != nil {
			return "", "", pages
		}
		if info := d.resolve(dictGet(tr, "/Info"), 0); isDict(info) {
			// The trailer named this dict: it is the authority, even when it
			// carries no /Title — any other /Title in the file belongs to
			// some other object.
			return d.text(dictGet(info, "/Title")), d.text(dictGet(info, "/Author")), pages
		}
	}

	// Fallback: scan the head and tail windows (one read on small files).
	var data []byte
	if st.Size() <= 2*pdfMetaScanLimit {
		data, _ = os.ReadFile(filePath)
	} else {
		h := make([]byte, pdfMetaScanLimit)
		n, _ := f.ReadAt(h, 0)
		t := make([]byte, pdfMetaScanLimit)
		m, _ := f.ReadAt(t, st.Size()-pdfMetaScanLimit)
		data = append(h[:n], t[:m]...)
	}
	// Last occurrence wins: incremental updates append, so the newest Info
	// dictionary is nearest the end.
	return pdfInfoString(data, "/Title"), pdfInfoString(data, "/Author"), pages
}

// pdfInfoString finds the last `/Key (literal)` or `/Key <hex>` value in data
// whose enclosing dictionary could be an Info dict: never an optional-content
// group (/Type /OCG, or anything carrying /Visible), nor an outline item or
// page-tree node (/Parent). A dict the window cuts off can't be judged and is
// taken as before.
func pdfInfoString(data []byte, key string) string {
	for i := bytes.LastIndex(data, []byte(key)); i >= 0; i = bytes.LastIndex(data[:i], []byte(key)) {
		rest := data[i+len(key):]
		if len(rest) > 0 && !isPDFSpace(rest[0]) && !isPDFDelim(rest[0]) {
			continue // a longer name, e.g. /TitleX
		}
		if dict := enclosingDict(data, i); dict != nil && !infoLike(dict) {
			continue
		}
		j := skipSpace(rest, 0)
		if j >= len(rest) {
			continue
		}
		var s string
		var ok bool
		switch rest[j] {
		case '(':
			s, ok = pdfLiteralString(rest[j:])
		case '<':
			s, ok = pdfHexString(rest[j:])
		}
		if ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// infoLike reports whether a dictionary that holds a /Title could be the
// document Info dict rather than some other object that also names one.
func infoLike(dict []byte) bool {
	if dictGet(dict, "/Visible") != nil || dictGet(dict, "/Parent") != nil {
		return false
	}
	return string(bytes.TrimSpace(dictGet(dict, "/Type"))) != "/OCG"
}

// enclosingDict returns the innermost `<< … >>` around offset i, or nil when
// it can't be bounded within the data (or 64 KB back).
func enclosingDict(data []byte, i int) []byte {
	depth := 0
	for k := i - 1; k > 0 && i-k < 64<<10; k-- {
		switch {
		case data[k] == '>' && data[k-1] == '>':
			depth++
			k--
		case data[k] == '<' && data[k-1] == '<':
			if depth == 0 {
				end, ok := skipValue(data, k-1, 0)
				if !ok || end <= i {
					return nil
				}
				return data[k-1 : end]
			}
			depth--
			k--
		}
	}
	return nil
}

// pdfDoc follows one PDF's cross-reference chain with bounded reads.
type pdfDoc struct {
	f        *os.File
	size     int64
	sections []*xrefSection // newest first
	stms     map[int64]*pdfObjStm
}

// xrefSection is one cross-reference section: a classic table's subsections
// (entries read on demand, 20 bytes each) or a decoded xref stream.
type xrefSection struct {
	subs []xrefSub // classic
	// stream
	w     [3]int
	index []int64
	rows  []byte
}

type xrefSub struct {
	start, count, dataOff int64
	width                 int
}

type pdfObjStm struct {
	data  []byte
	first int
	offs  map[int64]int
}

// readAt returns up to n bytes at off (fewer at the end of the file).
func (d *pdfDoc) readAt(off int64, n int) []byte {
	if off < 0 || off >= d.size {
		return nil
	}
	if rem := d.size - off; int64(n) > rem {
		n = int(rem)
	}
	b := make([]byte, n)
	m, _ := d.f.ReadAt(b, off)
	return b[:m]
}

// loadXref reads the chain from the last startxref and returns the newest
// trailer dict (for an xref stream, its stream dict), or nil.
func (d *pdfDoc) loadXref() []byte {
	tailLen := int64(2048)
	if tailLen > d.size {
		tailLen = d.size
	}
	tail := d.readAt(d.size-tailLen, int(tailLen))
	k := bytes.LastIndex(tail, []byte("startxref"))
	if k < 0 {
		return nil
	}
	off, ok := leadingInt(tail[k+len("startxref"):])
	if !ok {
		return nil
	}
	var newest []byte
	seen := map[int64]bool{}
	for len(d.sections) < pdfXrefChainLimit && !seen[off] {
		seen[off] = true
		sec, tr := d.readSection(off)
		if sec == nil {
			break
		}
		d.sections = append(d.sections, sec)
		if newest == nil {
			newest = tr
		}
		// A hybrid file's classic trailer points at an xref stream holding
		// the objects that live in object streams.
		if stm, ok := parseInt(dictGet(tr, "/XRefStm")); ok && !seen[stm] && len(d.sections) < pdfXrefChainLimit {
			seen[stm] = true
			if s2, _ := d.readSection(stm); s2 != nil {
				d.sections = append(d.sections, s2)
			}
		}
		prev, ok := parseInt(dictGet(tr, "/Prev"))
		if !ok {
			break
		}
		off = prev
	}
	return newest
}

// readSection parses the xref section at off: a classic `xref` table and its
// trailer, or an xref stream object.
func (d *pdfDoc) readSection(off int64) (*xrefSection, []byte) {
	b := d.readAt(off, 64)
	i := skipSpace(b, 0)
	if bytes.HasPrefix(b[i:], []byte("xref")) {
		return d.readClassic(off + int64(i+4))
	}
	dict, streamOff := d.readObjectAt(off, -1)
	if !isDict(dict) || streamOff < 0 || string(bytes.TrimSpace(dictGet(dict, "/Type"))) != "/XRef" {
		return nil, nil
	}
	data := d.streamData(dict, streamOff)
	if data == nil {
		return nil, nil
	}
	sec := &xrefSection{rows: data}
	w := parseIntArray(dictGet(dict, "/W"))
	if len(w) != 3 {
		return nil, nil
	}
	for j := range w {
		if w[j] < 0 || w[j] > 8 {
			return nil, nil
		}
		sec.w[j] = int(w[j])
	}
	sec.index = parseIntArray(dictGet(dict, "/Index"))
	if len(sec.index) == 0 {
		size, _ := parseInt(dictGet(dict, "/Size"))
		sec.index = []int64{0, size}
	}
	if len(sec.index)%2 != 0 || sec.w[0]+sec.w[1]+sec.w[2] == 0 {
		return nil, nil
	}
	return sec, dict
}

// readClassic walks a classic table's subsection headers from pos (just past
// the `xref` keyword) to its trailer.
func (d *pdfDoc) readClassic(pos int64) (*xrefSection, []byte) {
	sec := &xrefSection{}
	for n := 0; n < 1<<16; n++ {
		b := d.readAt(pos, 128)
		i := skipSpace(b, 0)
		if bytes.HasPrefix(b[i:], []byte("trailer")) {
			tb := d.readAt(pos+int64(i+7), 64<<10)
			j := skipSpace(tb, 0)
			end, ok := skipValue(tb, j, 0)
			if !ok || !isDict(tb[j:end]) {
				return nil, nil
			}
			return sec, tb[j:end]
		}
		start, i2, ok := scanInt(b, i)
		if !ok {
			return nil, nil
		}
		count, i3, ok := scanInt(b, skipSpace(b, i2))
		if !ok || start < 0 || count < 0 {
			return nil, nil
		}
		// The header line ends at its EOL; entries follow.
		for i3 < len(b) && (b[i3] == ' ' || b[i3] == '\t') {
			i3++
		}
		if i3 < len(b) && b[i3] == '\r' {
			i3++
		}
		if i3 < len(b) && b[i3] == '\n' {
			i3++
		}
		sub := xrefSub{start: start, count: count, dataOff: pos + int64(i3), width: 20}
		if count > 0 {
			e := d.readAt(sub.dataOff, 20)
			if len(e) < 19 {
				return nil, nil
			}
			// The spec's entries are exactly 20 bytes; some writers end
			// them with a bare EOL and make them 19.
			if e[18] == '\n' || (e[18] == '\r' && (len(e) < 20 || e[19] != '\n')) {
				sub.width = 19
			}
		}
		sec.subs = append(sec.subs, sub)
		pos = sub.dataOff + count*int64(sub.width)
	}
	return nil, nil
}

// lookup finds object n's newest in-use entry: kind 1 (a = file offset) or
// kind 2 (a = object stream number, b = index in it).
func (d *pdfDoc) lookup(n int64) (kind int, a, b int64) {
	for _, sec := range d.sections {
		if sec.subs != nil || sec.rows == nil {
			for _, s := range sec.subs {
				if n < s.start || n >= s.start+s.count {
					continue
				}
				e := d.readAt(s.dataOff+(n-s.start)*int64(s.width), 18)
				if len(e) < 18 || e[17] != 'n' {
					break // free here; an older section may still hold it
				}
				off, err := strconv.ParseInt(string(e[:10]), 10, 64)
				if err != nil {
					break
				}
				return 1, off, 0
			}
			continue
		}
		rowLen := int64(sec.w[0] + sec.w[1] + sec.w[2])
		var row int64
		for p := 0; p+1 < len(sec.index); p += 2 {
			s, c := sec.index[p], sec.index[p+1]
			if n >= s && n < s+c {
				at := (row + n - s) * rowLen
				if at+rowLen > int64(len(sec.rows)) {
					break
				}
				r := sec.rows[at : at+rowLen]
				t := int64(1)
				if sec.w[0] > 0 {
					t = beInt(r[:sec.w[0]])
				}
				f1 := beInt(r[sec.w[0] : sec.w[0]+sec.w[1]])
				f2 := beInt(r[sec.w[0]+sec.w[1]:])
				if t == 1 || t == 2 {
					return int(t), f1, f2
				}
				break
			}
			row += c
		}
	}
	return 0, 0, 0
}

// object returns object n's value bytes, or nil.
func (d *pdfDoc) object(n int64) []byte {
	kind, a, b := d.lookup(n)
	switch kind {
	case 1:
		v, _ := d.readObjectAt(a, n)
		return v
	case 2:
		stm := d.objStm(a)
		if stm == nil {
			return nil
		}
		off, ok := stm.offs[n]
		_ = b // the header pairs name the object directly; the index is only a hint
		if !ok {
			return nil
		}
		p := skipSpace(stm.data, stm.first+off)
		end, ok := skipValue(stm.data, p, 0)
		if !ok {
			return nil
		}
		return stm.data[p:end]
	}
	return nil
}

// readObjectAt parses `N G obj <value>` at off and returns the value and, for
// a stream, the offset of its data (else -1). want >= 0 must match N. Reads
// grow from 64 KB toward pdfObjReadLimit until the value closes.
func (d *pdfDoc) readObjectAt(off, want int64) ([]byte, int64) {
	for n := 64 << 10; ; n *= 4 {
		if n > pdfObjReadLimit {
			n = pdfObjReadLimit
		}
		b := d.readAt(off, n)
		i := skipSpace(b, 0)
		num, i, ok := scanInt(b, i)
		if !ok || (want >= 0 && num != want) {
			return nil, -1
		}
		_, i, ok = scanInt(b, skipSpace(b, i))
		if !ok {
			return nil, -1
		}
		i = skipSpace(b, i)
		if !bytes.HasPrefix(b[i:], []byte("obj")) {
			return nil, -1
		}
		i = skipSpace(b, i+3)
		end, ok := skipValue(b, i, 0)
		if !ok {
			if len(b) < n || n == pdfObjReadLimit {
				return nil, -1 // the file or the cap ended first
			}
			continue
		}
		v := b[i:end]
		j := skipSpace(b, end)
		if bytes.HasPrefix(b[j:], []byte("stream")) {
			j += 6
			if j < len(b) && b[j] == '\r' {
				j++
			}
			if j < len(b) && b[j] == '\n' {
				j++
			}
			return v, off + int64(j)
		}
		return v, -1
	}
}

// streamData reads and decodes a stream's bytes: unfiltered or FlateDecode,
// with the PNG predictors xref streams use. nil on anything else.
func (d *pdfDoc) streamData(dict []byte, off int64) []byte {
	length, ok := parseInt(d.resolve(dictGet(dict, "/Length"), 0))
	if !ok || length < 0 || length > pdfStreamLimit {
		return nil
	}
	raw := d.readAt(off, int(length))
	filter := bytes.Trim(bytes.TrimSpace(dictGet(dict, "/Filter")), "[] \r\n\t")
	parms := dictGet(dict, "/DecodeParms")
	if bytes.HasPrefix(bytes.TrimSpace(parms), []byte("[")) {
		inner := bytes.TrimSpace(parms)[1:]
		j := skipSpace(inner, 0)
		if end, ok := skipValue(inner, j, 0); ok {
			parms = inner[j:end]
		}
	}
	switch string(filter) {
	case "":
		return raw
	case "/FlateDecode", "/Fl":
	default:
		return nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	out, err := io.ReadAll(io.LimitReader(zr, pdfStreamLimit+1))
	if len(out) > pdfStreamLimit || (err != nil && len(out) == 0) {
		return nil // a truncated tail still yields what inflated before it
	}
	pred, _ := parseInt(dictGet(parms, "/Predictor"))
	if pred < 10 {
		if pred > 1 {
			return nil // TIFF predictor: not used by xref/object streams
		}
		return out
	}
	cols, ok := parseInt(dictGet(parms, "/Columns"))
	if !ok || cols <= 0 {
		cols = 1
	}
	return pngUnpredict(out, int(cols))
}

// pngUnpredict reverses PNG row filters (one byte per sample, as xref
// streams use): each row is a filter-type byte then cols bytes.
func pngUnpredict(in []byte, cols int) []byte {
	stride := cols + 1
	out := make([]byte, 0, len(in)/stride*cols)
	prev := make([]byte, cols)
	for r := 0; r+stride <= len(in); r += stride {
		ft, row := in[r], in[r+1:r+stride]
		cur := make([]byte, cols)
		for i := 0; i < cols; i++ {
			var left, up, ul byte
			if i > 0 {
				left, ul = cur[i-1], prev[i-1]
			}
			up = prev[i]
			switch ft {
			case 0:
				cur[i] = row[i]
			case 1:
				cur[i] = row[i] + left
			case 2:
				cur[i] = row[i] + up
			case 3:
				cur[i] = row[i] + byte((int(left)+int(up))/2)
			case 4:
				cur[i] = row[i] + paeth(left, up, ul)
			default:
				return nil
			}
		}
		out = append(out, cur...)
		prev = cur
	}
	return out
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// objStm decodes object stream n once per PDFMeta call.
func (d *pdfDoc) objStm(n int64) *pdfObjStm {
	if s, ok := d.stms[n]; ok {
		return s
	}
	d.stms[n] = nil
	kind, off, _ := d.lookup(n)
	if kind != 1 {
		return nil
	}
	dict, streamOff := d.readObjectAt(off, n)
	if !isDict(dict) || streamOff < 0 {
		return nil
	}
	data := d.streamData(dict, streamOff)
	first, ok1 := parseInt(dictGet(dict, "/First"))
	count, ok2 := parseInt(dictGet(dict, "/N"))
	if data == nil || !ok1 || !ok2 || first < 0 || first > int64(len(data)) || count < 0 {
		return nil
	}
	s := &pdfObjStm{data: data, first: int(first), offs: map[int64]int{}}
	hdr := data[:first]
	i := 0
	for k := int64(0); k < count; k++ {
		num, j, ok := scanInt(hdr, skipSpace(hdr, i))
		if !ok {
			break
		}
		o, j2, ok := scanInt(hdr, skipSpace(hdr, j))
		if !ok || o < 0 || int(first+o) > len(data) {
			break
		}
		s.offs[num] = int(o)
		i = j2
	}
	d.stms[n] = s
	return s
}

// resolve follows an indirect reference (`N G R`) to its value; any other
// value comes back as is.
func (d *pdfDoc) resolve(v []byte, depth int) []byte {
	n, ok := parseRef(v)
	if !ok {
		return v
	}
	if depth > 8 || d.sections == nil {
		return nil
	}
	return d.resolve(d.object(n), depth+1)
}

// pageCount reads /Root → /Pages → /Count.
func (d *pdfDoc) pageCount(trailer []byte) int {
	root := d.resolve(dictGet(trailer, "/Root"), 0)
	if !isDict(root) {
		return 0
	}
	pages := d.resolve(dictGet(root, "/Pages"), 0)
	if !isDict(pages) {
		return 0
	}
	n, ok := parseInt(d.resolve(dictGet(pages, "/Count"), 0))
	if !ok || n < 0 || n > pdfMaxPages {
		return 0
	}
	return int(n)
}

// text decodes a (possibly indirect) string value.
func (d *pdfDoc) text(v []byte) string {
	v = bytes.TrimSpace(d.resolve(v, 0))
	var s string
	if len(v) > 0 {
		switch v[0] {
		case '(':
			s, _ = pdfLiteralString(v)
		case '<':
			s, _ = pdfHexString(v)
		}
	}
	return strings.TrimSpace(s)
}

// --- a minimal PDF object tokenizer ---------------------------------------

func isPDFSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isPDFDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

// skipSpace skips whitespace and comments from i.
func skipSpace(b []byte, i int) int {
	for i < len(b) {
		switch {
		case isPDFSpace(b[i]):
			i++
		case b[i] == '%':
			for i < len(b) && b[i] != '\n' && b[i] != '\r' {
				i++
			}
		default:
			return i
		}
	}
	return i
}

// scanInt reads an unsigned or signed integer token at i.
func scanInt(b []byte, i int) (int64, int, bool) {
	j := i
	if j < len(b) && (b[j] == '+' || b[j] == '-') {
		j++
	}
	k := j
	for k < len(b) && b[k] >= '0' && b[k] <= '9' {
		k++
	}
	if k == j || k-j > 18 || (k < len(b) && !isPDFSpace(b[k]) && !isPDFDelim(b[k])) {
		return 0, i, false
	}
	v, err := strconv.ParseInt(string(b[i:k]), 10, 64)
	return v, k, err == nil
}

// skipValue returns the end of the PDF value starting at i.
func skipValue(b []byte, i, depth int) (int, bool) {
	if i >= len(b) || depth > 32 {
		return i, false
	}
	switch c := b[i]; {
	case c == '<' && i+1 < len(b) && b[i+1] == '<':
		i += 2
		for {
			i = skipSpace(b, i)
			if i+1 < len(b) && b[i] == '>' && b[i+1] == '>' {
				return i + 2, true
			}
			var ok bool
			if i, ok = skipValue(b, i, depth+1); !ok {
				return i, false
			}
		}
	case c == '<':
		end := bytes.IndexByte(b[i:], '>')
		if end < 0 {
			return i, false
		}
		return i + end + 1, true
	case c == '[':
		i++
		for {
			i = skipSpace(b, i)
			if i < len(b) && b[i] == ']' {
				return i + 1, true
			}
			var ok bool
			if i, ok = skipValue(b, i, depth+1); !ok {
				return i, false
			}
		}
	case c == '(':
		nest := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '\\':
				j++
			case '(':
				nest++
			case ')':
				nest--
				if nest == 0 {
					return j + 1, true
				}
			}
		}
		return i, false
	case c == '/':
		j := i + 1
		for j < len(b) && !isPDFSpace(b[j]) && !isPDFDelim(b[j]) {
			j++
		}
		return j, true
	case c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9'):
		j := i + 1
		for j < len(b) && (b[j] == '.' || (b[j] >= '0' && b[j] <= '9')) {
			j++
		}
		if j < len(b) && !isPDFSpace(b[j]) && !isPDFDelim(b[j]) {
			return i, false
		}
		// `N G R` is one value: an indirect reference.
		if _, k, ok := scanInt(b, skipSpace(b, j)); ok && k > skipSpace(b, j) {
			k = skipSpace(b, k)
			if k < len(b) && b[k] == 'R' && (k+1 == len(b) || isPDFSpace(b[k+1]) || isPDFDelim(b[k+1])) {
				return k + 1, true
			}
		}
		return j, true
	case c >= 'a' && c <= 'z':
		j := i
		for j < len(b) && b[j] >= 'a' && b[j] <= 'z' {
			j++
		}
		return j, true
	}
	return i, false
}

// isDict reports whether v is a `<< … >>` value.
func isDict(v []byte) bool {
	v = bytes.TrimSpace(v)
	return len(v) >= 4 && v[0] == '<' && v[1] == '<'
}

// dictGet returns the value of a top-level key in a dictionary, or nil.
func dictGet(dict []byte, key string) []byte {
	dict = bytes.TrimSpace(dict)
	if !isDict(dict) {
		return nil
	}
	i := 2
	for {
		i = skipSpace(dict, i)
		if i >= len(dict) || dict[i] != '/' {
			return nil
		}
		kEnd, _ := skipValue(dict, i, 0)
		name := dict[i:kEnd]
		vStart := skipSpace(dict, kEnd)
		vEnd, ok := skipValue(dict, vStart, 0)
		if !ok {
			return nil
		}
		if string(name) == key {
			return dict[vStart:vEnd]
		}
		i = vEnd
	}
}

func parseInt(v []byte) (int64, bool) {
	v = bytes.TrimSpace(v)
	if len(v) == 0 {
		return 0, false
	}
	n, end, ok := scanInt(v, 0)
	return n, ok && end == len(v)
}

func parseRef(v []byte) (int64, bool) {
	f := bytes.Fields(v)
	if len(f) != 3 || string(f[2]) != "R" {
		return 0, false
	}
	n, err := strconv.ParseInt(string(f[0]), 10, 64)
	return n, err == nil && n >= 0
}

func parseIntArray(v []byte) []int64 {
	v = bytes.TrimSpace(v)
	if len(v) < 2 || v[0] != '[' || v[len(v)-1] != ']' {
		return nil
	}
	var out []int64
	for _, f := range bytes.Fields(v[1 : len(v)-1]) {
		n, err := strconv.ParseInt(string(f), 10, 64)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func leadingInt(b []byte) (int64, bool) {
	n, _, ok := scanInt(b, skipSpace(b, 0))
	return n, ok && n >= 0
}

func beInt(b []byte) int64 {
	var v int64
	for _, c := range b {
		v = v<<8 | int64(c)
	}
	return v
}

// pdfLiteralString decodes a PDF literal string `(...)` with backslash escapes
// and balanced nested parentheses. The octal escape (\ddd, one to three
// digits) carries raw bytes: LilyPond — so every Mutopia score — writes its
// titles as UTF-16 that way, `(\376\377\000V\000o…)`, and without it the BOM
// and every high byte came out as digits.
func pdfLiteralString(b []byte) (string, bool) {
	if len(b) == 0 || b[0] != '(' {
		return "", false
	}
	var out []byte
	depth := 1
	for i := 1; i < len(b) && i < 4096; i++ {
		c := b[i]
		switch c {
		case '\\':
			if i+1 < len(b) {
				i++
				switch e := b[i]; {
				case e == 'n':
					out = append(out, '\n')
				case e == 'r':
					out = append(out, '\r')
				case e == 't':
					out = append(out, '\t')
				case e == 'b':
					out = append(out, '\b')
				case e == 'f':
					out = append(out, '\f')
				case e >= '0' && e <= '7':
					v := int(e - '0')
					for k := 0; k < 2 && i+1 < len(b) && b[i+1] >= '0' && b[i+1] <= '7'; k++ {
						i++
						v = v*8 + int(b[i]-'0')
					}
					out = append(out, byte(v)) // high-order overflow is ignored, per the spec
				case e == '\r':
					// A backslash at a line end continues the string.
					if i+1 < len(b) && b[i+1] == '\n' {
						i++
					}
				case e == '\n':
				default:
					out = append(out, e)
				}
			}
		case '(':
			depth++
			out = append(out, c)
		case ')':
			depth--
			if depth == 0 {
				return decodePDFText(out), true
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return "", false
}

// pdfHexString decodes a PDF hex string `<...>`.
func pdfHexString(b []byte) (string, bool) {
	end := bytes.IndexByte(b, '>')
	if len(b) == 0 || b[0] != '<' || end < 0 || end > 4096 {
		return "", false
	}
	hexDigits := make([]byte, 0, end-1)
	for _, c := range b[1:end] {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			hexDigits = append(hexDigits, c)
		}
	}
	if len(hexDigits)%2 == 1 {
		hexDigits = append(hexDigits, '0') // PDF pads a trailing odd digit
	}
	raw := make([]byte, len(hexDigits)/2)
	for i := 0; i < len(raw); i++ {
		raw[i] = hexNibble(hexDigits[2*i])<<4 | hexNibble(hexDigits[2*i+1])
	}
	return decodePDFText(raw), true
}

func hexNibble(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// decodePDFText maps a PDF text string's bytes to UTF-8: UTF-16BE when it
// carries the FEFF BOM, else treated as (approximately) Latin-1.
func decodePDFText(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
		u := make([]uint16, 0, (len(b)-2)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return string(utf16.Decode(u))
	}
	rs := make([]rune, len(b))
	for i, c := range b {
		rs[i] = rune(c)
	}
	return string(rs)
}
