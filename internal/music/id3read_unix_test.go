//go:build unix

package music

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestMP3FallbackStopsAtTagEnd: the MP3 fallback must stop reading at the end
// of the ID3v2 tag. The "file" is a FIFO whose writer sends the tag and then
// holds the pipe open, so a whole-file read (the old os.ReadFile) never sees
// EOF and never returns.
func TestMP3FallbackStopsAtTagEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.mp3")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	tag := id3Tag(3, v23Text("TIT2", "Song"))
	release := make(chan struct{})
	defer close(release)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = w.Write(tag)
		<-release // hold the pipe open: more "audio" could still follow
		w.Close()
	}()

	type result struct {
		meta TrackMeta
		err  error
	}
	done := make(chan result, 1)
	go func() {
		m, err := readTrackMetaMP3Fallback(path)
		done <- result{m, err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.meta.Title != "Song" {
			t.Fatalf("fallback = %+v err=%v, want Title=Song", r.meta, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fallback kept reading past the ID3v2 tag (whole-file read)")
	}
}
