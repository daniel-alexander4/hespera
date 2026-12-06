package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeLayerTools writes stand-ins for play (the mixer), sox (the stages) and
// ffmpeg (a layer's generator) into a temp dir and puts ONLY that dir on PATH,
// so runNoiseLayers can be driven end to end without a sound card. Nothing here
// opens an audio device: the "mixer" is a shell script that exits or sleeps.
func fakeLayerTools(t *testing.T, mixerBody, genBody string) noisePlayer {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	play := write("play", mixerBody)
	sox := write("sox", "exec /bin/cat >/dev/null")
	write("ffmpeg", genBody)
	t.Setenv("PATH", dir)
	return noisePlayer{path: play, sox: sox}
}

func layeredFFmpegPreset(t *testing.T) noisePreset {
	t.Helper()
	p, err := noisePreset{Name: "t", Type: "brown", Layers: []noiseLayer{{Type: "blue"}}}.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if !p.layered() || !p.layersNeedFFmpeg() {
		t.Fatalf("fixture is not a layered ffmpeg preset: %+v", p)
	}
	return p
}

// TestNoiseLayersTeardownIsNotAnEarlyExit: when the mixer ends, killAll kills
// the generators — that is OUR teardown, not a layer dying, and must not be
// reported as "exited early". Before the fix the generator's own goroutine saw
// the kill with ctx still live and warned on every mixer exit; killAll also
// called Wait on a Cmd that goroutine was already waiting on (a data race on
// ProcessState — run under -race).
func TestNoiseLayersTeardownIsNotAnEarlyExit(t *testing.T) {
	pl := fakeLayerTools(t, "exit 0", "exec /bin/sleep 30")
	p := layeredFFmpegPreset(t)

	start := time.Now()
	out := captureStderr(t, func() {
		if err := runNoiseLayers(context.Background(), pl, p, "", nil); err != nil {
			t.Errorf("runNoiseLayers: %v", err)
		}
	})
	if strings.Contains(out, "exited early") {
		t.Fatalf("a generator killed by our own teardown was reported as exiting early:\n%s", out)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("teardown took %v — the generator was not killed and reaped", d)
	}
}

// TestNoiseLayersGeneratorEarlyExitStillWarns is the stimulus for the test
// above: a generator that genuinely dies while the mixer plays on must still be
// reported, or the suppression could simply have deleted the warning.
func TestNoiseLayersGeneratorEarlyExitStillWarns(t *testing.T) {
	pl := fakeLayerTools(t, "exec /bin/sleep 1", "exit 0")
	p := layeredFFmpegPreset(t)

	out := captureStderr(t, func() {
		if err := runNoiseLayers(context.Background(), pl, p, "", nil); err != nil {
			t.Errorf("runNoiseLayers: %v", err)
		}
	})
	if !strings.Contains(out, "exited early") {
		t.Fatalf("a generator that died on its own was not reported; stderr:\n%s", out)
	}
}
