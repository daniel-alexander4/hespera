package video

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// turnedJPEG stores a 60x40 picture the way a camera held at EXIF orientation o
// does. Upright its corners are red, green (top), blue, white (bottom).
func turnedJPEG(t *testing.T, o int) string {
	t.Helper()
	const w, h = 60, 40
	size := image.Rect(0, 0, w, h)
	if o >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	img := image.NewRGBA(size)
	for y := range h {
		for x := range w {
			c := []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}}[x/(w/2)+2*(y/(h/2))]
			at := [][2]int{{x, y}, {x, y}, {w - 1 - x, y}, {w - 1 - x, h - 1 - y}, {x, h - 1 - y},
				{y, x}, {y, w - 1 - x}, {h - 1 - y, w - 1 - x}, {h - 1 - y, x}}[o]
			img.Set(at[0], at[1], c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	exif[len(exif)-7] = byte(o)
	p := filepath.Join(t.TempDir(), "turned.jpg")
	if err := os.WriteFile(p, append(append([]byte("\xff\xd8"), exif...), b.Bytes()[2:]...), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A turned picture comes out upright, whether or not this ffmpeg turns it too.
func TestTurnedPicturesComeOutUpright(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	ctx := context.Background()
	for o := 1; o <= 8; o++ {
		src := turnedJPEG(t, o)
		for name, make := range map[string]func(dst string) error{
			"PhotoThumb": func(dst string) error { return PhotoThumb(ctx, src, dst, 60, o, false) },
			"ArtCard":    func(dst string) error { return ArtCard(ctx, src, dst, 60, 60, o) },
		} {
			dst := filepath.Join(t.TempDir(), "a.webp")
			if err := make(dst); err != nil {
				t.Fatal(err)
			}
			raw, err := exec.Command("ffmpeg", "-v", "error", "-i", dst, "-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
			if err != nil || len(raw) != 60*40*3 {
				t.Fatalf("%s %d: %d bytes, %v", name, o, len(raw), err)
			}
			look := ""
			for _, p := range [][2]int{{15, 10}, {45, 10}, {15, 30}, {45, 30}} {
				i := (p[1]*60 + p[0]) * 3
				r, g, b := raw[i] > 128, raw[i+1] > 128, raw[i+2] > 128
				switch {
				case r && g && b:
					look += "white "
				case r && !g && !b:
					look += "red "
				case g && !r && !b:
					look += "green "
				case b && !r && !g:
					look += "blue "
				default:
					look += "? "
				}
			}
			// The size alone can't tell: 60 wide is also 40 high lying down.
			if look != "red green blue white " {
				t.Errorf("%s, orientation %d: %s", name, o, look)
			}
		}
	}
}
