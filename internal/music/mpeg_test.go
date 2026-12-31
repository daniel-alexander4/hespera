package music

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// frames is n MPEG frames with the given header, each of size bytes.
func frames(n, size int, hdr ...byte) []byte {
	f := make([]byte, size)
	copy(f, hdr)
	return bytes.Repeat(f, n)
}

func TestHasMPEGAudio(t *testing.T) {
	v1l3 := frames(4, 417, 0xFF, 0xFB, 0x90, 0x00) // 128 kbps, 44.1 kHz
	emptyID3 := append([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 100}, bytes.Repeat([]byte{0xFF}, 100)...)
	bigID3 := append([]byte{'I', 'D', '3', 3, 0, 0, 0, 16, 0, 0}, make([]byte, 16<<14)...) // a tag longer than the window
	changed := append(frames(1, 417, 0xFF, 0xFB, 0x90, 0x00), frames(2, 384, 0xFF, 0xFB, 0x94, 0x00)...)
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"mpeg-1 layer III":        {v1l3, true},
		"mpeg-1 layer II":         {frames(3, 626, 0xFF, 0xFD, 0xA0, 0x00), true}, // 192 kbps, 44.1 kHz
		"mpeg-2 layer III":        {frames(3, 208, 0xFF, 0xF3, 0x80, 0x00), true}, // 64 kbps, 22.05 kHz
		"mpeg-2.5 layer III":      {frames(3, 208, 0xFF, 0xE3, 0x40, 0x00), true}, // 32 kbps, 11.025 kHz
		"padded frames":           {frames(3, 418, 0xFF, 0xFB, 0x92, 0x00), true},
		"after an ID3 tag":        {append(append([]byte{}, emptyID3...), v1l3...), true},
		"after a long ID3 tag":    {append(append([]byte{}, bigID3...), v1l3...), true},
		"after junk":              {append(bytes.Repeat([]byte{0xFF, 0x00}, 500), v1l3...), true},
		"two frames":              {frames(2, 417, 0xFF, 0xFB, 0x90, 0x00), false},
		"frames of another size":  {frames(6, 400, 0xFF, 0xFB, 0x90, 0x00), false},
		"sample rate changes":     {changed, false},
		"no such bit rate":        {frames(4, 417, 0xFF, 0xFB, 0xF0, 0x00), false},
		"text":                    {bytes.Repeat([]byte("not audio "), 400), false},
		"all ones":                {bytes.Repeat([]byte{0xFF}, 4000), false},
		"empty":                   {nil, false},
		"a sync and nothing else": {frames(1, 20, 0xFF, 0xFB, 0x90, 0x00), false},
	} {
		p := filepath.Join(t.TempDir(), "x.mp3")
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := hasMPEGAudio(p); got != tc.want {
			t.Errorf("%s: hasMPEGAudio = %v, want %v", name, got, tc.want)
		}
	}
}

// An MP3 with no tag is read as a track nothing is known about; a file that is
// not audio, and one that is gone, stay errors.
func TestReadTrackMetaTaglessMP3(t *testing.T) {
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "01 Song.mp3"), filepath.Join(dir, "page.mp3")
	if err := os.WriteFile(good, frames(4, 417, 0xFF, 0xFB, 0x90, 0x00), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, bytes.Repeat([]byte("<html>"), 500), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ReadTrackMeta(good)
	if err != nil {
		t.Fatalf("tagless MP3: %v", err)
	}
	if m.Artist != "Unknown Artist" || m.Album != "Unknown Album" || m.Title != "01 Song" || m.MIMEType == "" {
		t.Fatalf("tagless MP3 = %+v", m)
	}
	if _, err := ReadTrackMeta(bad); err == nil {
		t.Error("a file that is not audio was read as a track")
	}
	if _, err := ReadTrackMeta(filepath.Join(dir, "gone.mp3")); !os.IsNotExist(err) {
		t.Errorf("a missing file: err = %v, want not-exist", err)
	}
}
