package tcasr

// Idle exit, second round: close during a wake, failed wakes with back-off,
// stale timers, cancellation, and the retry accounting of the default path.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// toIdle stops the refiner's helper through the idle exit and waits for it.
func toIdle(t *testing.T, r *Refiner) {
	t.Helper()
	r.SetIdleExit(60 * time.Millisecond)
	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped while idle")
	r.SetIdleExit(0)
}

func setSpawnHook(r *Refiner, f func(*supervisor) (*helper, error)) {
	r.mu.Lock()
	r.spawnHook = f
	r.mu.Unlock()
}

// close() during a slow wake returns only after the woken helper is gone.
func TestCloseDuringWakeClosesWokenHelper(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	fastSup(r.sup)
	toIdle(t, r)
	var woken atomic.Pointer[helper]
	setSpawnHook(r, func(s *supervisor) (*helper, error) {
		time.Sleep(500 * time.Millisecond) // a slow model load
		h, err := startHelper(s.mode, s.model, s.lang, s.attRight)
		woken.Store(h)
		return h, err
	})
	errc := make(chan error, 1)
	go func() {
		_, err := r.Refine(context.Background(), pcm3())
		errc <- err
	}()
	waitFor(t, 3*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.starting
	}, "wake did not start")
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	h := woken.Load()
	if h == nil {
		t.Fatal("Close returned before the wake had produced its helper")
	}
	if !gone(h) {
		t.Error("Close returned while the woken helper was still running")
	}
	if err := <-errc; !errors.Is(err, ErrRefinerUnavailable) {
		t.Errorf("Refine that was waking during Close: %v, want ErrRefinerUnavailable", err)
	}
	if st := r.Status(); st != "off" {
		t.Errorf("status after Close = %q, want off", st)
	}
}

// A model load in progress is cancelled by close(), not waited out.
func TestCloseCancelsLoadInProgress(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	fastSup(r.sup)
	toIdle(t, r)
	setSpawnHook(r, nil) // the real spawn path, with its context
	t.Setenv("GLEANN_TEST_HELPER_READY_DELAY_MS", "8000")
	errc := make(chan error, 1)
	go func() {
		_, err := r.Refine(context.Background(), pcm3())
		errc <- err
	}()
	waitFor(t, 3*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.starting
	}, "wake did not start")
	time.Sleep(100 * time.Millisecond) // the child is loading
	start := time.Now()
	_ = r.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("Close took %v with a load in progress, want it cancelled", d)
	}
	if err := <-errc; !errors.Is(err, ErrRefinerUnavailable) {
		t.Errorf("Refine during Close: %v, want ErrRefinerUnavailable", err)
	}
}

func TestWakeBackoffSchedule(t *testing.T) {
	s := &supervisor{}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	for i, w := range want {
		if got := s.wakeBackoff(i + 1); got != w {
			t.Errorf("wakeBackoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

// Repeated failed wakes: each one is counted, further wakes are refused at
// once (no model load) with a Retry-After until the back-off runs out, the
// state is visible, and a start that works resets it.
func TestWakeFailureBacksOff(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	toIdle(t, r)
	var spawns atomic.Int64
	var failing atomic.Bool
	failing.Store(true)
	setSpawnHook(r, func(s *supervisor) (*helper, error) {
		spawns.Add(1)
		if failing.Load() {
			return nil, errTestSpawn
		}
		return startHelper(s.mode, s.model, s.lang, s.attRight)
	})
	r.mu.Lock()
	r.wakeBase, r.wakeMax = 300*time.Millisecond, time.Second
	r.mu.Unlock()

	if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
		t.Fatalf("first failed wake: %v", err)
	}
	if st := r.Status(); st != "idle-failed" {
		t.Errorf("status after a failed wake = %q, want idle-failed", st)
	}
	if ra := r.RetryAfter(); ra < 1 {
		t.Errorf("RetryAfter = %d after a failed wake, want >= 1", ra)
	}
	// Inside the back-off: refused at once, no new spawn.
	for i := 0; i < 3; i++ {
		start := time.Now()
		if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
			t.Fatalf("refused wake %d: %v", i, err)
		}
		if d := time.Since(start); d > 200*time.Millisecond {
			t.Errorf("refusal took %v, want it immediate", d)
		}
	}
	if n := spawns.Load(); n != 1 {
		t.Fatalf("%d spawns inside the back-off, want 1", n)
	}
	// Past it the next call tries again, fails again, and the back-off doubles.
	time.Sleep(350 * time.Millisecond)
	if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
		t.Fatalf("second failed wake: %v", err)
	}
	r.mu.Lock()
	fails, rem := r.wakeFails, r.wakeRemainingLocked()
	r.mu.Unlock()
	if fails != 2 || spawns.Load() != 2 {
		t.Errorf("wakeFails = %d, spawns = %d; want 2 and 2", fails, spawns.Load())
	}
	if rem < 400*time.Millisecond {
		t.Errorf("second back-off has %v left, want it doubled (~600ms)", rem)
	}
	noFailureAccounting(t, r) // never counts toward down
	// Recovery: after the back-off a working start brings the helper back.
	failing.Store(false)
	time.Sleep(rem + 50*time.Millisecond)
	refineOK(t, r)
	r.mu.Lock()
	fails = r.wakeFails
	r.mu.Unlock()
	if st := r.Status(); st != "up" || fails != 0 {
		t.Errorf("after a good wake: status %q, wakeFails %d; want up and 0", st, fails)
	}
}

// Calls that wait on a wake that fails all get the refusal, from one spawn,
// and a latecomer is refused without another.
func TestWakeFailureWithConcurrentWaiters(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	toIdle(t, r)
	var spawns atomic.Int64
	setSpawnHook(r, func(*supervisor) (*helper, error) {
		spawns.Add(1)
		time.Sleep(300 * time.Millisecond)
		return nil, errTestSpawn
	})
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.Refine(context.Background(), pcm3())
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrRefinerUnavailable) {
			t.Errorf("waiter: %v, want ErrRefinerUnavailable", err)
		}
	}
	if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
		t.Errorf("latecomer: %v", err)
	}
	r.mu.Lock()
	fails := r.wakeFails
	r.mu.Unlock()
	if spawns.Load() != 1 || fails != 1 {
		t.Errorf("spawns = %d, wakeFails = %d; want 1 and 1", spawns.Load(), fails)
	}
	if st := r.Status(); st != "idle-failed" {
		t.Errorf("status = %q, want idle-failed", st)
	}
}

// A timer that fired and was waiting for the lock when the idle exit was
// switched off (or re-armed) must not stop the helper.
func TestStaleIdleTimerDoesNothing(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	h := currentHelper(r)
	r.SetIdleExit(time.Hour)
	r.mu.Lock()
	seen, gen := r.activity, r.idleGen
	r.mu.Unlock()

	r.SetIdleExit(0)
	r.sup.idleStop(h, seen, gen)
	if st := r.Status(); st != "up" || currentHelper(r) != h {
		t.Fatalf("stale timer after SetIdleExit(0): status %q, same helper %v", st, currentHelper(r) == h)
	}
	// Re-armed with another duration: the old generation is stale too.
	r.SetIdleExit(time.Hour)
	r.sup.idleStop(h, seen, gen)
	if st := r.Status(); st != "up" || currentHelper(r) != h {
		t.Fatalf("stale timer after re-arming: status %q", st)
	}
}

// The idle timer firing between ensure() and acquire(): the call is not lost,
// the helper is started again after the old one is gone.
func TestIdleStopBetweenEnsureAndAcquire(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_QUIT_DELAY_MS", "150")
	r, spawns := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	old := currentHelper(r)
	r.SetIdleExit(time.Hour)
	r.mu.Lock()
	r.acquireHook = func() {
		r.mu.Lock()
		h, seen, gen := r.h, r.activity, r.idleGen
		r.mu.Unlock()
		r.sup.idleStop(h, seen, gen) // the timer firing, now
	}
	r.mu.Unlock()
	refineOK(t, r)
	if n := spawns.Load(); n != 1 {
		t.Errorf("%d spawns, want 1 (the helper started again)", n)
	}
	if cur := currentHelper(r); cur == nil || cur == old || !gone(old) {
		t.Errorf("after the race: current %v, old gone %v", cur != nil && cur != old, gone(old))
	}
}

// ctx ending while a call waits for an idle stop, and while it waits for a
// wake another call started.
func TestContextCancelWhileWaiting(t *testing.T) {
	t.Run("idle stop", func(t *testing.T) {
		t.Setenv("GLEANN_TEST_HELPER_QUIT_DELAY_MS", "400")
		r, _ := newCountingRefiner(t, false)
		defer r.Close()
		fastSup(r.sup)
		r.SetIdleExit(50 * time.Millisecond)
		waitStopping(t, r)
		r.SetIdleExit(0)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, err := r.Refine(ctx, pcm3()); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Refine with an ending ctx: %v, want DeadlineExceeded", err)
		}
		if d := time.Since(start); d > 300*time.Millisecond {
			t.Errorf("returned after %v, want about the ctx deadline", d)
		}
	})
	t.Run("wake", func(t *testing.T) {
		r, _ := newCountingRefiner(t, false)
		defer r.Close()
		fastSup(r.sup)
		toIdle(t, r)
		setSpawnHook(r, func(s *supervisor) (*helper, error) {
			time.Sleep(500 * time.Millisecond)
			return startHelper(s.mode, s.model, s.lang, s.attRight)
		})
		first := make(chan error, 1)
		go func() {
			_, err := r.Refine(context.Background(), pcm3())
			first <- err
		}()
		waitFor(t, 3*time.Second, func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.waking
		}, "wake did not start")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		if _, err := r.Refine(ctx, pcm3()); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("waiter with an ending ctx: %v, want DeadlineExceeded", err)
		}
		if err := <-first; err != nil {
			t.Errorf("the call that woke the helper: %v", err)
		}
	})
}

// Default path (no idle exit), retry after a death: a successful retry on the
// replacement counts as proof, so the failure count starts over at once.
func TestRetryAfterDeathSuccessResetsFails(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "400")
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	first := currentHelper(r)
	done := make(chan error, 1)
	go func() {
		_, err := r.Refine(context.Background(), pcm3())
		done <- err
	}()
	waitFor(t, 3*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.inflight > 0
	}, "call did not start")
	killHelperSync(first) // dies under the call; the retry runs on a replacement
	if err := <-done; err != nil {
		t.Fatalf("Refine with a retry: %v", err)
	}
	r.mu.Lock()
	fails, proven := r.fails, r.proven
	r.mu.Unlock()
	if fails != 0 || !proven {
		t.Errorf("after a successful retry: fails=%d proven=%v; want 0 and true", fails, proven)
	}
}

// ...and a replacement that dies under the retry counts as a failure.
func TestRetryAfterDeathCrashCountsAsFailure(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "400")
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	first := currentHelper(r)
	done := make(chan error, 1)
	go func() {
		_, err := r.Refine(context.Background(), pcm3())
		done <- err
	}()
	waitFor(t, 3*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.inflight > 0
	}, "call did not start")
	killHelperSync(first)
	var second *helper
	waitFor(t, 5*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.h != nil && r.h != first && r.inflight > 0 {
			second = r.h
			return true
		}
		return false
	}, "the retry did not start on a replacement")
	killHelperSync(second) // dies under the retry
	if err := <-done; err == nil {
		t.Fatal("Refine succeeded though both helpers died under it")
	}
	waitFor(t, 5*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.fails >= 2
	}, "the crash during the retry was not counted as a failure")
}
