package video

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// iPhone pictures. An iPhone HEIC holds its picture as a grid of tiles (45 of
// 640x896 for a 24-megapixel shot), each its own video stream. ffmpeg 7 lists
// the grid as a stream group but still decodes one stream, so a plain
// "-map 0:V:0" gives the top-left tile and exits 0. The tiles are put together
// here (xstack), cropped to the picture. The turn a portrait shot needs is
// read from the file itself: ffmpeg 7.1 neither applies nor reports it.
// ffmpeg before 7 opens no HEIC at all ("moov atom not found").

func isHEIF(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".heic", ".heif":
		return true
	default:
		return false
	}
}

type heifTile struct {
	Stream int `json:"stream_index"`
	X      int `json:"tile_horizontal_offset"`
	Y      int `json:"tile_vertical_offset"`
}

type heifGrid struct {
	XOff   int        `json:"horizontal_offset"`
	YOff   int        `json:"vertical_offset"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	Tiles  []heifTile `json:"subcomponents"`
}

// heifLayout is where a HEIC's main picture is: in a grid of tiles, or in one
// stream (Grid nil).
type heifLayout struct {
	Grid   *heifGrid
	Stream int
}

// parseHEIFLayout reads `ffprobe -show_stream_groups -show_streams`. A file
// also carries grids and streams that are not the picture (a thumbnail, the
// HDR gain map, portrait-mode masks); the picture is the one marked default.
func parseHEIFLayout(out []byte) (heifLayout, error) {
	type disposition struct {
		Default int `json:"default"`
	}
	var doc struct {
		Groups []struct {
			Type        string      `json:"type"`
			Disposition disposition `json:"disposition"`
			Components  []heifGrid  `json:"components"`
		} `json:"stream_groups"`
		Streams []struct {
			Index       int         `json:"index"`
			CodecType   string      `json:"codec_type"`
			Disposition disposition `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return heifLayout{}, fmt.Errorf("parse heif layout: %w", err)
	}
	for _, g := range doc.Groups {
		if g.Type != "Tile Grid" || g.Disposition.Default == 0 || len(g.Components) == 0 {
			continue
		}
		c := g.Components[0]
		if len(c.Tiles) == 0 || c.Width <= 0 || c.Height <= 0 {
			return heifLayout{}, errors.New("heif grid without tiles or size")
		}
		return heifLayout{Grid: &c}, nil
	}
	for _, s := range doc.Streams {
		if s.CodecType == "video" && s.Disposition.Default != 0 {
			return heifLayout{Stream: s.Index}, nil
		}
	}
	return heifLayout{}, errors.New("heif main picture not found")
}

// filterGraph is the -filter_complex that yields the main picture through
// post, labelled [out].
func (l heifLayout) filterGraph(post []string) string {
	if l.Grid == nil {
		return fmt.Sprintf("[0:%d]%s[out]", l.Stream, strings.Join(post, ","))
	}
	g := l.Grid
	var in strings.Builder
	at := make([]string, 0, len(g.Tiles))
	for _, t := range g.Tiles {
		fmt.Fprintf(&in, "[0:%d]", t.Stream)
		at = append(at, fmt.Sprintf("%d_%d", t.X, t.Y))
	}
	var chain []string
	if len(g.Tiles) > 1 { // xstack takes two inputs or more
		chain = append(chain, fmt.Sprintf("xstack=inputs=%d:layout=%s", len(g.Tiles), strings.Join(at, "|")))
	}
	chain = append(chain, fmt.Sprintf("crop=%d:%d:%d:%d", g.Width, g.Height, g.XOff, g.YOff))
	return in.String() + strings.Join(append(chain, post...), ",") + "[out]"
}

// heifThumbOnce is photoThumbOnce for a HEIC still. The caller holds the
// ffmpeg slot; the probe runs inside it.
func heifThumbOnce(ctx context.Context, src, dst string, maxDim int) error {
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-show_stream_groups", "-show_streams", "-of", "json", src)
	out, err := probe.Output()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ee *exec.ExitError
		detail := ""
		if errors.As(err, &ee) {
			detail = tail(string(ee.Stderr), 300)
		}
		return fmt.Errorf("ffprobe heif: %w: %s", err, detail)
	}
	layout, err := parseHEIFLayout(out)
	if err != nil {
		return err
	}
	turn, err := heifTransforms(src)
	if err != nil {
		return err
	}
	// -noautorotate: the turn is applied here, so an ffmpeg that learns to
	// apply it must not turn the picture twice.
	return runThumb(ctx, dst,
		[]string{"-noautorotate", "-i", src,
			"-filter_complex", layout.filterGraph(append(turn, thumbScale(maxDim))), "-map", "[out]"})
}

// heifMetaMax caps the meta box read into memory (an iPhone's is ~5 KB).
const heifMetaMax = 16 << 20

// heifTransforms returns the filters that upright a HEIC's main picture: its
// irot (quarter turns anticlockwise) and imir (mirror) properties, in the
// file's own order. HEIF readers use these and ignore EXIF orientation.
func heifTransforms(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var off int64
	for {
		var hdr [16]byte
		if _, err := f.ReadAt(hdr[:8], off); err != nil {
			return nil, fmt.Errorf("heif meta box: %w", err)
		}
		size, head := int64(binary.BigEndian.Uint32(hdr[:4])), int64(8)
		if size == 1 {
			if _, err := f.ReadAt(hdr[8:], off+8); err != nil {
				return nil, fmt.Errorf("heif meta box: %w", err)
			}
			size, head = int64(binary.BigEndian.Uint64(hdr[8:])), 16
		}
		if size < head { // 0 = to the end of the file; nothing follows it
			return nil, errors.New("heif meta box not found")
		}
		if string(hdr[4:8]) == "meta" {
			if size-head > heifMetaMax {
				return nil, errors.New("heif meta box too large")
			}
			b := make([]byte, size-head)
			if _, err := io.ReadFull(io.NewSectionReader(f, off+head, size-head), b); err != nil {
				return nil, fmt.Errorf("heif meta box: %w", err)
			}
			return parseHEIFTransforms(b), nil
		}
		off += size
	}
}

type bmffBox struct {
	kind string
	data []byte
}

// bmffBoxes splits b into its boxes, stopping at the first malformed one.
func bmffBoxes(b []byte) []bmffBox {
	var out []bmffBox
	for len(b) >= 8 {
		size := uint64(binary.BigEndian.Uint32(b))
		if size == 0 {
			size = uint64(len(b))
		}
		if size < 8 || size > uint64(len(b)) {
			break
		}
		out = append(out, bmffBox{string(b[4:8]), b[8:size]})
		b = b[size:]
	}
	return out
}

func bmffFind(boxes []bmffBox, kind string) []byte {
	for _, b := range boxes {
		if b.kind == kind {
			return b.data
		}
	}
	return nil
}

func parseHEIFTransforms(meta []byte) []string {
	if len(meta) < 4 {
		return nil
	}
	boxes := bmffBoxes(meta[4:])
	pitm := bmffFind(boxes, "pitm")
	var primary uint32
	switch {
	case len(pitm) >= 6 && pitm[0] == 0:
		primary = uint32(binary.BigEndian.Uint16(pitm[4:]))
	case len(pitm) >= 8:
		primary = binary.BigEndian.Uint32(pitm[4:])
	default:
		return nil
	}
	iprp := bmffBoxes(bmffFind(boxes, "iprp"))
	props := bmffBoxes(bmffFind(iprp, "ipco"))
	var out []string
	for _, n := range heifItemProperties(bmffFind(iprp, "ipma"), primary) {
		if n < 1 || n > len(props) || len(props[n-1].data) < 1 {
			continue
		}
		v := props[n-1].data[0]
		switch props[n-1].kind {
		case "irot":
			out = append(out, [][]string{nil, {"transpose=2"}, {"hflip", "vflip"}, {"transpose=1"}}[v&3]...)
		case "imir":
			out = append(out, []string{"vflip", "hflip"}[v&1])
		}
	}
	return out
}

// heifItemProperties returns item's 1-based property indices from an ipma box.
func heifItemProperties(ipma []byte, item uint32) []int {
	if len(ipma) < 8 {
		return nil
	}
	wideID, wideIndex := ipma[0] >= 1, ipma[3]&1 == 1
	count, b := binary.BigEndian.Uint32(ipma[4:]), ipma[8:]
	for ; count > 0; count-- {
		idLen := 2
		if wideID {
			idLen = 4
		}
		if len(b) < idLen+1 {
			return nil
		}
		id := uint32(binary.BigEndian.Uint16(b))
		if wideID {
			id = binary.BigEndian.Uint32(b)
		}
		n, w := int(b[idLen]), 1
		if wideIndex {
			w = 2
		}
		b = b[idLen+1:]
		if len(b) < n*w {
			return nil
		}
		if id == item {
			out := make([]int, 0, n)
			for i := 0; i < n; i++ { // the top bit is the "essential" mark
				if wideIndex {
					out = append(out, int(binary.BigEndian.Uint16(b[i*2:])&0x7fff))
				} else {
					out = append(out, int(b[i]&0x7f))
				}
			}
			return out
		}
		b = b[n*w:]
	}
	return nil
}
