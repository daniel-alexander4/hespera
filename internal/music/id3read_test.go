package music

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// tagOnlyReader serves data but fails any Read that would go past limit —
// the bytes after an ID3v2 tag are audio the fallback must never read.
type tagOnlyReader struct {
	r     *bytes.Reader
	pos   int
	limit int
}

func (s *tagOnlyReader) Read(p []byte) (int, error) {
	if s.pos+len(p) > s.limit {
		return 0, errors.New("read past the end of the ID3v2 tag")
	}
	n, err := s.r.Read(p)
	s.pos += n
	return n, err
}

// TestReadID3v2TagReadsOnlyTheTag: the MP3 fallback reads the 10-byte header
// plus the declared tag size and nothing more (it used to os.ReadFile the
// whole recording).
func TestReadID3v2TagReadsOnlyTheTag(t *testing.T) {
	tag := id3Tag(3, v23Text("TIT2", "Song"))
	file := append(append([]byte{}, tag...), make([]byte, 1<<20)...) // + 1 MiB of "audio"
	raw, err := readID3v2Tag(&tagOnlyReader{r: bytes.NewReader(file), limit: len(tag)})
	if err != nil {
		t.Fatalf("readID3v2Tag: %v", err)
	}
	if !bytes.Equal(raw, tag) {
		t.Fatalf("got %d bytes, want exactly the %d-byte tag", len(raw), len(tag))
	}
	frames, err := parseID3v2TextFrames(raw)
	if err != nil || frames["TIT2"] != "Song" {
		t.Fatalf("frames = %v err=%v, want TIT2=Song", frames, err)
	}
}

// TestReadID3v2TagRefusesTruncated: a tag declaring more bytes than the file
// holds is an error, not a short buffer.
func TestReadID3v2TagRefusesTruncated(t *testing.T) {
	tag := id3Tag(3, v23Text("TIT2", "Song"))
	if _, err := readID3v2Tag(bytes.NewReader(tag[:len(tag)-3])); err == nil {
		t.Fatal("truncated tag accepted")
	}
	if _, err := readID3v2Tag(io.MultiReader()); err == nil {
		t.Fatal("empty input accepted")
	}
}
