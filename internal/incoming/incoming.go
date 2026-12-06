// Package incoming picks up files the user downloads in their own browser.
//
// Some sources (IMSLP, CPDL, the Digital Comic Museum, Comic Book Plus) put a
// human check, a sign-in or both in front of every file. Hespera does not try
// to pass those checks: the user does, in their browser, and the browser saves
// the file to their Downloads folder like any other download. A Watcher is
// armed when the user follows one of those links from a Hespera tab; while
// armed it watches the Downloads folder, and each new finished file that the
// tab can take is handed to Import, which files it into the library.
//
// It is deliberately narrow: only files that appear after the watcher started,
// only the types the armed tab takes, only while armed (Window after the last
// click), and never a file still being written.
package incoming

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hespera/internal/safego"
)

// Result is one file the watcher handed to Import.
type Result struct {
	Kind   string
	Name   string // the file's name in Downloads
	BookID int64  // 0 when the import failed
	Err    string
	At     time.Time
}

// ImportFunc files one finished download for kind and returns its book id.
type ImportFunc func(ctx context.Context, kind, path string) (int64, error)

// partialSuffixes mark a file a browser is still writing (Chrome, Firefox,
// Safari, Edge's older builds) — never touched.
var partialSuffixes = []string{".crdownload", ".part", ".partial", ".download", ".tmp", ".opdownload"}

// maxRecent bounds the results kept for the tab's "Just added" list.
const maxRecent = 20

// Watcher watches one Downloads folder while armed.
type Watcher struct {
	Dir    string
	Window time.Duration       // how long one click keeps the watcher armed
	Poll   time.Duration       // how often the folder is listed while armed
	Accept map[string][]string // kind → extensions it takes (".pdf", …)
	Import ImportFunc
	Now    func() time.Time

	mu       sync.Mutex
	armed    map[string]time.Time // kind → last click
	running  bool
	baseline map[string]bool  // names present when this run started
	sizes    map[string]int64 // name → size at the previous poll
	done     map[string]bool  // names already handed to Import
	recent   []Result
	runs     sync.WaitGroup
}

// New builds a watcher for dir with the usual timings.
func New(dir string, accept map[string][]string, imp ImportFunc) *Watcher {
	return &Watcher{Dir: dir, Window: 30 * time.Minute, Poll: 2 * time.Second, Accept: accept, Import: imp, Now: time.Now}
}

// Available reports whether the Downloads folder exists, so the tab can say
// whether picking up downloads works on this machine.
func (w *Watcher) Available() bool {
	if w == nil || w.Dir == "" {
		return false
	}
	st, err := os.Stat(w.Dir)
	return err == nil && st.IsDir()
}

// Arm starts (or extends) watching for kind. ctx bounds the watcher's life —
// the server's lifetime, not a request's.
func (w *Watcher) Arm(ctx context.Context, kind string) bool {
	if _, ok := w.Accept[kind]; !ok || !w.Available() {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.armed == nil {
		w.armed = map[string]time.Time{}
	}
	w.armed[kind] = w.Now()
	if !w.running {
		w.running = true
		w.baseline = w.listNames()
		w.sizes = map[string]int64{}
		w.done = map[string]bool{}
		w.runs.Add(1)
		safego.Go("incoming watch", func() { w.run(ctx) })
	}
	return true
}

// Armed reports whether kind is being watched for.
func (w *Watcher) Armed(kind string) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.armed[kind]
	return ok && w.Now().Sub(t) < w.Window
}

// Recent returns kind's latest results, newest first.
func (w *Watcher) Recent(kind string) []Result {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Result
	for i := len(w.recent) - 1; i >= 0; i-- {
		if w.recent[i].Kind == kind {
			out = append(out, w.recent[i])
		}
	}
	return out
}

// Wait blocks until the current run has stopped (tests).
func (w *Watcher) Wait() { w.runs.Wait() }

func (w *Watcher) run(ctx context.Context) {
	defer w.runs.Done()
	t := time.NewTicker(w.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			w.mu.Lock()
			w.running = false
			w.mu.Unlock()
			return
		case <-t.C:
		}
		if !w.step(ctx) {
			return
		}
	}
}

// step lists the folder once and imports what is ready. It returns false —
// having stopped the run — once no kind is armed any more.
func (w *Watcher) step(ctx context.Context) bool {
	type job struct{ kind, name string }
	var jobs []job

	w.mu.Lock()
	now := w.Now()
	active := false
	for _, at := range w.armed {
		if now.Sub(at) < w.Window {
			active = true
		}
	}
	if !active {
		w.running = false
		w.mu.Unlock()
		return false
	}
	entries, err := os.ReadDir(w.Dir)
	if err != nil {
		w.mu.Unlock()
		return true
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	// A name that has left the folder (imported, or deleted) is forgotten,
	// so the same file downloaded again — the browser reuses the name once
	// it is free — is picked up like any new one.
	for name := range w.done {
		if !names[name] {
			delete(w.done, name)
		}
	}
	for name := range w.baseline {
		if !names[name] {
			delete(w.baseline, name)
		}
	}
	sizes := map[string]int64{}
	for _, e := range entries {
		name := e.Name()
		if w.baseline[name] || w.done[name] || !e.Type().IsRegular() || strings.HasPrefix(name, ".") || isPartial(name) {
			continue
		}
		kind := w.kindFor(name, now)
		if kind == "" {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		// Firefox writes "x.cbz.part" beside a placeholder "x.cbz": wait for
		// the part to go. Any browser: wait for one poll with no growth.
		if hasPartialSibling(names, name) {
			continue
		}
		sizes[name] = info.Size()
		if prev, ok := w.sizes[name]; ok && prev == info.Size() {
			jobs = append(jobs, job{kind, name})
			w.done[name] = true
		}
	}
	w.sizes = sizes
	w.mu.Unlock()

	for _, j := range jobs {
		res := Result{Kind: j.kind, Name: j.name, At: w.Now()}
		// The import parses a downloaded file (CBZ/CBR/EPUB/PDF) — untrusted
		// input. A panic there fails this one file and the watch goes on.
		var id int64
		var err error
		if !safego.Run("incoming import", func() { id, err = w.Import(ctx, j.kind, filepath.Join(w.Dir, j.name)) }) {
			id, err = 0, errors.New("import panicked")
		}
		if err != nil {
			res.Err = err.Error()
			slog.Warn("incoming: import failed", "kind", j.kind, "file", j.name, "err", err)
		} else {
			res.BookID = id
			slog.Info("incoming: imported", "kind", j.kind, "file", j.name, "book_id", id)
		}
		w.mu.Lock()
		w.recent = append(w.recent, res)
		if len(w.recent) > maxRecent {
			w.recent = w.recent[len(w.recent)-maxRecent:]
		}
		w.mu.Unlock()
	}
	return true
}

// kindFor picks which armed tab a new file belongs to: the most recently
// clicked one that takes its extension. Called with mu held.
func (w *Watcher) kindFor(name string, now time.Time) string {
	ext := strings.ToLower(filepath.Ext(name))
	type cand struct {
		kind string
		at   time.Time
	}
	var cands []cand
	for kind, at := range w.armed {
		if now.Sub(at) >= w.Window {
			continue
		}
		for _, x := range w.Accept[kind] {
			if x == ext {
				cands = append(cands, cand{kind, at})
				break
			}
		}
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].at.After(cands[j].at) })
	return cands[0].kind
}

func (w *Watcher) listNames() map[string]bool {
	out := map[string]bool{}
	entries, _ := os.ReadDir(w.Dir)
	for _, e := range entries {
		out[e.Name()] = true
	}
	return out
}

func isPartial(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range partialSuffixes {
		if strings.HasSuffix(lower, s) {
			return true
		}
	}
	return false
}

func hasPartialSibling(names map[string]bool, name string) bool {
	for _, s := range partialSuffixes {
		if names[name+s] {
			return true
		}
	}
	return false
}
