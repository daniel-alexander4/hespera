package web

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"hespera/internal/match"
	"hespera/internal/video"
)

func countJobs(t *testing.T, h *Handler, jobType string) int {
	t.Helper()
	var n int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE job_type=?`, jobType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A metadata fetch canceled while still queued never runs its executor, which
// is where the dedup key is released. The key must not stay held: the next
// page view has to be able to enqueue the fetch again.
func TestMetaFetchCanceledWhileQueuedCanEnqueueAgain(t *testing.T) {
	h, _ := newTestHandler(t)
	ctx := context.Background()

	// Hold the single worker so the fetch stays queued.
	block := make(chan struct{})
	started := make(chan struct{})
	if _, err := h.jobs.Enqueue("test_block", 0, "test", func(context.Context, int64, int64) error {
		close(started)
		<-block
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	released := false
	release := func() {
		if !released {
			released = true
			close(block)
			waitJobsDrained(t, h)
		}
	}
	t.Cleanup(release)

	const jobType, key = "test_meta_fetch", "similar:test"
	var runs atomic.Int32
	run := func(context.Context, *match.Matcher) error { runs.Add(1); return nil }

	h.enqueueMusicFetch(ctx, key, jobType, run)
	h.enqueueMusicFetch(ctx, key, jobType, run) // deduped while the first is queued
	if n := countJobs(t, h, jobType); n != 1 {
		t.Fatalf("want 1 job while the first is queued, got %d", n)
	}
	var first int64
	if err := h.db.QueryRow(`SELECT id FROM scan_jobs WHERE job_type=?`, jobType).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := h.jobs.RequestCancel(first); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	h.enqueueMusicFetch(ctx, key, jobType, run)
	if n := countJobs(t, h, jobType); n != 2 {
		t.Fatalf("after canceling the queued fetch a new request must enqueue again: want 2 jobs, got %d", n)
	}
	h.enqueueMusicFetch(ctx, key, jobType, run) // the new one is live: deduped
	if n := countJobs(t, h, jobType); n != 2 {
		t.Fatalf("the replacement fetch is queued, so a further request must be deduped: want 2 jobs, got %d", n)
	}

	release()
	if got := runs.Load(); got != 1 {
		t.Fatalf("want exactly the replacement fetch to run, ran %d", got)
	}
	if _, held := h.metaFetch.Load(key); held {
		t.Fatal("key still held after the replacement fetch finished")
	}
}

// Intro detection writes its per-season marker only when the cross-match had
// at least two fingerprints to work with. A season where every fingerprint
// failed (the ffmpeg gate full during the playback that triggered it) stays
// unmarked, so the next play retries it.
func TestIntroMarkerOnlyAfterFingerprints(t *testing.T) {
	h, db := newTestHandler(t)
	ctx := context.Background()
	root := h.cfg.MediaRoot
	if _, err := db.Exec(`INSERT INTO libraries (id, name, type, root_path) VALUES (7, 'TV', 'tv', ?)`, root); err != nil {
		t.Fatal(err)
	}
	const series = "4242"
	for ep := 1; ep <= 3; ep++ {
		p := filepath.Join(root, fmt.Sprintf("show-s01e%02d.mkv", ep))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := db.Exec(`INSERT INTO tv_series_files (library_id, abs_path) VALUES (7, ?)`, p)
		if err != nil {
			t.Fatal(err)
		}
		fid, _ := res.LastInsertId()
		if _, err := db.Exec(`INSERT INTO tv_series_identities (file_id, status, provider, series_id, season_number, episode_numbers_csv)
			VALUES (?, 'matched', 'tmdb', ?, 1, ?)`, fid, series, fmt.Sprint(ep)); err != nil {
			t.Fatal(err)
		}
	}
	marker := introMarkerKey(series, 1)

	var calls atomic.Int32
	h.introFingerprint = func(context.Context, string, float64, float64) ([]uint32, float64, error) {
		calls.Add(1)
		return nil, 0, fmt.Errorf("ffmpeg acquire slot: %w", video.ErrBusy)
	}
	if _, total, _, err := h.enqueueIntroDetect(ctx, series, 1, "system", nil); err != nil || total != 3 {
		t.Fatalf("enqueue: total=%d err=%v", total, err)
	}
	waitForJobTerminal(t, db, "tv_intro_detect")
	if calls.Load() != 3 {
		t.Fatalf("want 3 fingerprint attempts, got %d", calls.Load())
	}
	if h.metaMarkerExists(ctx, marker) {
		t.Fatal("season marked detected although every fingerprint failed — it would never be retried")
	}

	h.introFingerprint = func(_ context.Context, path string, _, _ float64) ([]uint32, float64, error) {
		pts := make([]uint32, 200)
		for i := range pts {
			pts[i] = uint32(i*2654435761) ^ uint32(len(path))
		}
		return pts, 8, nil
	}
	if _, _, _, err := h.enqueueIntroDetect(ctx, series, 1, "system", nil); err != nil {
		t.Fatal(err)
	}
	waitForJobTerminal(t, db, "tv_intro_detect")
	if !h.metaMarkerExists(ctx, marker) {
		t.Fatal("season not marked after a detection that had fingerprints to cross-match")
	}
}

// jobWait is how long a test waits on the job worker. The worker and the ffmpeg
// it starts run at nice 19 with idle disk priority, so on a busy machine a job
// that needs a tenth of a second of CPU can take most of a minute; the limit is
// for a job that is stuck, not one that is waiting its turn. It is well over the
// 60 s one picture is allowed (video.PhotoThumb).
const jobWait = 3 * time.Minute

// waitJobs polls until done says so, and fails the test with the job table when
// it never does.
func waitJobs(t *testing.T, db *sql.DB, what string, done func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(jobWait)
	for {
		ok, err := done()
		if err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var table string
	_ = db.QueryRow(`SELECT COALESCE(group_concat(job_type || '=' || status || ' ' || progress_current || '/' || progress_total, ', '), 'none') FROM scan_jobs`).Scan(&table)
	t.Fatalf("no %s after %v; jobs: %s", what, jobWait, table)
}

// waitJobsDrained waits for every queued or running job to finish — for a test
// that asserts on a job's effects. Cleanup doesn't need it: Handler.Shutdown
// stops and waits for the job worker.
func waitJobsDrained(t *testing.T, h *Handler) {
	t.Helper()
	waitJobs(t, h.db, "end to the queued jobs", func() (bool, error) {
		var n int
		err := h.db.QueryRow(`SELECT COUNT(*) FROM scan_jobs WHERE status IN ('queued', 'running')`).Scan(&n)
		return n == 0, err
	})
}
