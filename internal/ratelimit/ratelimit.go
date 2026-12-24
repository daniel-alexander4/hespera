// Package ratelimit provides the minimal min-interval rate limiter shared by
// the external API clients — one Limiter instance per host budget (e.g. the
// MetaBrainz family shares one; fanart.tv, TheAudioDB, Last.fm, and
// OpenSubtitles each own one).
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Limiter enforces a minimum interval between successive calls across all
// users of one instance.
type Limiter struct {
	mu       sync.Mutex
	next     time.Time
	interval time.Duration
}

// New returns a Limiter enforcing the given minimum interval between calls.
func New(interval time.Duration) *Limiter {
	return &Limiter{interval: interval}
}

// Wait blocks until this caller's reserved slot arrives or ctx is done. The
// slot is reserved under the mutex but the sleep happens outside it, so a
// concurrent caller is never serialized behind another's sleep — each just
// gets the next slot. A canceled ctx returns immediately with ctx.Err();
// callers that treat throttling as a side effect may ignore the error (their
// next request on the same ctx fails anyway).
func (l *Limiter) Wait(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	slot := l.next
	if slot.Before(now) {
		slot = now
	}
	l.next = slot.Add(l.interval)
	l.mu.Unlock()

	delay := time.Until(slot)
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Defer holds every later Wait until at least d from now: the server said
// "slow down" (a 503 or 429), so the next slot moves past the pause for every
// caller sharing this limiter, not only the one that was refused. A pause that
// ends before the already-booked next slot changes nothing.
func (l *Limiter) Defer(d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	if until := time.Now().Add(d); until.After(l.next) {
		l.next = until
	}
	l.mu.Unlock()
}

// WaitAtMost is Wait for a caller that will not wait longer than max for its
// turn — a page someone is looking at. When the next free slot is further off
// than that (a Defer pause, or a long queue) it books nothing and returns
// false at once; otherwise it waits like Wait and returns true unless ctx ends.
func (l *Limiter) WaitAtMost(ctx context.Context, max time.Duration) bool {
	l.mu.Lock()
	now := time.Now()
	slot := l.next
	if slot.Before(now) {
		slot = now
	}
	if slot.Sub(now) > max {
		l.mu.Unlock()
		return false
	}
	l.next = slot.Add(l.interval)
	l.mu.Unlock()

	delay := time.Until(slot)
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
