package video

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// tone writes a second and a half of a sine whose peak is level dBFS.
func tone(t *testing.T, path string, hz int, level float64, more ...string) {
	t.Helper()
	expr := "aevalsrc=" + strconv.FormatFloat(math.Pow(10, level/20), 'f', 6, 64) + "*sin(2*PI*" + strconv.Itoa(hz) + "*t):s=48000:d=1.5"
	args := append([]string{"-v", "error", "-y", "-f", "lavfi", "-i", expr}, more...)
	if out, err := exec.Command("ffmpeg", append(args, path)...).CombinedOutput(); err != nil {
		t.Fatalf("make a tone: %v %s", err, out)
	}
}

var astats = regexp.MustCompile(`(Peak|RMS) level dB: (\S+)`)

// levels measures the sound from `from` seconds on, past the filters settling.
func levels(t *testing.T, path, filter string, from float64) (peak, rms float64) {
	t.Helper()
	if filter != "" {
		filter += ","
	}
	out, err := exec.Command("ffmpeg", "-hide_banner", "-nostats", "-i", path, "-vn", "-af",
		filter+"atrim=start="+strconv.FormatFloat(from, 'f', 2, 64)+",astats=measure_perchannel=none", "-f", "null", "-").CombinedOutput()
	m := astats.FindAllStringSubmatch(string(out), -1)
	if err != nil || len(m) < 2 {
		t.Fatalf("measure %s: %v %s", path, err, out)
	}
	peak, _ = strconv.ParseFloat(m[0][2], 64)
	rms, _ = strconv.ParseFloat(m[1][2], 64)
	return peak, rms
}

func TestParseEQ(t *testing.T) {
	if b, err := ParseEQ("4,3,1,-1,-2,0,2,3,12,-12"); err != nil || b != (EQBands{4, 3, 1, -1, -2, 0, 2, 3, 12, -12}) {
		t.Fatalf("%v %v", b, err)
	}
	for _, bad := range []string{"", "1,2", "0,0,0,0,0,0,0,0,0,13", "0,0,0,0,0,0,0,0,0,-13", "0,0,0,0,0,0,0,0,0,1:x", "0,0,0,0,0,0,0,0,0,0,0", "0, 0,0,0,0,0,0,0,0,0"} {
		if _, err := ParseEQ(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if !(EQBands{}).Flat() || (EQBands{9: 1}).Flat() {
		t.Error("Flat is wrong")
	}
}

// peaking is a browser's BiquadFilterNode "peaking" at hz, in dB (the Web Audio
// specification's formula), which player.js's equalizer is made of.
func peaking(hz, center, gain float64) float64 {
	const rate, q = 48000, 1.4
	w, a := 2*math.Pi*center/rate, math.Pow(10, gain/40)
	alpha := math.Sin(w) / (2 * q)
	p := 2 * math.Pi * hz / rate
	size := func(b0, b1, b2 float64) float64 {
		return math.Hypot(b0+b1*math.Cos(p)+b2*math.Cos(2*p), b1*math.Sin(p)+b2*math.Sin(2*p))
	}
	return 20 * math.Log10(size(1+alpha*a, -2*math.Cos(w), 1-alpha*a)/size(1+alpha/a, -2*math.Cos(w), 1-alpha/a))
}

// The copy sounds as the full app's equalizer does, at each band, gain included.
func TestEQMatchesTheBrowser(t *testing.T) {
	ffmpegAvailable(t)
	rock := EQBands{4, 3, 1, -1, -2, 0, 2, 3, 4, 4}
	dir := t.TempDir()
	for i, hz := range EQFreqs {
		src := filepath.Join(dir, strconv.Itoa(hz)+".wav")
		tone(t, src, hz, -20)
		want := -3.0
		for j, g := range rock {
			want += peaking(float64(hz), float64(EQFreqs[j]), float64(g))
		}
		path, err := EnsureEQ(context.Background(), dir, src, time.Unix(1, 0), int64(i), rock, -3)
		if err != nil {
			t.Fatal(err)
		}
		_, was := levels(t, src, "", 0.5)
		_, is := levels(t, path, "", 0.5)
		if got := is - was; math.Abs(got-want) > 0.3 {
			t.Errorf("%d Hz: %+.2f dB, a browser gives %+.2f", hz, got, want)
		}
	}
}

func TestEQHoldsPeaksAndOddFiles(t *testing.T) {
	ffmpegAvailable(t)
	dir := t.TempDir()
	all := EQBands{12, 12, 12, 12, 12, 12, 12, 12, 12, 12}
	loud := filepath.Join(dir, "loud.wav")
	tone(t, loud, 1000, -1)
	low := filepath.Join(dir, "low.wav")
	tone(t, low, 1000, -30, "-ar", "22050")
	mono := filepath.Join(dir, "mono.wav")
	tone(t, mono, 1000, -30, "-ac", "1")
	copied := func(src string, b EQBands) string {
		t.Helper()
		p, err := EnsureEQ(context.Background(), dir, src, time.Unix(1, 0), 1, b, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if peak, _ := levels(t, copied(loud, all), "", 0.5); peak > -0.5 {
		t.Errorf("a loud song peaks at %.2f dBFS", peak)
	}
	for _, src := range []string{low, mono} {
		rate, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=sample_rate", "-of", "csv=p=0", copied(src, EQBands{9: 12})).Output()
		if err != nil || strings.TrimSpace(string(rate)) != "48000" {
			t.Errorf("%s: a copy at %q Hz, %v", filepath.Base(src), rate, err)
		}
		_, was := levels(t, src, "", 0.5)
		if _, is := levels(t, copied(src, EQBands{9: 12}), "", 0.5); math.Abs(is-was) > 0.5 {
			t.Errorf("%s: a 1 kHz tone changed by %+.2f dB with only 16 kHz raised", filepath.Base(src), is-was)
		}
	}
}

func TestEQIsMadeOnceAndFailsCleanly(t *testing.T) {
	ffmpegAvailable(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.wav")
	tone(t, src, 1000, -20)
	one, two := EQBands{1}, EQBands{2}
	get := func(b EQBands, gain float64) string {
		t.Helper()
		p, err := EnsureEQ(context.Background(), dir, src, time.Unix(1, 0), 1, b, gain)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := get(one, 0)
	if err := os.WriteFile(p, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(get(one, 0)); string(b) != "kept" {
		t.Error("the copy was made again")
	}
	if get(two, 0) == p || get(one, -3) == p {
		t.Error("another setting or gain got the same copy")
	}

	// Asked for again while it is being made: the same run, not a second one.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	running := &eqBuild{ready: make(chan struct{}), err: errors.New("the one running")}
	close(running.ready)
	eqBuildsMu.Lock()
	eqBuilds[filepath.Dir(p)] = running
	eqBuildsMu.Unlock()
	if _, err := EnsureEQ(context.Background(), dir, src, time.Unix(1, 0), 1, one, 0); err != running.err {
		t.Errorf("a second run was started: %v", err)
	}
	eqBuildsMu.Lock()
	delete(eqBuilds, filepath.Dir(p))
	eqBuildsMu.Unlock()

	if _, err := EnsureEQ(context.Background(), dir, filepath.Join(dir, "none.wav"), time.Unix(1, 0), 1, one, 0); err == nil {
		t.Error("a missing file gave a copy")
	}
	b := &eqBuild{ready: make(chan struct{})}
	runEQBuild(b, filepath.Join(dir, "p"), filepath.Join(dir, "p", "song.mp3"), func(_ context.Context, tmp string) error {
		if err := os.WriteFile(tmp, []byte("half"), 0o644); err != nil {
			t.Error(err)
		}
		panic("boom")
	})
	if b.err == nil || !strings.Contains(b.err.Error(), "boom") {
		t.Errorf("a panic became %v", b.err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*", ".song*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// What Chrome puts out for media_player.js's boost, 1 kHz, measured 2026-12-31.
// Past -6 it goes over full scale and clips; here the limiter holds it.
func TestDialogueBoostMatchesTheBrowser(t *testing.T) {
	ffmpegAvailable(t)
	dir := t.TempDir()
	for level, want := range map[float64]float64{-60: 8.4, -40: 8.4, -24: 8.4, -12: 7.7} {
		src := filepath.Join(dir, strconv.Itoa(int(level))+".wav")
		tone(t, src, 1000, level, "-c:a", "pcm_f32le")
		_, was := levels(t, src, "", 0.5)
		if _, is := levels(t, src, dialogueBoostFilter, 0.5); math.Abs(is-was-want) > 0.5 {
			t.Errorf("%v dBFS: %+.2f dB, Chrome gives %+.1f", level, is-was, want)
		}
	}
	src := filepath.Join(dir, "loud.wav")
	tone(t, src, 1000, -1)
	if peak, _ := levels(t, src, dialogueBoostFilter, 0.5); peak > -0.5 {
		t.Errorf("loud sound peaks at %.2f dBFS", peak)
	}
}

// Both ways a segment is made, the first and the rest, and the join between them.
func TestBoostedSegments(t *testing.T) {
	ffmpegAvailable(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "e.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x64:r=5:d=12",
		"-f", "lavfi", "-i", "aevalsrc=0.03*sin(2*PI*1000*t):s=48000:d=12", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "pcm_s16le", src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, channels := range []int{2, 6} {
		if f := strings.Join(audioFilterArgs(channels, true), " "); !strings.Contains(f, dialogueBoostFilter) {
			t.Errorf("%d channels: no boost in %s", channels, f)
		}
	}
	for i := 0; i < 2; i++ {
		path := func(boost bool) string {
			p, err := EnsureSegment(context.Background(), dir, src, time.Unix(1, 0), 1, 720, i, 12, 1, 0, boost)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		if path(false) == path(true) {
			t.Fatal("boosted and plain segments share a file")
		}
		// The file is mono: against the file itself, since the plain segment is 3 dB down.
		_, was := levels(t, src, "", 0.1)
		if _, is := levels(t, path(true), "asetpts=PTS-STARTPTS", 0.1); math.Abs(is-was-8.4) > 0.5 {
			t.Errorf("segment %d: %+.2f dB", i, is-was)
		}
	}
}

// Every segment made before the boost existed keeps its name.
func TestPlainSegmentKeyUnchanged(t *testing.T) {
	setEncoderForTest(t, "software")
	if got := hlsKey("/m/e.mkv", time.Unix(0, 1), 2, 720, 1, false); got != "000a3ad621f323f4" {
		t.Errorf("key %s", got)
	}
	plain := VODPlaylist(6, "/m/e.mkv", time.Unix(0, 1), 2, 720, 1, false)
	if !strings.Contains(plain, "seg00000.ts?aud=1&v=000a3ad621f323f4\n") {
		t.Errorf("plain playlist changed:\n%s", plain)
	}
	if b := VODPlaylist(6, "/m/e.mkv", time.Unix(0, 1), 2, 720, 1, true); !strings.Contains(b, "seg00000.ts?aud=1&boost=1&v=") || strings.Contains(b, "000a3ad621f323f4") {
		t.Errorf("boosted playlist:\n%s", b)
	}
}
