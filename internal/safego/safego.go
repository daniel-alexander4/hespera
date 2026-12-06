// Package safego runs work on goroutines the net/http server and the job
// worker do not cover, recovering a panic instead of letting it end the
// process. An unrecovered panic on ANY goroutine kills the whole server, and
// the work these carry — feed, EPUB, CBZ and RAR parsing of downloaded files,
// filesystem events — runs on input Hespera did not write. The job worker
// keeps its own recover (internal/jobs runJob), which also marks the job
// failed; this is the same log line for everything else.
package safego

import (
	"log/slog"
	"runtime/debug"
)

// Go runs fn on a new goroutine under Run.
func Go(name string, fn func()) {
	go Run(name, fn)
}

// Run calls fn and recovers a panic from it, logging the value and the stack
// under name. It reports false when fn panicked. fn's own defers run before
// the recover, so a WaitGroup Done or a lock release deferred inside fn still
// happens.
func Run(name string, fn func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("goroutine panicked", "name", name, "panic", r, "stack", string(debug.Stack()))
			ok = false
		}
	}()
	fn()
	return true
}
