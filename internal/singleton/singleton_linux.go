//go:build linux

// Package singleton lets a launch replace any already-running Hespera instance,
// so clicking the menu item kills the previous window's server and starts anew.
// This matters because the app binds a fixed loopback address — a second launch
// would otherwise collide on the port.
package singleton

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ReplaceOthers sends SIGTERM to every other process on dataDir running this same
// executable (matched by install path), leaving the current process. It returns
// the number signalled.
//
// Identity is the exe link path of /proc/<pid>/exe, not an EvalSymlinks-resolved
// inode: when the binary is replaced while the app is running — an upgrade or a
// reinstall, then a relaunch — an old instance's /proc/<pid>/exe becomes
// "/usr/bin/hespera (deleted)", which EvalSymlinks can't resolve (the path
// doesn't exist). Resolving would therefore error and silently skip every
// pre-upgrade instance, so they'd never be replaced and would pile up. Comparing
// the (deleted)-stripped link path instead treats every instance at the same
// install location as the same app, regardless of which inode it's running.
// (/proc/<pid>/exe is already the kernel-resolved real binary, so no symlink
// resolution is lost.)
//
// Only instances on the SAME data dir are replaced. A desktop `--replace` and
// a `hespera@<user>` service run the same binary as the same user, but a
// service pointed at another HESPERA_DATA_DIR is a different library, not a
// stale copy of this one; killing it would take down the household's server
// for a desktop click. Each candidate's data dir is derived from its own
// /proc/<pid>/environ exactly as config.FromEnv would derive it; a candidate
// whose environ can't be read is left alone (best-effort: the data-dir flock
// still refuses a second instance on our own dir).
func ReplaceOthers(dataDir string) int {
	var signalled []int
	for _, pid := range replaceTargets(realProc, os.Getpid(), dataDir) {
		if syscall.Kill(pid, syscall.SIGTERM) == nil {
			signalled = append(signalled, pid)
		}
	}
	// Wait (bounded) for the signalled instances to actually exit before the
	// caller rebinds the shared, single-owner resources — the loopback port, the
	// management socket, and app.url. SIGTERM is async, so without this the old
	// and new instances overlap and race on those: notably the old instance's
	// socket-unlink-on-shutdown could remove the new instance's freshly-bound
	// socket (healthy server, dead hescli). Best-effort — mirror install.sh's
	// wait-then-proceed, then return even if one is wedged (the ownership-checked
	// unlink in management_linux.go is the backstop for that residual window).
	waitForExit(signalled, 5*time.Second)
	return len(signalled)
}

// procSource is the seam over /proc that replaceTargets reads, so tests feed
// fake process tables and never signal a real process.
type procSource struct {
	pids    func() []string                  // every numeric /proc entry
	exe     func(pid string) string          // procExePath; "" when unreadable
	environ func(pid string) ([]byte, error) // raw NUL-separated environ
}

var realProc = procSource{
	pids: func() []string {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	},
	exe: procExePath,
	environ: func(pid string) ([]byte, error) {
		return os.ReadFile("/proc/" + pid + "/environ")
	},
}

// replaceTargets lists the pids ReplaceOthers should signal: every process
// other than me running our install path whose data dir is dataDir.
func replaceTargets(src procSource, me int, dataDir string) []int {
	self := src.exe("self")
	if self == "" || dataDir == "" {
		return nil
	}
	want := filepath.Clean(dataDir)
	var out []int
	for _, name := range src.pids() {
		pid, err := strconv.Atoi(name)
		if err != nil || pid == me {
			continue
		}
		if src.exe(name) != self {
			continue
		}
		env, err := src.environ(name)
		if err != nil {
			continue // can't tell which library it serves → leave it alone
		}
		if d, ok := dataDirFromEnviron(env); !ok || d != want {
			continue
		}
		out = append(out, pid)
	}
	return out
}

// dataDirFromEnviron derives the data dir a process with this environment
// resolves, mirroring config.FromEnv + defaultDataDir on Linux:
// HESPERA_DATA_DIR, else os.UserConfigDir()/hespera (an absolute
// XDG_CONFIG_HOME, else $HOME/.config), else $HOME/.hespera, else
// $TMPDIR (or /tmp)/hespera. Returns ok=false when nothing yields an absolute
// path, so the caller never signals on a guess.
func dataDirFromEnviron(raw []byte) (string, bool) {
	env := map[string]string{}
	for _, kv := range strings.Split(string(raw), "\x00") {
		if k, v, found := strings.Cut(kv, "="); found {
			if _, dup := env[k]; !dup {
				env[k] = v // first wins, as getenv does
			}
		}
	}
	var d string
	switch {
	case env["HESPERA_DATA_DIR"] != "":
		d = env["HESPERA_DATA_DIR"]
	case env["XDG_CONFIG_HOME"] != "" && filepath.IsAbs(env["XDG_CONFIG_HOME"]):
		d = filepath.Join(env["XDG_CONFIG_HOME"], "hespera")
	case env["XDG_CONFIG_HOME"] == "" && env["HOME"] != "":
		d = filepath.Join(env["HOME"], ".config", "hespera")
	case env["HOME"] != "":
		// UserConfigDir failed (relative XDG_CONFIG_HOME) → UserHomeDir.
		d = filepath.Join(env["HOME"], ".hespera")
	default:
		tmp := env["TMPDIR"]
		if tmp == "" {
			tmp = "/tmp"
		}
		d = filepath.Join(tmp, "hespera")
	}
	if !filepath.IsAbs(d) {
		return "", false
	}
	return filepath.Clean(d), true
}

// waitForExit blocks until none of pids is alive or timeout elapses, whichever
// comes first. A no-op for an empty list.
func waitForExit(pids []int, timeout time.Duration) {
	if len(pids) == 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !anyAlive(pids) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// anyAlive reports whether any of pids still exists. Signal 0 probes existence
// without affecting the process; these are not our children (a separate launch),
// so once one exits its own parent reaps it and Kill returns ESRCH.
func anyAlive(pids []int) bool {
	for _, pid := range pids {
		if syscall.Kill(pid, 0) == nil {
			return true
		}
	}
	return false
}

// procExePath reads /proc/<pid>/exe and returns its install path with the
// kernel's " (deleted)" suffix (present when the backing binary was unlinked)
// stripped. Returns "" on error, e.g. EACCES for another user's process.
func procExePath(pid string) string {
	target, err := os.Readlink("/proc/" + pid + "/exe")
	if err != nil {
		return ""
	}
	return cleanDeleted(target)
}

// cleanDeleted strips the kernel's trailing " (deleted)" marker from an exe link
// target, so a process whose binary has since been replaced still matches the
// live one by install path.
func cleanDeleted(target string) string {
	return strings.TrimSuffix(target, " (deleted)")
}
