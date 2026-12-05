package bookscan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/nwaples/rardecode/v2"
)

// Comic archives come as zip (CBZ) or RAR (CBR), and the extension is often
// wrong — a ".cbr" that is really a zip is common, the reverse less so — so
// ComicPages and ComicEntry pick the reader from the file's first bytes, never
// from its name.

// rarMaxDictionary bounds the memory one RAR decode may ask for. RAR5 allows
// dictionaries up to 4 GB (the decoder's default cap); a comic made by WinRAR
// uses 4 MB (RAR4) or 32 MB (RAR5). 256 MB fits a Raspberry Pi and refuses a
// file built to exhaust it.
const rarMaxDictionary = 256 << 20

// maxComicEntryBytes bounds one page served or extracted from an archive.
const maxComicEntryBytes = 64 << 20

var (
	zipMagic = []byte("PK\x03\x04")
	rarMagic = []byte("Rar!\x1a\x07") // RAR4 (…\x00) and RAR5 (…\x01\x00)
)

// errNotComic: the file is neither a zip nor a RAR archive.
var errNotComic = errors.New("not a zip or RAR archive")

// ArchiveKind reports "zip", "rar" or "" from a file's first bytes.
func ArchiveKind(filePath string) string {
	f, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 8)
	n, _ := io.ReadFull(f, head)
	return archiveKindOf(head[:n])
}

func archiveKindOf(head []byte) string {
	switch {
	case bytes.HasPrefix(head, zipMagic):
		return "zip"
	case bytes.HasPrefix(head, rarMagic):
		return "rar"
	}
	return ""
}

// ComicPages lists a CBZ or CBR's image entries in natural reading order.
func ComicPages(filePath string) ([]string, error) {
	switch ArchiveKind(filePath) {
	case "zip":
		return CBZPages(filePath)
	case "rar":
		return CBRPages(filePath)
	}
	return nil, errNotComic
}

// ComicEntry opens one page of a CBZ or CBR by exact name.
func ComicEntry(filePath, name string) (io.ReadCloser, error) {
	switch ArchiveKind(filePath) {
	case "zip":
		return ZipEntry(filePath, name)
	case "rar":
		return rarEntry(filePath, name)
	}
	return nil, errNotComic
}

func rarOptions() []rardecode.Option {
	return []rardecode.Option{rardecode.MaxDictionarySize(rarMaxDictionary)}
}

// CBRPages lists a RAR comic's image entries in natural reading order, with
// the same junk rules as CBZPages. Listing reads headers only; nothing is
// decompressed. An encrypted archive is refused — there is no password to
// give it.
func CBRPages(filePath string) ([]string, error) {
	files, err := rardecode.List(filePath, rarOptions()...)
	if err != nil {
		return nil, fmt.Errorf("open cbr: %w", err)
	}
	var pages []string
	for _, f := range files {
		if f.IsDir || f.LinkType != 0 {
			continue
		}
		if f.Encrypted || f.HeaderEncrypted {
			return nil, errors.New("cbr is password-protected")
		}
		base := path.Base(f.Name)
		if strings.HasPrefix(base, ".") || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		if cbzImageExts[strings.ToLower(path.Ext(base))] {
			pages = append(pages, f.Name)
		}
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("cbr contains no images")
	}
	sort.Slice(pages, func(i, j int) bool { return naturalLess(pages[i], pages[j]) })
	return pages, nil
}

// rarEntry opens one entry of a RAR archive. A non-solid entry is opened
// directly; a solid one can only be reached by decoding every entry before it
// in the archive, so it is streamed through to its position. Either way the
// reader stops at maxComicEntryBytes.
func rarEntry(filePath, name string) (io.ReadCloser, error) {
	files, err := rardecode.List(filePath, rarOptions()...)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	var target *rardecode.File
	for _, f := range files {
		if f.Name == name && !f.IsDir {
			target = f
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("rar entry %q not found", name)
	}
	if target.Encrypted {
		return nil, errors.New("rar entry is encrypted")
	}
	if !target.Solid {
		rc, err := target.Open()
		if err != nil {
			return nil, err
		}
		return limitedCloser{io.LimitReader(rc, maxComicEntryBytes), rc}, nil
	}
	rr, err := rardecode.OpenReader(filePath, rarOptions()...)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	for {
		h, err := rr.Next()
		if err != nil {
			rr.Close()
			if err == io.EOF {
				return nil, fmt.Errorf("rar entry %q not found", name)
			}
			return nil, err
		}
		if h.Name == name && !h.IsDir {
			return limitedCloser{io.LimitReader(rr, maxComicEntryBytes), rr}, nil
		}
	}
}

type limitedCloser struct {
	io.Reader
	io.Closer
}
