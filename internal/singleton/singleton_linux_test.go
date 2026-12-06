//go:build linux

package singleton

import (
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// cleanDeleted must strip the kernel's " (deleted)" marker (the bug: an old
// instance whose binary was replaced has /proc/<pid>/exe = "<path> (deleted)",
// which the previous EvalSymlinks match errored on and skipped) while leaving a
// live path untouched, so both compare equal by install path.
func TestCleanDeleted(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"/usr/bin/hespera (deleted)", "/usr/bin/hespera"}, // replaced binary
		{"/usr/bin/hespera", "/usr/bin/hespera"},           // live binary, unchanged
		{"/tmp/build/hespera (deleted)", "/tmp/build/hespera"},
		{"", ""},
		{"/path/with (deleted) inside/hespera", "/path/with (deleted) inside/hespera"}, // only a trailing marker is stripped
	} {
		if got := cleanDeleted(c.in); got != c.want {
			t.Errorf("cleanDeleted(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A live binary and the same binary after replacement must resolve to the same
// install path, so a relaunch's ReplaceOthers matches and signals the orphan.
func TestCleanDeletedMatchesAcrossReplace(t *testing.T) {
	live := cleanDeleted("/usr/bin/hespera")
	replaced := cleanDeleted("/usr/bin/hespera (deleted)")
	if live != replaced {
		t.Fatalf("live %q and replaced %q must match by install path", live, replaced)
	}
}

// fakeProc is a process table for replaceTargets: pid → exe and environ (nil
// environ = unreadable).
func fakeProc(self string, procs map[string]struct {
	exe string
	env []string
}) procSource {
	return procSource{
		pids: func() []string {
			out := []string{"self", "net", "1x"} // non-numeric entries are skipped
			for p := range procs {
				out = append(out, p)
			}
			return out
		},
		exe: func(pid string) string {
			if pid == "self" {
				return self
			}
			return procs[pid].exe
		},
		environ: func(pid string) ([]byte, error) {
			if procs[pid].env == nil {
				return nil, os.ErrPermission
			}
			return []byte(strings.Join(procs[pid].env, "\x00") + "\x00"), nil
		},
	}
}

// ReplaceOthers must signal only instances on OUR data dir: a desktop
// --replace must never kill a service serving another HESPERA_DATA_DIR, nor a
// process whose environ it can't read (pending #44).
func TestReplaceTargetsSameDataDirOnly(t *testing.T) {
	const bin = "/usr/bin/hespera"
	procs := map[string]struct {
		exe string
		env []string
	}{
		"100": {bin, []string{"HOME=/home/dan"}},                                    // default dir = ours → target
		"101": {bin, []string{"HOME=/home/dan", "HESPERA_DATA_DIR=/srv/hespera"}},   // other library → spared
		"102": {bin, []string{"HESPERA_DATA_DIR=/home/dan/.config/hespera/"}},       // same dir, other spelling → target
		"103": {bin, nil},                                                           // environ unreadable → spared
		"104": {"/usr/bin/other", []string{"HOME=/home/dan"}},                       // not hespera → spared
		"105": {bin, []string{"HOME=/home/dan"}},                                    // me → spared
		"106": {bin, []string{"HOME=/home/x", "XDG_CONFIG_HOME=/home/dan/.config"}}, // XDG resolves to ours → target
	}
	got := replaceTargets(fakeProc(bin, procs), 105, "/home/dan/.config/hespera")
	sort.Ints(got)
	if want := []int{100, 102, 106}; !reflect.DeepEqual(got, want) {
		t.Fatalf("replaceTargets = %v, want %v", got, want)
	}
	if got := replaceTargets(fakeProc("", procs), 105, "/home/dan/.config/hespera"); got != nil {
		t.Fatalf("unreadable self exe must signal nothing, got %v", got)
	}
}

// dataDirFromEnviron mirrors config.FromEnv's derivation on Linux.
func TestDataDirFromEnviron(t *testing.T) {
	for _, c := range []struct {
		env  string
		want string
		ok   bool
	}{
		{"HOME=/home/dan\x00HESPERA_DATA_DIR=/srv/h\x00", "/srv/h", true},
		{"HOME=/home/dan\x00", "/home/dan/.config/hespera", true},
		{"HOME=/home/dan\x00XDG_CONFIG_HOME=/cfg\x00", "/cfg/hespera", true},
		{"HOME=/home/dan\x00XDG_CONFIG_HOME=rel\x00", "/home/dan/.hespera", true}, // UserConfigDir errors → home
		{"XDG_CONFIG_HOME=rel\x00TMPDIR=/var/tmp\x00", "/var/tmp/hespera", true},
		{"PATH=/bin\x00", "/tmp/hespera", true},
		{"HESPERA_DATA_DIR=/a\x00HESPERA_DATA_DIR=/b\x00", "/a", true}, // first wins, as getenv
		{"HOME=relative\x00", "", false},
		{"HESPERA_DATA_DIR=rel/dir\x00", "", false},
	} {
		got, ok := dataDirFromEnviron([]byte(c.env))
		if got != c.want || ok != c.ok {
			t.Errorf("dataDirFromEnviron(%q) = %q,%v want %q,%v", c.env, got, ok, c.want, c.ok)
		}
	}
}

// anyAlive is the existence probe ReplaceOthers waits on. It must see this
// running process as alive and a reaped child as gone (ESRCH), and treat an
// empty list as nothing-alive.
func TestAnyAlive(t *testing.T) {
	if anyAlive(nil) {
		t.Fatal("empty pid list reported alive")
	}
	if !anyAlive([]int{os.Getpid()}) {
		t.Fatal("the running test process reported dead")
	}

	// A finished, reaped child no longer exists — Kill(pid, 0) returns ESRCH.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil { // Run waits, so the child is reaped
		t.Fatalf("run true: %v", err)
	}
	if anyAlive([]int{cmd.Process.Pid}) {
		t.Fatal("a reaped child reported alive")
	}
}

// waitForExit returns immediately for an empty list and for already-dead pids
// (it must not spin until the timeout when nothing is alive).
func TestWaitForExitReturnsWhenGone(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	start := time.Now()
	waitForExit([]int{cmd.Process.Pid}, 5*time.Second)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waitForExit lingered %v for an already-dead pid", elapsed)
	}
}
