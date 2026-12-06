package bookscan

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"hespera/internal/config"
)

// pdfBuilder writes a synthetic PDF and records each object's byte offset, so
// the xref sections it writes point at the real bytes.
type pdfBuilder struct {
	buf  bytes.Buffer
	offs map[int]int
}

func newPDF(version string) *pdfBuilder {
	b := &pdfBuilder{offs: map[int]int{}}
	b.buf.WriteString("%PDF-" + version + "\n%\xe2\xe3\xcf\xd3\n")
	return b
}

func (b *pdfBuilder) obj(n int, body string) {
	b.offs[n] = b.buf.Len()
	fmt.Fprintf(&b.buf, "%d 0 obj\n%s\nendobj\n", n, body)
}

// pad writes at least n bytes of comment lines.
func (b *pdfBuilder) pad(n int) {
	line := "% " + strings.Repeat("x", 76) + "\n"
	for w := 0; w < n; w += len(line) {
		b.buf.WriteString(line)
	}
}

// classicXref writes an xref table covering nums (one subsection each, plus
// the free head entry when base) and its trailer; it returns the table's
// offset.
func (b *pdfBuilder) classicXref(base bool, trailer string, nums ...int) int {
	at := b.buf.Len()
	b.buf.WriteString("xref\n")
	if base {
		b.buf.WriteString("0 1\n0000000000 65535 f \n")
	}
	sort.Ints(nums)
	for _, n := range nums {
		fmt.Fprintf(&b.buf, "%d 1\n%010d 00000 n \n", n, b.offs[n])
	}
	fmt.Fprintf(&b.buf, "trailer\n%s\nstartxref\n%d\n%%%%EOF\n", trailer, at)
	return at
}

func (b *pdfBuilder) write(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b.buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func deflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := zlib.NewWriter(&out)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestPDFMetaFollowsTrailerInfo is OpenStax's Calculus Volume 1 in miniature:
// the Info object sits outside both 256 KB windows, and the tail window holds
// an optional-content layer's `/Title (Layer 1) /Visible true` — which the
// window scan's last-/Title-wins used to list the book under.
func TestPDFMetaFollowsTrailerInfo(t *testing.T) {
	b := newPDF("1.4")
	b.pad(300 << 10)
	b.obj(1, "<< /Producer (Prince 15) /Title (Calculus Volume 1) /Author (OpenStax) >>")
	b.pad(300 << 10)
	b.obj(2, "<< /Type /Catalog /Pages 3 0 R /OCProperties << /OCGs [4 0 R] >> >>")
	b.obj(3, "<< /Type /Pages /Kids [] /Count 873 >>")
	b.obj(4, "<< /Title (Layer 1) /Visible true >>")
	b.classicXref(true, "<< /Size 5 /Root 2 0 R /Info 1 0 R >>", 1, 2, 3, 4)
	p := b.write(t, "calculus.pdf")

	size := b.buf.Len()
	if info := b.offs[1]; info < pdfMetaScanLimit || info > size-pdfMetaScanLimit {
		t.Fatalf("fixture: Info at %d of %d is inside a window", info, size)
	}
	title, author, pages := PDFMeta(p)
	if title != "Calculus Volume 1" || author != "OpenStax" {
		t.Fatalf("meta = %q / %q, want the trailer's Info dict", title, author)
	}
	if pages != 873 {
		t.Fatalf("pages = %d, want the page tree's /Count 873", pages)
	}
}

// TestPDFMetaIncrementalUpdate: the reader's Save appends an update whose
// xref section holds only what changed; the catalog and page tree are found
// by following /Prev to the original section, and the newest Info wins.
func TestPDFMetaIncrementalUpdate(t *testing.T) {
	b := newPDF("1.4")
	b.obj(1, "<< /Title (Old Title) >>")
	b.obj(2, "<< /Type /Catalog /Pages 3 0 R >>")
	b.obj(3, "<< /Type /Pages /Kids [] /Count 4 >>")
	base := b.classicXref(true, "<< /Size 4 /Root 2 0 R /Info 1 0 R >>", 1, 2, 3)
	b.obj(4, "<< /Title (New Title) /Author (Editor) >>")
	b.classicXref(false, fmt.Sprintf("<< /Size 5 /Root 2 0 R /Info 4 0 R /Prev %d >>", base), 4)
	p := b.write(t, "saved.pdf")

	title, author, pages := PDFMeta(p)
	if title != "New Title" || author != "Editor" {
		t.Fatalf("meta = %q / %q, want the update's Info", title, author)
	}
	if pages != 4 {
		t.Fatalf("pages = %d, want 4 through /Prev", pages)
	}
}

// TestPDFMetaXRefStream: a PDF 1.5 file whose xref is a compressed stream
// (Flate + PNG Up predictor) and whose Info, catalog and page tree all sit
// inside a compressed object stream — no /Title is visible in the raw bytes.
func TestPDFMetaXRefStream(t *testing.T) {
	b := newPDF("1.5")
	objs := []string{
		"<< /Title (Xref Stream \\(Compressed\\) Title) /Author <FEFF0041006E006E> >>",
		"<< /Type /Catalog /Pages 3 0 R >>",
		"<< /Type /Pages /Kids [] /Count 12 >>",
	}
	var hdr, body bytes.Buffer
	for i, o := range objs {
		fmt.Fprintf(&hdr, "%d %d ", i+1, body.Len())
		body.WriteString(o + "\n")
	}
	stm := deflate(t, append(hdr.Bytes(), body.Bytes()...))
	b.offs[4] = b.buf.Len()
	fmt.Fprintf(&b.buf, "4 0 obj\n<< /Type /ObjStm /N 3 /First %d /Filter /FlateDecode /Length %d >>\nstream\n", hdr.Len(), len(stm))
	b.buf.Write(stm)
	b.buf.WriteString("\nendstream\nendobj\n")

	// Rows: type(1) field2(4) field3(2), PNG-Up-filtered.
	xrefAt := b.buf.Len()
	rows := [][]int{{0, 0, 65535}, {2, 4, 0}, {2, 4, 1}, {2, 4, 2}, {1, b.offs[4], 0}, {1, xrefAt, 0}}
	prev := make([]byte, 7)
	var raw []byte
	for _, r := range rows {
		cur := []byte{byte(r[0]), byte(r[1] >> 24), byte(r[1] >> 16), byte(r[1] >> 8), byte(r[1]), byte(r[2] >> 8), byte(r[2])}
		raw = append(raw, 2)
		for i := range cur {
			raw = append(raw, cur[i]-prev[i])
		}
		prev = cur
	}
	xs := deflate(t, raw)
	fmt.Fprintf(&b.buf, "5 0 obj\n<< /Type /XRef /Size 6 /W [1 4 2] /Root 2 0 R /Info 1 0 R "+
		"/Filter /FlateDecode /DecodeParms << /Columns 7 /Predictor 12 >> /Length %d >>\nstream\n", len(xs))
	b.buf.Write(xs)
	fmt.Fprintf(&b.buf, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", xrefAt)
	p := b.write(t, "xrefstm.pdf")

	if bytes.Contains(b.buf.Bytes(), []byte("/Title")) {
		t.Fatal("fixture: a raw /Title would let the window scan pass this")
	}
	title, author, pages := PDFMeta(p)
	if title != "Xref Stream (Compressed) Title" || author != "Ann" {
		t.Fatalf("meta = %q / %q", title, author)
	}
	if pages != 12 {
		t.Fatalf("pages = %d, want 12", pages)
	}
}

// TestPDFMetaWindowSkipsNonInfoTitles: when the xref chain can't be followed
// (here: no startxref at all), the window scan still takes the last /Title —
// but never one from an optional-content layer or an outline item. Each
// decoy trips one guard on its own.
func TestPDFMetaWindowSkipsNonInfoTitles(t *testing.T) {
	for name, decoy := range map[string]string{
		"visible": "<< /Title (Layer 1) /Visible true >>",
		"ocg":     "<< /Type /OCG /Title (Layer 1) >>",
		"outline": "<< /Title (Chapter 3) /Parent 9 0 R /Dest [1 0 R /Fit] >>",
	} {
		t.Run(name, func(t *testing.T) {
			pdf := "%PDF-1.4\n1 0 obj\n<< /Title (Real Title) /Author (A. Writer) >>\nendobj\n" +
				"2 0 obj\n" + decoy + "\nendobj\n%%EOF\n"
			p := filepath.Join(t.TempDir(), "w.pdf")
			if err := os.WriteFile(p, []byte(pdf), 0o644); err != nil {
				t.Fatal(err)
			}
			if title, _, _ := PDFMeta(p); title != "Real Title" {
				t.Fatalf("title = %q, want the Info dict's, not the %s decoy's", title, name)
			}
		})
	}
}

// TestScanFilePDFPageCount: a scan stores the page tree's count, and a PDF row
// stored with no count (before PDFMeta read one) gets it on the next walk even
// though the file is unchanged — without its title being re-read, so a title
// set after the scan (Textbooks writes the catalog's) survives.
func TestScanFilePDFPageCount(t *testing.T) {
	db := openTestDB(t)
	mediaRoot := t.TempDir()
	libRoot := filepath.Join(mediaRoot, "books")
	if err := os.MkdirAll(libRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	libID := seedLibrary(t, db, libRoot)
	s := New(config.Config{MediaRoot: mediaRoot, DataDir: t.TempDir()}, db)

	b := newPDF("1.4")
	b.obj(1, "<< /Title (Embedded Title) >>")
	b.obj(2, "<< /Type /Catalog /Pages 3 0 R >>")
	b.obj(3, "<< /Type /Pages /Kids [] /Count 37 >>")
	b.classicXref(true, "<< /Size 4 /Root 2 0 R /Info 1 0 R >>", 1, 2, 3)
	path := filepath.Join(libRoot, "book.pdf")
	if err := os.WriteFile(path, b.buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	id, err := s.ScanFile(ctx, libID, path)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (title string, pages int) {
		t.Helper()
		if err := db.QueryRow("SELECT title, page_count FROM books WHERE id=?", id).Scan(&title, &pages); err != nil {
			t.Fatal(err)
		}
		return
	}
	if title, pages := read(); title != "Embedded Title" || pages != 37 {
		t.Fatalf("scanned row = %q / %d pages, want Embedded Title / 37", title, pages)
	}

	// A row as an older build left it, with a title set after the scan.
	if _, err := db.Exec("UPDATE books SET page_count=0, title='Catalog Title' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanFile(ctx, libID, path); err != nil {
		t.Fatal(err)
	}
	if title, pages := read(); pages != 37 {
		t.Fatalf("unchanged PDF with no count: pages = %d, want 37 re-probed", pages)
	} else if title != "Catalog Title" {
		t.Fatalf("title = %q: the count re-probe must not re-read the title", title)
	}
}
