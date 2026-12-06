package bookscan

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzPDFMeta: whatever the bytes, PDFMeta returns (never panics or hangs) —
// it follows offsets and lengths the file itself claims. The seeds run as an
// ordinary test; `go test -fuzz FuzzPDFMeta` explores further.
func FuzzPDFMeta(f *testing.F) {
	f.Add([]byte("%PDF-1.4\n1 0 obj\n<< /Title (T) >>\nendobj\nxref\n0 2\n0000000000 65535 f \n0000000009 00000 n \ntrailer\n<< /Size 2 /Info 1 0 R /Root 1 0 R /Prev 0 >>\nstartxref\n44\n%%EOF\n"))
	f.Add([]byte("%PDF-1.5\n5 0 obj\n<< /Type /XRef /W [1 4 2] /Length 99999999 /Index [0 5 3] >>\nstream\nxx\nendstream\nendobj\nstartxref\n9\n%%EOF"))
	f.Add([]byte("%PDF-1.4\n<< /Title (Layer 1) /Visible true >> << << [ [ ( \\"))
	f.Add([]byte("%PDF-1.4\n1 0 obj\n<< /Pages 1 0 R /Count 1 0 R /Root 1 0 R >>\nendobj\nxref\n1 1\n0000000009 00000 n \ntrailer\n<< /Root 1 0 R /Info 1 0 R >>\nstartxref\n62\n%%EOF\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "f.pdf")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		_, _, pages := PDFMeta(p)
		if pages < 0 || pages > pdfMaxPages {
			t.Fatalf("pages = %d", pages)
		}
	})
}
