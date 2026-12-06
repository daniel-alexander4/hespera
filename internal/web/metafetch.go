package web

import "sync/atomic"

// metaClaim is one background fetch's hold on its h.metaFetch key. The key is
// released by the job's executor when it ends, but a job canceled while still
// queued never runs its executor, so the claim also records the job id: a
// later claim finding a holder whose job is no longer live takes the key over
// instead of waiting forever (until restart) for a release that never comes.
type metaClaim struct {
	jobID atomic.Int64 // 0 until the enqueue returns
}

// bind records the job that now owns the claim.
func (c *metaClaim) bind(jobID int64) { c.jobID.Store(jobID) }

// claimMetaFetch reserves key for one background fetch, or returns nil when a
// live fetch already holds it. A holder whose job is no longer queued or
// running with no cancel request is stale and is replaced. A holder still
// being enqueued (id 0), or one that is not a metaClaim (the podcast refresh
// goroutine, which always releases its own key), counts as live.
func (h *Handler) claimMetaFetch(key string) *metaClaim {
	c := &metaClaim{}
	for {
		v, loaded := h.metaFetch.LoadOrStore(key, c)
		if !loaded {
			return c
		}
		old, ok := v.(*metaClaim)
		if !ok {
			return nil
		}
		id := old.jobID.Load()
		if id == 0 || h.jobs.Live(id) {
			return nil
		}
		if h.metaFetch.CompareAndSwap(key, old, c) {
			return c
		}
		// Another claimant moved first; look again.
	}
}

// releaseMetaFetch drops key only if c still holds it, so a job that finishes
// after its stale key was taken over never frees the newer claim.
func (h *Handler) releaseMetaFetch(key string, c *metaClaim) {
	h.metaFetch.CompareAndDelete(key, c)
}
