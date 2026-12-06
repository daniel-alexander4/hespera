package safego

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// lineWriter collects slog output and signals each write.
type lineWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	wrote chan struct{}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	select {
	case w.wrote <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func captureLog(t *testing.T) *lineWriter {
	t.Helper()
	w := &lineWriter{wrote: make(chan struct{}, 1)}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return w
}

// A panic on a Go goroutine is recovered (the test binary survives it) and
// logged with its name, value and stack.
func TestGoRecoversAndLogsPanic(t *testing.T) {
	w := captureLog(t)
	ran := make(chan struct{})
	Go("podcast refresh", func() {
		defer close(ran) // fn's own defers still run
		panic("bad feed")
	})
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("fn never ran")
	}
	select {
	case <-w.wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("panic was not logged")
	}
	out := w.String()
	for _, want := range []string{"goroutine panicked", "podcast refresh", "bad feed", "safego_test.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q:\n%s", want, out)
		}
	}
}

// Run reports whether fn completed, so a caller can turn a panic into an error.
func TestRunReportsPanic(t *testing.T) {
	captureLog(t)
	if !Run("fine", func() {}) {
		t.Fatal("Run reported a panic for a fn that returned normally")
	}
	if Run("boom", func() { panic("x") }) {
		t.Fatal("Run reported success for a fn that panicked")
	}
}
