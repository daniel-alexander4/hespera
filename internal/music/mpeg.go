package music

import (
	"bytes"
	"io"
	"os"
)

// mpegProbeWindow is how far past any leading tag hasMPEGAudio looks for the
// first frame: room for the junk some rippers leave in front of the audio.
const mpegProbeWindow = 128 << 10

// hasMPEGAudio reports whether the file holds MPEG layer II or III audio: three
// frames in a row, each starting exactly where the one before it ends and
// agreeing on version, layer and sample rate. One sync pattern turns up by
// chance in any binary file; a chain of them does not.
func hasMPEGAudio(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hdr := make([]byte, 10)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return false
	}
	var start int64
	if string(hdr[:3]) == "ID3" {
		start = 10 + int64(synchsafeToInt(hdr[6:10]))
	}
	buf, err := io.ReadAll(io.NewSectionReader(f, start, mpegProbeWindow))
	if err != nil {
		return false
	}
	for i := 0; i+4 <= len(buf); i++ {
		j := bytes.IndexByte(buf[i:], 0xFF)
		if j < 0 {
			return false
		}
		i += j
		if mpegFrameChain(buf[i:], 3) {
			return true
		}
	}
	return false
}

// mpegFrameChain reports whether b starts with n consecutive matching frames.
func mpegFrameChain(b []byte, n int) bool {
	var kind [2]byte
	for k := 0; k < n; k++ {
		size := mpegFrameSize(b)
		if size == 0 {
			return false
		}
		// Version + layer, and the sample-rate bits.
		this := [2]byte{b[1] & 0x1E, b[2] & 0x0C}
		if k == 0 {
			kind = this
		} else if this != kind {
			return false
		}
		if k < n-1 {
			if size > len(b) {
				return false
			}
			b = b[size:]
		}
	}
	return true
}

var (
	mpegRatesV1L2 = [15]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384}
	mpegRatesV1L3 = [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	mpegRatesV2   = [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
	mpegHz        = [3]int{44100, 48000, 32000}
)

// mpegFrameSize is the byte length of the MPEG audio frame b starts with, 0
// when b does not start with a layer II or III frame header.
func mpegFrameSize(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return 0
	}
	version, layer := b[1]>>3&3, b[1]>>1&3 // version 3=1, 2=2, 0=2.5; layer 2=II, 1=III
	rate, hz := int(b[2]>>4), int(b[2]>>2&3)
	if version == 1 || (layer != 1 && layer != 2) || rate == 0 || rate == 15 || hz == 3 {
		return 0
	}
	sampleRate, table, perKbit := mpegHz[hz], &mpegRatesV2, 144000
	switch {
	case version == 3 && layer == 2:
		table = &mpegRatesV1L2
	case version == 3:
		table = &mpegRatesV1L3
	default:
		sampleRate /= 2
		if version == 0 {
			sampleRate /= 2
		}
		if layer == 1 {
			perKbit = 72000 // layer III halves its frame below MPEG-1
		}
	}
	return perKbit*table[rate]/sampleRate + int(b[2]>>1&1)
}
