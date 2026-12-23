package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// countingUpstream is a fake Hespera that refuses everything with a 500 and
// counts what reached it. Refusing means no queue can ever be built from it, so
// even a regressed serveControl cannot start playback in these tests.
func countingUpstream(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(up.Close)
	return up, &n
}

// isolateConfig keeps serveControl off the developer's real config: the
// passphrase through its seam, the noise config (and so any schedule) through
// every variable os.UserConfigDir reads on the three platforms.
func isolateConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("AppData", dir)
	return isolate(t)
}

// TestBusyPortTouchesNothing is pending #128: a second copy on a taken port
// must fail before it talks to the server, runs its verb, reconciles noise or
// writes a passphrase. It used to do all four, then fail to bind, every 5 s.
func TestBusyPortTouchesNothing(t *testing.T) {
	pp := isolateConfig(t)
	up, hits := countingUpstream(t)

	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = serveControl(ctx, newClient(up.URL), hold.Addr().String(), []string{"popular"}, false)
	if err == nil {
		t.Fatal("serveControl on a taken port returned nil")
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("want an address-in-use error, got %v", err)
	}
	if !strings.Contains(err.Error(), "another hesplay") {
		t.Fatalf("the error does not say what probably holds the port: %v", err)
	}
	if got := exitCodeFor(err); got != exitPortBusy {
		t.Fatalf("exitCodeFor(busy port) = %d, want %d", got, exitPortBusy)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("a copy that lost the port made %d request(s) to the server", n)
	}
	if _, err := os.Stat(pp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a copy that lost the port wrote a passphrase file (stat: %v)", err)
	}
}

// TestFreePortServes is the paired positive: with the port free the same call
// reaches the server, answers the phone, and returns nil when its context ends.
// Without it, a serveControl that refused every address would pass the test
// above.
func TestFreePortServes(t *testing.T) {
	if _, e1 := exec.LookPath("mpv"); e1 != nil {
		if _, e2 := exec.LookPath("ffplay"); e2 != nil {
			t.Skip("no mpv or ffplay: serveControl needs an engine to start")
		}
	}
	isolateConfig(t)
	up, hits := countingUpstream(t)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveControl(ctx, newClient(up.URL), addr, nil, false) }()

	var status int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/index.html")
		if err == nil {
			status = resp.StatusCode
			resp.Body.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != http.StatusOK {
		t.Fatalf("the remote did not answer GET /index.html (status %d)", status)
	}
	if hits.Load() < 1 {
		t.Fatal("with the port free, serveControl never reached the server")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveControl after cancel = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveControl did not return after its context ended")
	}
}

// TestExitCodeFor pins the busy-port exit status and the unit that names it:
// the two live in different files, and if they drift systemd goes back to
// retrying a taken port forever.
func TestExitCodeFor(t *testing.T) {
	busy := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	if got := exitCodeFor(busy); got != exitPortBusy {
		t.Fatalf("exitCodeFor(EADDRINUSE) = %d, want %d", got, exitPortBusy)
	}
	other := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EACCES)}
	if got := exitCodeFor(other); got != 1 {
		t.Fatalf("exitCodeFor(EACCES) = %d, want 1", got)
	}
	if got := exitCodeFor(errors.New("no engine")); got != 1 {
		t.Fatalf("exitCodeFor(plain error) = %d, want 1", got)
	}

	unit, err := os.ReadFile("../../build/hesplay@.service")
	if err != nil {
		t.Fatal(err)
	}
	want := "RestartPreventExitStatus=" + strconv.Itoa(exitPortBusy)
	found := false
	for _, line := range strings.Split(string(unit), "\n") {
		if strings.TrimSpace(line) == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("build/hesplay@.service has no %q line", want)
	}
}
