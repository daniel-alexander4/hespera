package video

import (
	"bytes"
	"context"
	"image/png"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPhotoThumbWholeIPhonePicture runs the installed ffmpeg on two files
// built like iPhone portrait shots, both with a quarter turn clockwise: the
// thumbnail is the whole picture, upright, not one tile.
func TestPhotoThumbWholeIPhonePicture(t *testing.T) {
	present, version, _ := FFmpegInfo(context.Background())
	if !present || TooOldForHEIC(version) {
		t.Skip("needs ffmpeg 7 or newer")
	}
	for _, c := range []struct {
		file    string
		w, h    int
		corners []string // top left, top right, bottom left, bottom right
	}{
		// Four 64x64 tiles (red, lime / blue, yellow) cropped to 120x100.
		{"iphone_grid.heic", 400, 480, []string{"blue", "red", "yellow", "lime"}},
		// One 128x64 picture, red left of blue.
		{"iphone_plain.heic", 240, 480, []string{"red", "red", "blue", "blue"}},
	} {
		dst := filepath.Join(t.TempDir(), "t.webp")
		if err := PhotoThumb(context.Background(), filepath.Join("testdata", c.file), dst, 480, 0, false); err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		raw, err := exec.Command("ffmpeg", "-v", "error", "-i", dst, "-f", "image2pipe", "-c:v", "png", "-").Output()
		if err != nil {
			t.Fatalf("%s: decode thumb: %v", c.file, err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != c.w || b.Dy() != c.h {
			t.Fatalf("%s: thumb is %dx%d, want %dx%d (the whole picture, upright)", c.file, b.Dx(), b.Dy(), c.w, c.h)
		}
		at := func(x, y int) string {
			r, g, b, _ := img.At(x, y).RGBA()
			key := ""
			for _, v := range []uint32{r, g, b} {
				if v > 0x8000 {
					key += "1"
				} else {
					key += "0"
				}
			}
			return map[string]string{"100": "red", "010": "lime", "001": "blue", "110": "yellow"}[key]
		}
		got := []string{at(60, 60), at(c.w-60, 60), at(60, c.h-60), at(c.w-60, c.h-60)}
		if !slices.Equal(got, c.corners) {
			t.Fatalf("%s: corners = %v, want %v", c.file, got, c.corners)
		}
	}
}

// The picture is the grid or stream marked default: an iPhone file also
// carries a gain-map grid and a thumbnail stream.
func TestParseHEIFLayout(t *testing.T) {
	const other = `{"type":"Tile Grid","disposition":{"default":0},"components":[{"width":9,"height":9,"subcomponents":[{"stream_index":7}]}]}`
	l, err := parseHEIFLayout([]byte(`{"stream_groups":[` + other + `,
{"type":"Tile Grid","disposition":{"default":1},"components":[{"width":120,"height":100,"horizontal_offset":2,"vertical_offset":3,
"subcomponents":[{"stream_index":1,"tile_horizontal_offset":0},{"stream_index":2,"tile_horizontal_offset":64}]}]}],
"streams":[{"index":0,"codec_type":"video","disposition":{"default":0}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := l.filterGraph([]string{"vflip"}), "[0:1][0:2]xstack=inputs=2:layout=0_0|64_0,crop=120:100:2:3,vflip[out]"; got != want {
		t.Errorf("grid graph = %s, want %s", got, want)
	}
	l, err = parseHEIFLayout([]byte(`{"stream_groups":[` + other + `],"streams":[
{"index":0,"codec_type":"video","disposition":{"default":0}},{"index":8,"codec_type":"video","disposition":{"default":1}}]}`))
	if err != nil || l.Grid != nil || l.Stream != 8 {
		t.Errorf("plain picture = %+v, %v; want stream 8", l, err)
	}
	if _, err := parseHEIFLayout([]byte(`{"streams":[]}`)); err == nil {
		t.Error("a file with no main picture gave no error")
	}
}

func heifMeta(assoc []byte, wide bool, props ...[2]string) []byte {
	box := func(kind string, d []byte) []byte {
		n := len(d) + 8
		return append([]byte{0, 0, byte(n >> 8), byte(n), kind[0], kind[1], kind[2], kind[3]}, d...)
	}
	var ipco []byte
	for _, p := range props {
		ipco = append(ipco, box(p[0], []byte(p[1]))...)
	}
	// Item 9 is somebody else's; item 5 is the primary one.
	ipma := []byte{0, 0, 0, 0, 0, 0, 0, 2, 0, 9, 1, 1, 0, 5}
	n := byte(len(assoc))
	if wide {
		ipma[3] = 1
		ipma = []byte{0, 0, 0, 1, 0, 0, 0, 2, 0, 9, 1, 0, 1, 0, 5}
		n /= 2
	}
	ipma = append(append(ipma, n), assoc...)
	meta := append([]byte{0, 0, 0, 0}, box("pitm", []byte{0, 0, 0, 0, 0, 5})...)
	return append(meta, box("iprp", append(box("ipco", ipco), box("ipma", ipma)...))...)
}

func TestParseHEIFTransforms(t *testing.T) {
	irot := func(n byte) [2]string { return [2]string{"irot", string([]byte{n})} }
	imir := func(n byte) [2]string { return [2]string{"imir", string([]byte{n})} }
	for _, c := range []struct {
		name string
		meta []byte
		want string
	}{
		{"none", heifMeta([]byte{1}, false, irot(0)), ""},
		{"quarter turn anticlockwise", heifMeta([]byte{0x81}, false, irot(1)), "transpose=2"},
		{"half turn", heifMeta([]byte{1}, false, irot(2)), "hflip,vflip"},
		{"quarter turn clockwise", heifMeta([]byte{1}, false, irot(3)), "transpose=1"},
		{"mirrors", heifMeta([]byte{1, 2}, false, imir(0), imir(1)), "vflip,hflip"},
		{"file order kept", heifMeta([]byte{2, 1}, false, irot(1), imir(1)), "hflip,transpose=2"},
		{"another item's turn", heifMeta([]byte{2}, false, irot(1), irot(0)), ""},
		{"wide indices", heifMeta([]byte{0x80, 2}, true, irot(1), irot(3)), "transpose=1"},
		{"index past the list", heifMeta([]byte{7}, false, irot(1)), ""},
	} {
		if got := strings.Join(parseHEIFTransforms(c.meta), ","); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// A cut-off file is read as far as it goes and never panics.
	whole := heifMeta([]byte{0x80, 2}, true, irot(1), irot(3))
	for i := range whole {
		parseHEIFTransforms(whole[:i])
	}
	for _, ipma := range [][]byte{
		{0, 0, 0, 0, 0, 0, 0, 1, 0, 5, 3, 1},       // three indices, one there
		{0, 0, 0, 1, 0, 0, 0, 1, 0, 5, 2, 0, 1, 0}, // wide, half of the second
		{0, 0, 0, 0, 0, 0, 0, 1, 0, 5},             // no count
	} {
		if got := heifItemProperties(ipma, 5); got != nil {
			t.Errorf("cut-off ipma gave %v", got)
		}
	}
}

func TestTooOldForHEIC(t *testing.T) {
	for v, want := range map[string]bool{"6.1.1-3ubuntu5": true, "4.4.2": true, "7.0": false, "n7.1": false, "8.0": false, "N-109421-g1": false, "": false} {
		if TooOldForHEIC(v) != want {
			t.Errorf("TooOldForHEIC(%q) = %v", v, !want)
		}
	}
	if got := PlainVersion("6.1.1-3ubuntu5"); got != "6.1.1" {
		t.Errorf("PlainVersion = %q", got)
	}
}
