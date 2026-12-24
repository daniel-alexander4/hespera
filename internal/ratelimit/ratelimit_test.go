package ratelimit

import (
	"context"
	"testing"
	"time"
)

func TestWaitEnforcesInterval(t *testing.T) {
	l := New(50 * time.Millisecond)
	ctx := context.Background()

	start := time.Now()
	if err := l.Wait(ctx); err != nil { // first call: immediate
		t.Fatalf("first Wait: %v", err)
	}
	if err := l.Wait(ctx); err != nil { // second call: ~interval later
		t.Fatalf("second Wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 45*time.Millisecond {
		t.Fatalf("second call returned after %v, want >= ~50ms", elapsed)
	}
}

func TestWaitCanceledContextReturnsEarly(t *testing.T) {
	l := New(time.Hour)
	ctx := context.Background()
	if err := l.Wait(ctx); err != nil { // consume the immediate slot
		t.Fatalf("first Wait: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := l.Wait(canceled); err == nil {
		t.Fatal("Wait on canceled ctx returned nil, want ctx.Err()")
	}
	if time.Since(start) > time.Second {
		t.Fatal("Wait did not return promptly on canceled ctx")
	}
}

// A refusal pause holds the next Wait past it even though the interval alone
// would have let it through at once, and a shorter pause never pulls a booked
// slot earlier.
func TestDeferHoldsTheNextWait(t *testing.T) {
	l := New(0)
	ctx := context.Background()
	l.Defer(60 * time.Millisecond)
	start := time.Now()
	if err := l.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 55*time.Millisecond {
		t.Fatalf("Wait after Defer(60ms) returned after %v, want >= ~60ms", elapsed)
	}

	l2 := New(80 * time.Millisecond)
	_ = l2.Wait(ctx) // books the next slot ~80ms out
	l2.Defer(time.Millisecond)
	start = time.Now()
	_ = l2.Wait(ctx)
	if elapsed := time.Since(start); elapsed < 70*time.Millisecond {
		t.Fatalf("a short Defer pulled the booked slot earlier: waited %v, want >= ~80ms", elapsed)
	}
}

// A caller that won't wait past max is turned away at once during a pause and
// books no slot, and is let through when its turn is within max.
func TestWaitAtMostRefusesALongWait(t *testing.T) {
	ctx := context.Background()
	l := New(0)
	l.Defer(time.Hour)
	start := time.Now()
	if l.WaitAtMost(ctx, 50*time.Millisecond) {
		t.Fatal("WaitAtMost went through an hour-long pause")
	}
	if time.Since(start) > 20*time.Millisecond {
		t.Fatalf("WaitAtMost waited %v before refusing, want at once", time.Since(start))
	}

	l2 := New(30 * time.Millisecond)
	if !l2.WaitAtMost(ctx, time.Second) {
		t.Fatal("first WaitAtMost on a free limiter refused")
	}
	start = time.Now()
	if !l2.WaitAtMost(ctx, time.Second) {
		t.Fatal("WaitAtMost refused a 30ms turn with a 1s allowance")
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Fatalf("WaitAtMost let a second caller through after %v, want ~30ms", time.Since(start))
	}

	l3 := New(time.Hour)
	_ = l3.Wait(ctx) // the next slot is an hour out
	if l3.WaitAtMost(ctx, time.Millisecond) {
		t.Fatal("WaitAtMost went through an hour-long queue")
	}
}
