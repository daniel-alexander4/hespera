package bookscan

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type rarFile struct {
	name string
	data []byte
}

// storedRAR builds a RAR 4.x archive whose entries use the "store" method (no
// compression) — enough to exercise the RAR reader without a rar binary, which
// is not free software and so not on the test machine. solid marks every entry
// after the first as solid, the layout that forces sequential decoding.
func storedRAR(t *testing.T, solid bool, files ...rarFile) []byte {
	t.Helper()
	var out bytes.Buffer
	out.Write([]byte("Rar!\x1a\x07\x00"))
	block := func(body []byte) { // body starts at HEAD_TYPE
		var crc [2]byte
		binary.LittleEndian.PutUint16(crc[:], uint16(crc32.ChecksumIEEE(body)))
		out.Write(crc[:])
		out.Write(body)
	}
	mainFlags := uint16(0)
	if solid {
		mainFlags = 0x0008
	}
	main := []byte{0x73, 0, 0, 13, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(main[1:], mainFlags)
	block(main)
	for i, f := range files {
		flags := uint16(0x8000)
		if solid && i > 0 {
			flags |= 0x0010
		}
		h := make([]byte, 30+len(f.name))
		h[0] = 0x74
		binary.LittleEndian.PutUint16(h[1:], flags)
		binary.LittleEndian.PutUint16(h[3:], uint16(32+len(f.name)))
		binary.LittleEndian.PutUint32(h[5:], uint32(len(f.data))) // packed
		binary.LittleEndian.PutUint32(h[9:], uint32(len(f.data))) // unpacked
		h[13] = 3                                                 // host OS: Unix
		binary.LittleEndian.PutUint32(h[14:], crc32.ChecksumIEEE(f.data))
		binary.LittleEndian.PutUint32(h[18:], 0x5A210000) // DOS time
		h[22] = 29                                        // version needed
		h[23] = 0x30                                      // method: store
		binary.LittleEndian.PutUint16(h[24:], uint16(len(f.name)))
		binary.LittleEndian.PutUint32(h[26:], 0o100644)
		copy(h[30:], f.name)
		block(h)
		out.Write(f.data)
	}
	block([]byte{0x7b, 0, 0x40, 7, 0})
	return out.Bytes()
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func comicFixture() []rarFile {
	return []rarFile{
		{"Comic/page10.jpg", []byte("ten")},
		{"Comic/page2.jpg", []byte("two")},
		{"Comic/.DS_Store", []byte("junk")},
		{"Comic/notes.txt", []byte("not a page")},
		{"__MACOSX/Comic/._page2.jpg", []byte("fork")},
		{"Comic/page1.png", []byte("one")},
	}
}

func TestCBRPagesAndEntriesBothLayouts(t *testing.T) {
	for _, solid := range []bool{false, true} {
		p := writeTemp(t, "c.cbr", storedRAR(t, solid, comicFixture()...))
		pages, err := ComicPages(p)
		if err != nil {
			t.Fatalf("solid=%v: %v", solid, err)
		}
		want := []string{"Comic/page1.png", "Comic/page2.jpg", "Comic/page10.jpg"}
		if !reflect.DeepEqual(pages, want) {
			t.Fatalf("solid=%v: pages %q, want %q", solid, pages, want)
		}
		// Read out of archive order, so the solid path has to stream past
		// earlier entries to reach each one.
		for name, body := range map[string]string{"Comic/page2.jpg": "two", "Comic/page1.png": "one", "Comic/page10.jpg": "ten"} {
			rc, err := ComicEntry(p, name)
			if err != nil {
				t.Fatalf("solid=%v: open %s: %v", solid, name, err)
			}
			got, err := io.ReadAll(rc)
			rc.Close()
			if err != nil || string(got) != body {
				t.Fatalf("solid=%v: %s = %q %v, want %q", solid, name, got, err, body)
			}
		}
		if _, err := ComicEntry(p, "Comic/missing.jpg"); err == nil {
			t.Fatalf("solid=%v: a missing entry opened", solid)
		}
	}
}

// TestComicFormatComesFromTheBytes: a ".cbr" that is really a zip (common)
// and a ".cbz" that is really a RAR both read.
func TestComicFormatComesFromTheBytes(t *testing.T) {
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, _ := zw.Create("p1.jpg")
	w.Write([]byte("zip page"))
	zw.Close()
	zipAsCBR := writeTemp(t, "really-zip.cbr", zb.Bytes())
	rarAsCBZ := writeTemp(t, "really-rar.cbz", storedRAR(t, false, rarFile{"p1.jpg", []byte("rar page")}))
	for p, body := range map[string]string{zipAsCBR: "zip page", rarAsCBZ: "rar page"} {
		pages, err := ComicPages(p)
		if err != nil || len(pages) != 1 {
			t.Fatalf("%s: %v %v", filepath.Base(p), pages, err)
		}
		rc, err := ComicEntry(p, pages[0])
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		if string(got) != body {
			t.Fatalf("%s read %q", filepath.Base(p), got)
		}
	}
	if _, err := ComicPages(writeTemp(t, "x.cbr", []byte("%PDF-1.4 nope"))); err == nil {
		t.Fatal("a non-archive listed pages")
	}
	if _, err := ComicPages(writeTemp(t, "empty.cbr", storedRAR(t, false, rarFile{"readme.txt", []byte("hi")}))); err == nil {
		t.Fatal("an archive with no images listed pages")
	}
}
