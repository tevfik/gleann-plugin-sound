package tcasr

// Idle exit (SetIdleExit): a helper unused for the idle time is stopped on
// purpose, which is not a death (no failure counted, no restart loop, state
// "idle"), and the next call starts it again. Fake helpers as in
// supervise_test.go; restarts go through newCountingRefiner's counting hook.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// currentHelper is the refiner's installed helper (nil when there is none).
func currentHelper(r *Refiner) *helper {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.h
}

// gone reports whether the helper's process has been reaped.
func gone(h *helper) bool {
	dead, _ := h.died()
	return dead
}

// noFailureAccounting fails the test if an idle stop was counted as a death:
// failed starts, idle deaths, back-off steps, or a restart loop.
func noFailureAccounting(t *testing.T, r *Refiner) {
	t.Helper()
	r.mu.Lock()
	fails, deaths, back, loop := r.fails, len(r.idleDeaths), r.idleBack, r.loop
	r.mu.Unlock()
	if fails != 0 || deaths != 0 || back != 0 || loop {
		t.Errorf("idle stop was accounted as a death: fails=%d idleDeaths=%d idleBack=%d loop=%v", fails, deaths, back, loop)
	}
}

func refineOK(t *testing.T, r *Refiner) {
	t.Helper()
	if got, err := r.Refine(context.Background(), pcm3()); err != nil || got != "ok" {
		t.Fatalf("Refine: %q, %v", got, err)
	}
}

func TestIdleExitOffByDefault(t *testing.T) {
	r, spawns := newCountingRefiner(t, false)
	defer r.Close()
	refineOK(t, r)
	time.Sleep(300 * time.Millisecond)
	if st := r.Status(); st != "up" {
		t.Errorf("status = %q without an idle exit, want up", st)
	}
	r.mu.Lock()
	armed := r.idleTimer != nil
	r.mu.Unlock()
	if armed || spawns.Load() != 0 {
		t.Errorf("idle timer armed = %v, spawns = %d; want neither", armed, spawns.Load())
	}
}

func TestIdleExitStopsUnusedHelper(t *testing.T) {
	r, spawns := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	refineOK(t, r)
	old := currentHelper(r)
	r.SetIdleExit(150 * time.Millisecond)

	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "unused helper was not stopped")
	waitFor(t, 2*time.Second, func() bool { return gone(old) }, "idle-stopped helper process was not reaped")
	if old.cmd.ProcessState == nil {
		t.Error("idle-stopped helper has no ProcessState")
	}
	if r.Alive() {
		t.Error("Alive() with the helper stopped")
	}
	if ra := r.RetryAfter(); ra != 0 {
		t.Errorf("RetryAfter = %d while idle, want 0 (idle is not unavailable)", ra)
	}
	time.Sleep(300 * time.Millisecond) // longer than any restart back-off here
	if st := r.Status(); st != "idle" {
		t.Errorf("status = %q after the idle stop, want it to stay idle until a call", st)
	}
	if n := spawns.Load(); n != 0 {
		t.Errorf("%d helper(s) started without a call", n)
	}
	noFailureAccounting(t, r)
}

func TestIdleExitRestartsOnNextCall(t *testing.T) {
	r, spawns := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	r.SetIdleExit(100 * time.Millisecond)
	for i := 1; i <= 3; i++ {
		waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped while idle")
		refineOK(t, r) // starts the helper again and waits for it
		if n := spawns.Load(); n != int64(i) {
			t.Fatalf("cycle %d: %d spawns, want %d", i, n, i)
		}
	}
	noFailureAccounting(t, r)
}

// A call in progress keeps the helper, however long it takes; the clock
// starts when the call ends.
func TestIdleExitNotDuringCall(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "700")
	r, spawns := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	h := currentHelper(r)
	r.SetIdleExit(250 * time.Millisecond)

	done := make(chan error, 1)
	go func() {
		_, err := r.Refine(context.Background(), pcm3())
		done <- err
	}()
	time.Sleep(500 * time.Millisecond) // past the idle time, inside the call
	if st, cur := r.Status(), currentHelper(r); st != "up" || cur != h {
		t.Fatalf("during a call: status %q, same helper %v; want up on the same helper", st, cur == h)
	}
	if err := <-done; err != nil {
		t.Fatalf("Refine across the idle time: %v", err)
	}
	if st := r.Status(); st != "up" {
		t.Errorf("status = %q right after the call, want up (the clock restarts at the end)", st)
	}
	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped after the call")
	if spawns.Load() != 0 {
		t.Errorf("%d spawn(s), want none", spawns.Load())
	}
	noFailureAccounting(t, r)
}

// Concurrent calls after an idle stop share one start, and wait for the
// model to load even when that takes longer than the restart retry window.
func TestIdleExitConcurrentCallsShareOneStart(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	var spawns atomic.Int64
	r.mu.Lock()
	r.retryWindow = 100 * time.Millisecond
	r.spawnHook = func(s *supervisor) (*helper, error) {
		spawns.Add(1)
		time.Sleep(400 * time.Millisecond) // a slow model load
		return startHelper(s.mode, s.model, s.lang, s.attRight)
	}
	r.mu.Unlock()
	r.SetIdleExit(100 * time.Millisecond)
	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped while idle")
	r.SetIdleExit(0) // keep the woken helper for the rest of the test

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.Refine(context.Background(), pcm3())
			if err == nil && got != "ok" {
				err = errors.New("unexpected text " + got)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Refine after idle: %v", err)
		}
	}
	if n := spawns.Load(); n != 1 {
		t.Errorf("%d spawns for concurrent calls, want 1", n)
	}
	noFailureAccounting(t, r)
}

// A start after an idle stop that fails is a temporary refusal (503 +
// Retry-After), not a failure toward down, and the next call tries again.
func TestIdleExitWakeFailureIsUnavailable(t *testing.T) {
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	r.SetIdleExit(100 * time.Millisecond)
	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped while idle")
	r.mu.Lock()
	r.failNext = true
	r.mu.Unlock()
	if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
		t.Fatalf("Refine with a failing start: %v, want ErrRefinerUnavailable", err)
	}
	if st := r.Status(); st != "idle-failed" {
		t.Errorf("status = %q after a failed start from idle, want idle-failed", st)
	}
	noFailureAccounting(t, r)
	// The back-off refuses the next start; once it has run out the call
	// tries again and succeeds.
	r.mu.Lock()
	r.wakeRetryAt = time.Now().Add(-time.Second)
	r.mu.Unlock()
	refineOK(t, r)
}

func TestCloseAfterIdleStop(t *testing.T) {
	r, spawns := newCountingRefiner(t, false)
	fastSup(r.sup)
	r.SetIdleExit(100 * time.Millisecond)
	waitFor(t, 3*time.Second, func() bool { return r.Status() == "idle" }, "helper was not stopped while idle")
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if st := r.Status(); st != "off" {
		t.Errorf("status after Close = %q, want off", st)
	}
	if _, err := r.Refine(context.Background(), pcm3()); !errors.Is(err, ErrRefinerUnavailable) {
		t.Errorf("Refine after Close = %v, want ErrRefinerUnavailable", err)
	}
	time.Sleep(200 * time.Millisecond)
	if n := spawns.Load(); n != 0 {
		t.Errorf("%d helper(s) started after Close", n)
	}
}

// waitStopping waits until an idle stop is shutting the helper down.
func waitStopping(t *testing.T, r *Refiner) {
	t.Helper()
	waitFor(t, 3*time.Second, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.state == stateIdle && r.stopDone != nil
	}, "no idle stop in progress")
}

// Close while an idle stop is still shutting the old process down returns
// only once that process is gone.
func TestCloseDuringIdleStopWaitsForProcess(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_QUIT_DELAY_MS", "300")
	r, spawns := newCountingRefiner(t, false)
	fastSup(r.sup)
	old := currentHelper(r)
	r.SetIdleExit(50 * time.Millisecond)
	waitStopping(t, r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !gone(old) {
		t.Error("Close returned while the idle-stopped helper was still running")
	}
	if st := r.Status(); st != "off" {
		t.Errorf("status after Close = %q, want off", st)
	}
	if n := spawns.Load(); n != 0 {
		t.Errorf("%d helper(s) started", n)
	}
}

// A call that arrives while an idle stop is under way waits for the old
// process to go away, then starts a new one: two models are never loaded at
// once.
func TestCallDuringIdleStopStartsAfterOldIsGone(t *testing.T) {
	t.Setenv("GLEANN_TEST_HELPER_QUIT_DELAY_MS", "400") // under helper.close's 500 ms kill
	r, _ := newCountingRefiner(t, false)
	defer r.Close()
	fastSup(r.sup)
	old := currentHelper(r)
	var spawns atomic.Int64
	var oldGone atomic.Bool
	r.mu.Lock()
	r.spawnHook = func(s *supervisor) (*helper, error) {
		spawns.Add(1)
		oldGone.Store(gone(old))
		return startHelper(s.mode, s.model, s.lang, s.attRight)
	}
	r.mu.Unlock()
	r.SetIdleExit(50 * time.Millisecond)
	waitStopping(t, r)
	r.SetIdleExit(0)
	// The call below starts while the stop is under way (the old process
	// needs 400 ms to quit), so it must wait for it.
	r.mu.Lock()
	stopping := r.stopDone != nil
	r.mu.Unlock()
	if !stopping {
		t.Fatal("the idle stop was already over before the call started; the test proves nothing")
	}
	start := time.Now()
	refineOK(t, r)
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Errorf("the call returned after %v, it did not wait for the old process", d)
	}
	if spawns.Load() != 1 || !oldGone.Load() {
		t.Errorf("spawns = %d, old helper gone at spawn = %v; want 1 and true", spawns.Load(), oldGone.Load())
	}
	noFailureAccounting(t, r)
}
