package video

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sound the server makes for a player that can't change sound itself: a Roku app
// can only mute and pick a track. A browser does both of these on its own
// (media_player.js, player.js), and these must sound the same.

// soundLimiter holds peaks at -1 dBFS. A browser clips there instead.
const soundLimiter = "alimiter=limit=0.891:attack=5:release=50:level=disabled"

// dialogueBoostFilter is media_player.js's boost: its DynamicsCompressorNode and
// the gain after it. Fitted to what Chrome puts out, not copied by name: Chrome
// adds its own makeup gain, and acompressor at the same settings came out up to
// 8 dB quieter on loud sound. Measured with a 1 kHz tone at nine levels from -60
// to -3 dBFS: within 0.21 dB of Chrome before the limiter.
const dialogueBoostFilter = "acompressor=threshold=-12dB:ratio=1.4:knee=8:attack=3:release=250:detection=peak:makeup=8.4dB," + soundLimiter

// EQFreqs are the equalizer's bands in Hz, as player.js's EQ_FREQS.
var EQFreqs = [10]int{32, 64, 125, 250, 500, 1000, 2000, 4000, 8000, 16000}

// EQLimitDB is as far as a band goes either way.
const EQLimitDB = 12

// EQBands is an equalizer setting: whole dB for each of EQFreqs.
type EQBands [10]int

// ParseEQ reads "4,3,1,-1,-2,0,2,3,4,4".
func ParseEQ(text string) (EQBands, error) {
	var b EQBands
	parts := strings.Split(text, ",")
	if len(parts) != len(b) {
		return b, fmt.Errorf("equalizer needs %d bands, got %d", len(b), len(parts))
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < -EQLimitDB || n > EQLimitDB {
			return b, fmt.Errorf("equalizer band %d: %q", i+1, p)
		}
		b[i] = n
	}
	return b, nil
}

// Flat reports a setting that changes nothing.
func (b EQBands) Flat() bool { return b == EQBands{} }

// eqFilter is player.js's graph: the bands, then the song's leveling gain.
// Every copy is 48 kHz: the rate a browser works at, whatever the file's own, and
// one every player takes. (Not as a list of rates in aformat: that fails next to
// alimiter, ffmpeg 7.1.) Mono stays mono, since ffmpeg makes it 3 dB quieter when
// it spreads it over two channels.
func eqFilter(bands EQBands, gainDB float64) string {
	chain := []string{"aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo|mono"}
	for i, g := range bands {
		if g != 0 {
			chain = append(chain, fmt.Sprintf("equalizer=f=%d:t=q:w=1.4:g=%d", EQFreqs[i], g))
		}
	}
	if gainDB != 0 {
		chain = append(chain, fmt.Sprintf("volume=%.2fdB", gainDB))
	}
	return strings.Join(append(chain, soundLimiter), ",")
}

func eqArgs(src, out string, bands EQBands, gainDB float64) []string {
	return []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-i", src,
		"-map", "0:a:0", "-map_metadata", "-1", "-af", eqFilter(bands, gainDB),
		"-c:a", "libmp3lame", "-b:a", "320k", "-f", "mp3", out}
}

// eqBuildTimeout is long enough for a recording of many hours.
const eqBuildTimeout = 15 * time.Minute

type eqBuild struct {
	ready chan struct{}
	err   error
}

var (
	eqBuildsMu sync.Mutex
	eqBuilds   = map[string]*eqBuild{}
)

// EnsureEQ returns a copy of the song at src with the equalizer and its leveling
// gain in it, made once and kept under cacheRoot, a folder each (PruneCache
// removes by folder). It is one continuous run, never pieces, which could click
// where they join. Whoever asks for the same copy meanwhile waits for the same
// run, and it goes on when they stop waiting.
func EnsureEQ(ctx context.Context, cacheRoot, src string, modTime time.Time, size int64, bands EQBands, gainDB float64) (string, error) {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%s", src, modTime.UnixNano(), size, eqFilter(bands, gainDB))))
	dir := filepath.Join(cacheRoot, hex.EncodeToString(sum[:12]))
	path := filepath.Join(dir, "song.mp3")
	made := func() bool {
		fi, err := os.Stat(path)
		return err == nil && fi.Size() > 0
	}
	if made() {
		touch(dir)
		return path, nil
	}
	eqBuildsMu.Lock()
	b := eqBuilds[dir]
	if b == nil {
		// It may have been finished between the look above and the lock.
		if made() {
			eqBuildsMu.Unlock()
			return path, nil
		}
		b = &eqBuild{ready: make(chan struct{})}
		eqBuilds[dir] = b
		go runEQBuild(b, dir, path, func(ctx context.Context, tmp string) error {
			out, err := exec.CommandContext(ctx, "ffmpeg", eqArgs(src, tmp, bands, gainDB)...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("equalizer copy: %w: %s", err, tail(string(out), 300))
			}
			return nil
		})
	}
	eqBuildsMu.Unlock()
	select {
	case <-b.ready:
		return path, b.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// runEQBuild runs outside any request, so a panic here would take the server
// down: it becomes a failed build.
func runEQBuild(b *eqBuild, dir, path string, encode func(context.Context, string) error) {
	tmp := filepath.Join(dir, ".song.mp3.tmp")
	defer func() {
		if r := recover(); r != nil {
			slog.Error("equalizer copy panicked", "panic", r, "stack", string(debug.Stack()))
			b.err = fmt.Errorf("equalizer copy panicked: %v", r)
		}
		if b.err != nil {
			_ = os.Remove(tmp)
		}
		eqBuildsMu.Lock()
		delete(eqBuilds, dir)
		eqBuildsMu.Unlock()
		close(b.ready)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), eqBuildTimeout)
	defer cancel()
	// Waits its turn, like a segment: failing after 2 s would fail it exactly
	// when the server is busy.
	release, err := acquireOn(ctx, ffmpegSem, false)
	if err != nil {
		b.err = err
		return
	}
	defer release()
	if b.err = os.MkdirAll(dir, 0o755); b.err != nil {
		return
	}
	if b.err = encode(ctx, tmp); b.err != nil {
		return
	}
	b.err = os.Rename(tmp, path)
}
