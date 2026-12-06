package jobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"hespera/internal/db"
)

func TestReconcileStaleJobsOnStartup(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	// Simulate rows a prior process left mid-flight, plus a terminal row that must
	// not be touched.
	for _, st := range []string{"running", "queued", "done"} {
		if _, err := conn.Exec(
			"INSERT INTO scan_jobs (library_id, job_type, status, progress_current, progress_total, created_at) VALUES (1, 'music_scan', ?, 0, 0, datetime('now'))",
			st,
		); err != nil {
			t.Fatalf("seed %s: %v", st, err)
		}
	}
	// A second interrupted library, and a library-0 row (per-entity metadata
	// fetch) that must NOT appear in InterruptedLibraries (it self-heals lazily).
	for _, row := range []struct {
		lib     int64
		jobType string
	}{{2, "tv_trickplay"}, {0, "person_fetch"}} {
		if _, err := conn.Exec(
			"INSERT INTO scan_jobs (library_id, job_type, status, progress_current, progress_total, created_at) VALUES (?, ?, 'running', 0, 0, datetime('now'))",
			row.lib, row.jobType,
		); err != nil {
			t.Fatalf("seed lib %d: %v", row.lib, err)
		}
	}

	svc := New(conn) // runs reconcileStaleJobs

	var stale int
	if err := conn.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE status IN ('running','queued')").Scan(&stale); err != nil {
		t.Fatalf("count stale: %v", err)
	}
	if stale != 0 {
		t.Fatalf("expected 0 running/queued after reconcile, got %d", stale)
	}
	var done int
	if err := conn.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE status='done'").Scan(&done); err != nil {
		t.Fatalf("count done: %v", err)
	}
	if done != 1 {
		t.Fatalf("terminal 'done' row must be untouched, got %d done rows", done)
	}
	// Interrupted rows are 'canceled' (not 'failed') with a disambiguating error,
	// so a restart never pollutes the failed list.
	var canceled, failed int
	_ = conn.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE status='canceled' AND error='interrupted by restart'").Scan(&canceled)
	_ = conn.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE status='failed'").Scan(&failed)
	if canceled != 4 {
		t.Fatalf("expected 4 rows reconciled to canceled+interrupted, got %d", canceled)
	}
	if failed != 0 {
		t.Fatalf("a restart must not mark anything failed, got %d failed", failed)
	}

	// The reconcile records which libraries had interrupted work (the boot
	// auto-resume's input) — distinct, and excluding library_id=0.
	libs := svc.InterruptedLibraries()
	seen := map[int64]bool{}
	for _, id := range libs {
		seen[id] = true
	}
	if len(libs) != 2 || !seen[1] || !seen[2] {
		t.Fatalf("InterruptedLibraries: want exactly {1,2}, got %v", libs)
	}
}

func TestHasQueuedInteractive(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	svc := &Service{db: conn} // no worker — we only exercise the query

	seed := func(jobType, status string) {
		if _, err := conn.Exec(
			"INSERT INTO scan_jobs (library_id, job_type, status, created_at) VALUES (1, ?, ?, datetime('now'))",
			jobType, status); err != nil {
			t.Fatalf("seed %s/%s: %v", jobType, status, err)
		}
	}

	if svc.HasQueuedInteractive() {
		t.Fatal("empty queue: want false")
	}
	// A queued cosmetic job does not count as interactive work.
	seed("tv_trickplay", "queued")
	seed("photo_thumb", "queued")
	if svc.HasQueuedInteractive() {
		t.Fatal("only cosmetic jobs queued: want false (no ping-pong)")
	}
	// A running interactive job is not "queued".
	seed("tv_scan", "running")
	if svc.HasQueuedInteractive() {
		t.Fatal("interactive job running (not queued): want false")
	}
	// A queued interactive job flips it true.
	seed("tv_match", "queued")
	if !svc.HasQueuedInteractive() {
		t.Fatal("interactive job queued: want true")
	}
}

func TestEnqueueAndRun(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.sqlite")
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	svc := New(conn)
	var ran atomic.Int32

	jobID, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, jobID, libraryID int64) error {
		ran.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if jobID <= 0 {
		t.Fatalf("expected positive jobID, got %d", jobID)
	}

	// Wait for the job to reach its terminal DB status. Polling the `ran`
	// counter is not enough: it is incremented at the start of the executor,
	// before runJob writes status='done', so asserting status right after
	// ran==1 races finishJob.
	deadline := time.Now().Add(5 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", jobID).Scan(&status); err == nil {
			if status == "done" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("expected status=done, got %q", status)
	}
	if ran.Load() != 1 {
		t.Fatalf("expected job to run once, ran %d times", ran.Load())
	}
}

func TestPanicInExecutorIsIsolated(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.sqlite")
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	svc := New(conn)

	// A panicking executor must not kill the worker goroutine.
	panicID, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, jobID, libraryID int64) error {
		panic("boom")
	})
	if err != nil {
		t.Fatalf("Enqueue panic job: %v", err)
	}

	// The panicking job should end up failed, not stuck running.
	deadline := time.Now().Add(5 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", panicID).Scan(&status); err == nil {
			if status == "failed" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "failed" {
		t.Fatalf("expected panicking job status=failed, got %q", status)
	}

	// The worker must still drain subsequent jobs.
	var ran atomic.Int32
	nextID, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, jobID, libraryID int64) error {
		ran.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("Enqueue follow-up job: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", nextID).Scan(&status); err == nil {
			if status == "done" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("worker did not survive the panic: follow-up job status=%q", status)
	}
	if ran.Load() != 1 {
		t.Fatalf("expected follow-up job to run once, ran %d times", ran.Load())
	}
}

func TestCancelJob(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.sqlite")
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	svc := New(conn)
	started := make(chan struct{})

	jobID, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, jobID, libraryID int64) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// Wait for the job to start.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("job did not start in time")
	}

	if err := svc.RequestCancel(jobID); err != nil {
		t.Fatalf("RequestCancel: %v", err)
	}

	// Wait for job to finish.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var status string
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", jobID).Scan(&status); err == nil {
			if status == "canceled" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job was not canceled within timeout")
}

func newJobsService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return New(conn), conn
}

// EnqueueUnique collapses a duplicate that is still QUEUED, but not one enqueued
// against a RUNNING job — a running scan may have started before the change that
// prompted the new enqueue, so a fresh queued job must still be allowed through.
func TestEnqueueUniqueDedupsQueuedNotRunning(t *testing.T) {
	svc, conn := newJobsService(t)
	var ran atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})

	// A blocks while "running" so B and C enqueue against a known state.
	idA, err := svc.EnqueueUnique("tv_match", 2, "test", func(ctx context.Context, j, l int64) error {
		ran.Add(1)
		started <- struct{}{}
		<-release
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue A: %v", err)
	}
	<-started // A is now running (worker is blocked in it)

	// B: A is running, none queued → a fresh job with a new id.
	idB, err := svc.EnqueueUnique("tv_match", 2, "test", func(ctx context.Context, j, l int64) error {
		ran.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue B: %v", err)
	}
	if idB == idA {
		t.Fatalf("B must be a new job while A runs, got A's id %d", idA)
	}

	// C: B is queued → deduped to B's id, never becomes its own job.
	idC, err := svc.EnqueueUnique("tv_match", 2, "test", func(ctx context.Context, j, l int64) error {
		ran.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue C: %v", err)
	}
	if idC != idB {
		t.Fatalf("C must dedup to queued B (%d), got %d", idB, idC)
	}

	var rows int
	if err := conn.QueryRow("SELECT COUNT(*) FROM scan_jobs WHERE job_type='tv_match' AND library_id=2").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("want 2 rows (A queued-then-running, B queued), got %d", rows)
	}

	close(release) // A finishes → worker runs B; C was never a separate job
	deadline := time.Now().Add(3 * time.Second)
	for ran.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("A and B did not both run (ran=%d)", ran.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if got := ran.Load(); got != 2 {
		t.Fatalf("executor ran %d times, want 2 (C was deduped away)", got)
	}
}

// Plain Enqueue never dedups, and EnqueueUnique dedups only within the same
// (type, lib) — different types/libraries are independent work.
func TestEnqueueDedupScoping(t *testing.T) {
	svc, conn := newJobsService(t)
	var ran atomic.Int32
	exec := func(ctx context.Context, j, l int64) error { ran.Add(1); return nil }

	// Two plain Enqueue of the same (type,lib) → two distinct jobs.
	a, _ := svc.Enqueue("tv_scan", 2, "test", exec)
	b, _ := svc.Enqueue("tv_scan", 2, "test", exec)
	if a == b || a <= 0 || b <= 0 {
		t.Fatalf("plain Enqueue must not dedup: a=%d b=%d", a, b)
	}
	// EnqueueUnique across different libraries → independent jobs.
	c, _ := svc.EnqueueUnique("tv_match", 2, "test", exec)
	d, _ := svc.EnqueueUnique("tv_match", 3, "test", exec)
	if c == d || c <= 0 || d <= 0 {
		t.Fatalf("different libraries must not dedup: c=%d d=%d", c, d)
	}

	deadline := time.Now().Add(3 * time.Second)
	for ran.Load() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("expected 4 executions, got %d", ran.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	var total int
	if err := conn.QueryRow("SELECT COUNT(*) FROM scan_jobs").Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("want 4 rows, got %d", total)
	}
}

// TestYieldRequeuesSameRow: an executor returning ErrYielded is requeued in
// place — the SAME scan_jobs row goes back to 'queued' (progress kept) and the
// same request re-runs to finish, ending as a single honest 'done' row. This
// replaced the old wrapper that finished each yielded run 'done' with stale
// progress and enqueued a hidden continuation row (the misleading `done 0/N`).
func TestYieldRequeuesSameRow(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	svc := New(conn)

	runs := make(chan int64, 4)
	var n atomic.Int32
	var progressAtResume atomic.Int64
	jobID, err := svc.Enqueue("tv_trickplay", 1, "test", func(ctx context.Context, jID, libID int64) error {
		if n.Add(1) == 1 {
			// Simulate the loop's flush-before-yield.
			_, _ = conn.Exec("UPDATE scan_jobs SET progress_current=7, progress_total=53 WHERE id=?", jID)
			runs <- jID
			return ErrYielded
		}
		// The requeued run sees the row's progress intact (requeue keeps it).
		var cur int64
		_ = conn.QueryRow("SELECT progress_current FROM scan_jobs WHERE id=?", jID).Scan(&cur)
		progressAtResume.Store(cur)
		runs <- jID
		return nil
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	for want := 1; want <= 2; want++ {
		select {
		case got := <-runs:
			if got != jobID {
				t.Fatalf("run %d used job id %d, want %d (same row, not a continuation)", want, got, jobID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for run %d — requeue on yield failed", want)
		}
	}
	select {
	case <-runs:
		t.Fatal("unexpected third run (yield should requeue exactly once here)")
	case <-time.After(300 * time.Millisecond):
	}

	deadline := time.Now().Add(5 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", jobID).Scan(&status); err == nil && status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("expected final status=done, got %q", status)
	}
	if got := progressAtResume.Load(); got != 7 {
		t.Fatalf("progress_current at resume = %d, want 7 (requeue must keep progress)", got)
	}
	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM scan_jobs").Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 scan_jobs row (no continuation churn), got %d", count)
	}
}

// TestYieldWithPendingCancelIsCanceled: a cancel that lands while the executor
// is yielding wins — the job finishes 'canceled', never requeued over the
// user's cancel.
func TestYieldWithPendingCancelIsCanceled(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	svc := New(conn)

	var ran atomic.Int32
	jobID, err := svc.Enqueue("tv_trickplay", 1, "test", func(ctx context.Context, jID, libID int64) error {
		ran.Add(1)
		// Simulate RequestCancel racing the yield: flag set before the return.
		_, _ = conn.Exec("UPDATE scan_jobs SET cancel_requested=1 WHERE id=?", jID)
		return ErrYielded
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", jobID).Scan(&status); err == nil && status == "canceled" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status != "canceled" {
		t.Fatalf("expected status=canceled, got %q", status)
	}
	if ran.Load() != 1 {
		t.Fatalf("expected exactly 1 run (no requeue past a cancel), ran %d", ran.Load())
	}
}

// TestEnqueueUniqueSkipsCancelRequestedQueued: a queued job the user has asked
// to cancel will never run, so a re-trigger must NOT dedup onto it — the new
// work gets its own row and actually runs (pending #44).
func TestEnqueueUniqueSkipsCancelRequestedQueued(t *testing.T) {
	svc, conn := newJobsService(t)
	var ranB atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})

	// Block the single worker so the next job stays queued.
	if _, err := svc.Enqueue("tv_scan", 9, "test", func(ctx context.Context, j, l int64) error {
		started <- struct{}{}
		<-release
		return nil
	}); err != nil {
		t.Fatalf("enqueue blocker: %v", err)
	}
	<-started

	idA, err := svc.EnqueueUnique("tv_match", 3, "test", func(ctx context.Context, j, l int64) error {
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue A: %v", err)
	}
	if err := svc.RequestCancel(idA); err != nil {
		t.Fatalf("cancel A: %v", err)
	}

	idB, err := svc.EnqueueUnique("tv_match", 3, "test", func(ctx context.Context, j, l int64) error {
		ranB.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("enqueue B: %v", err)
	}
	if idB == idA {
		t.Fatalf("re-trigger deduped onto the cancel-requested job %d; its work would never run", idA)
	}

	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for ranB.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the re-triggered job never ran")
		}
		time.Sleep(10 * time.Millisecond)
	}
	var statusA string
	for time.Now().Before(deadline) {
		if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", idA).Scan(&statusA); err == nil && statusA == "canceled" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if statusA != "canceled" {
		t.Fatalf("cancel-requested job A status = %q, want canceled", statusA)
	}
}

func jobStatus(t *testing.T, conn *sql.DB, id int64) string {
	t.Helper()
	var st string
	if err := conn.QueryRow("SELECT status FROM scan_jobs WHERE id=?", id).Scan(&st); err != nil {
		t.Fatalf("status of job %d: %v", id, err)
	}
	return st
}

// Shutdown returns only after the running job's executor has returned, so the
// caller may close the DB right after it (/pending 24, #49). The interrupted
// row is left 'running' for the next start's reconcile + auto-resume — never
// written 'failed' or 'canceled' by the stop.
func TestShutdownWaitsForRunningJob(t *testing.T) {
	svc, conn := newJobsService(t)
	started := make(chan struct{})
	var returned atomic.Bool
	id, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, _, _ int64) error {
		close(started)
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond) // still working after the cancel
		returned.Store(true)
		return ctx.Err()
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}
	svc.Shutdown()
	if !returned.Load() {
		t.Fatal("Shutdown returned while the job's executor was still running")
	}
	if st := jobStatus(t, conn, id); st != "running" {
		t.Fatalf("interrupted job's row = %q, want it left 'running' for the boot reconcile", st)
	}
}

// A job queued but not started when Shutdown is called never runs, and its row
// stays 'queued' for the boot reconcile.
func TestShutdownDropsQueuedJob(t *testing.T) {
	svc, conn := newJobsService(t)
	started := make(chan struct{})
	if _, err := svc.Enqueue("music_scan", 1, "test", func(ctx context.Context, _, _ int64) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	<-started
	var ran atomic.Bool
	id, err := svc.Enqueue("music_match", 1, "test", func(context.Context, int64, int64) error {
		ran.Store(true)
		return nil
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	svc.Shutdown()
	time.Sleep(300 * time.Millisecond) // a worker still draining would run it now
	if ran.Load() {
		t.Fatal("a job queued at Shutdown ran its executor")
	}
	if st := jobStatus(t, conn, id); st != "queued" {
		t.Fatalf("dropped job's row = %q, want 'queued'", st)
	}
}

// A job that ignores its ctx cannot hold Shutdown past shutdownWait, and once
// abandoned it writes nothing to the DB the caller is about to close.
func TestShutdownBoundedForJobIgnoringCtx(t *testing.T) {
	svc, conn := newJobsService(t)
	svc.shutdownWait = 100 * time.Millisecond
	started := make(chan struct{})
	release := make(chan struct{})
	id, err := svc.Enqueue("music_scan", 1, "test", func(context.Context, int64, int64) error {
		close(started)
		<-release // ignores ctx
		panic("boom after abandonment")
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	<-started
	done := make(chan struct{})
	go func() { svc.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("Shutdown did not return within its bound for a job ignoring ctx")
	}
	close(release)
	<-svc.workerDone
	if st := jobStatus(t, conn, id); st != "running" {
		t.Fatalf("abandoned job wrote its row: %q, want 'running'", st)
	}
}
