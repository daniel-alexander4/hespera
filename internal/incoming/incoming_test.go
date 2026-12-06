package incoming

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeImport struct {
	mu     sync.Mutex
	calls  []string // "kind:name"
	fail   map[string]bool
	panics map[string]bool
}

func (f *fakeImport) fn(_ context.Context, kind, path string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := filepath.Base(path)
	f.calls = append(f.calls, kind+":"+name)
	if f.panics[name] {
		panic("parser blew up on " + name)
	}
	if f.fail[name] {
		return 0, errors.New("not a comic")
	}
	return int64(len(f.calls)), nil
}

func (f *fakeImport) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func newTestWatcher(t *testing.T, dir string, imp *fakeImport) *Watcher {
	t.Helper()
	w := New(dir, map[string][]string{
		"comics": {".cbz", ".cbr", ".pdf"},
		"sheet":  {".pdf"},
	}, imp.fn)
	w.Poll = 5 * time.Millisecond
	return w
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// eventually polls cond for up to a second (the watcher polls every 5 ms).
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWatcherImportsOnlyNewFinishedFilesTheTabTakes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "old.cbz", "was here before the click")
	imp := &fakeImport{}
	w := newTestWatcher(t, dir, imp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !w.Arm(ctx, "comics") {
		t.Fatal("arm refused")
	}

	write(t, dir, "Unconfirmed 1234.crdownload", "chrome mid-download")
	write(t, dir, "story.cbz", "firefox placeholder")
	write(t, dir, "story.cbz.part", "firefox mid-download")
	write(t, dir, ".hidden.cbz", "dot file")
	write(t, dir, "song.mp3", "not a comic")
	write(t, dir, "empty.cbr", "")
	write(t, dir, "comic.cbr", "a finished download")
	if err := os.Mkdir(filepath.Join(dir, "folder.cbz"), 0o755); err != nil {
		t.Fatal(err)
	}

	eventually(t, "comic.cbr", func() bool { return len(imp.got()) >= 1 })
	time.Sleep(50 * time.Millisecond)
	if got := imp.got(); len(got) != 1 || got[0] != "comics:comic.cbr" {
		t.Fatalf("imports %v, want only comics:comic.cbr", got)
	}

	// Firefox finishes: the part goes away and the real file is picked up.
	os.Remove(filepath.Join(dir, "story.cbz.part"))
	eventually(t, "story.cbz", func() bool { return len(imp.got()) == 2 })
	if got := imp.got(); got[1] != "comics:story.cbz" {
		t.Fatalf("second import %v", got)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(imp.got()); n != 2 {
		t.Fatalf("a file was imported twice: %v", imp.got())
	}
	if r := w.Recent("comics"); len(r) != 2 || r[0].Name != "story.cbz" || r[0].BookID == 0 {
		t.Fatalf("recent %+v", r)
	}
	if r := w.Recent("sheet"); len(r) != 0 {
		t.Fatalf("sheet got comics results: %+v", r)
	}

	// The same name again, once the first has left the folder (the real
	// import removes it), is a new download.
	os.Remove(filepath.Join(dir, "comic.cbr"))
	time.Sleep(20 * time.Millisecond)
	write(t, dir, "comic.cbr", "downloaded again")
	eventually(t, "comic.cbr again", func() bool { return len(imp.got()) == 3 })
	// And a file from before the click, deleted and downloaded anew, too.
	os.Remove(filepath.Join(dir, "old.cbz"))
	time.Sleep(20 * time.Millisecond)
	write(t, dir, "old.cbz", "a fresh copy")
	eventually(t, "old.cbz anew", func() bool { return len(imp.got()) == 4 })
}

func TestWatcherRoutesAPDFToTheTabClickedLast(t *testing.T) {
	dir := t.TempDir()
	imp := &fakeImport{fail: map[string]bool{"bad.pdf": true}}
	w := newTestWatcher(t, dir, imp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now()
	var mu sync.Mutex
	w.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	w.Arm(ctx, "comics")
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	w.Arm(ctx, "sheet")

	write(t, dir, "score.pdf", "pdf")
	write(t, dir, "issue.cbz", "zip")
	eventually(t, "two imports", func() bool { return len(imp.got()) == 2 })
	got := map[string]bool{}
	for _, c := range imp.got() {
		got[c] = true
	}
	if !got["sheet:score.pdf"] || !got["comics:issue.cbz"] {
		t.Fatalf("routing %v", imp.got())
	}

	write(t, dir, "bad.pdf", "nope")
	eventually(t, "bad.pdf", func() bool { return len(imp.got()) == 3 })
	eventually(t, "the failure recorded", func() bool { return len(w.Recent("sheet")) == 2 })
	if r := w.Recent("sheet"); r[0].Err == "" || r[0].BookID != 0 {
		t.Fatalf("a failed import should be reported: %+v", r[0])
	}
}

// Polls driven by hand: a file is taken only once its size held still for a
// poll, and a tab whose window has closed takes nothing even while another
// tab keeps the watcher running.
func TestWatcherStepByStep(t *testing.T) {
	dir := t.TempDir()
	imp := &fakeImport{}
	w := newTestWatcher(t, dir, imp)
	w.Poll = time.Hour // the ticker never fires; step is called below
	now := time.Now()
	w.Now = func() time.Time { return now }
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); w.Wait() }()
	w.Arm(ctx, "comics")
	now = now.Add(w.Window + time.Minute)
	w.Arm(ctx, "sheet") // comics' window has closed; sheet's is open

	write(t, dir, "late.cbz", "only the closed tab takes this")
	write(t, dir, "grow.pdf", "12345")
	w.step(ctx)
	f, _ := os.OpenFile(filepath.Join(dir, "grow.pdf"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("678")
	f.Close()
	w.step(ctx)
	if got := imp.got(); len(got) != 0 {
		t.Fatalf("imported %v while grow.pdf was still growing", got)
	}
	w.step(ctx)
	w.step(ctx)
	if got := imp.got(); len(got) != 1 || got[0] != "sheet:grow.pdf" {
		t.Fatalf("imports %v, want only sheet:grow.pdf", got)
	}
}

// An import that panics (a parser on a hostile download) fails that one file
// with an error the tab shows; the process and the watch both survive and the
// next file is still taken.
func TestWatcherSurvivesAnImportPanic(t *testing.T) {
	dir := t.TempDir()
	imp := &fakeImport{panics: map[string]bool{"boom.cbz": true}}
	w := newTestWatcher(t, dir, imp)
	w.Poll = time.Hour // steps are driven by hand
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); w.Wait() }()
	w.Arm(ctx, "comics")

	write(t, dir, "boom.cbz", "hostile")
	write(t, dir, "fine.cbz", "ordinary")
	w.step(ctx) // sizes seen
	w.step(ctx) // sizes held: both imported
	if got := imp.got(); len(got) != 2 {
		t.Fatalf("imports %v, want both files tried", got)
	}
	errs := map[string]string{}
	for _, r := range w.Recent("comics") {
		errs[r.Name] = r.Err
	}
	if errs["boom.cbz"] != "import panicked" {
		t.Fatalf("boom.cbz result err = %q, want \"import panicked\"", errs["boom.cbz"])
	}
	if e, ok := errs["fine.cbz"]; !ok || e != "" {
		t.Fatalf("fine.cbz result err = %q (present %v), want a clean import", e, ok)
	}
}

func TestWatcherStopsWhenTheWindowCloses(t *testing.T) {
	dir := t.TempDir()
	imp := &fakeImport{}
	w := newTestWatcher(t, dir, imp)
	now := time.Now()
	var mu sync.Mutex
	w.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	w.Arm(context.Background(), "comics")
	if !w.Armed("comics") || w.Armed("sheet") {
		t.Fatal("armed state")
	}
	mu.Lock()
	now = now.Add(w.Window)
	mu.Unlock()
	w.Wait() // the run ends by itself
	write(t, dir, "late.cbz", "after the window")
	time.Sleep(50 * time.Millisecond)
	if len(imp.got()) != 0 || w.Armed("comics") {
		t.Fatalf("watched past its window: %v", imp.got())
	}
}

func TestArmRefusesUnknownKindsAndAMissingFolder(t *testing.T) {
	imp := &fakeImport{}
	w := newTestWatcher(t, t.TempDir(), imp)
	if w.Arm(context.Background(), "videos") {
		t.Fatal("armed an unknown kind")
	}
	gone := newTestWatcher(t, filepath.Join(t.TempDir(), "nope"), imp)
	if gone.Available() || gone.Arm(context.Background(), "comics") {
		t.Fatal("armed without a Downloads folder")
	}
}
