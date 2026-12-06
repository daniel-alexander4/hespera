package bookscan

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestZipEntryRefusesOversizedEntry: a zip entry declaring more than
// maxComicEntryBytes uncompressed (a deflate bomb compresses ~1000:1) is
// refused before inflation, on both the EPUB (ZipEntry) and CBZ (ComicEntry)
// paths — cover extraction and the reader's asset handler both open through
// them. A normal entry beside it still opens.
func TestZipEntryRefusesOversizedEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bomb.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	small, err := zw.Create("001.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := small.Write([]byte("\xff\xd8\xff small page")); err != nil {
		t.Fatal(err)
	}
	big, err := zw.Create("002.jpg")
	if err != nil {
		t.Fatal(err)
	}
	zeros := make([]byte, 1<<20)
	for written := int64(0); written <= maxComicEntryBytes; written += int64(len(zeros)) {
		if _, err := big.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	for name, open := range map[string]func(string, string) (io.ReadCloser, error){
		"ZipEntry": ZipEntry, "ComicEntry": ComicEntry,
	} {
		rc, err := open(path, "002.jpg")
		if err == nil {
			rc.Close()
			t.Fatalf("%s opened an entry larger than maxComicEntryBytes", name)
		}
		if !errors.Is(err, errEntryTooLarge) {
			t.Fatalf("%s: err = %v, want errEntryTooLarge", name, err)
		}
		rc, err = open(path, "001.jpg")
		if err != nil {
			t.Fatalf("%s refused a normal entry: %v", name, err)
		}
		rc.Close()
	}
}
