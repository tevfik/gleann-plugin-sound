package tcasr

import (
	"context"
	"errors"
	"testing"
	"time"
)

// shortCallLimit makes a silent helper count as hung after d.
func shortCallLimit(t *testing.T, d time.Duration) {
	t.Helper()
	old := helperCallBase
	helperCallBase = d
	t.Cleanup(func() { helperCallBase = old })
}

// within fails the test when fn takes longer than d.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s still blocked after %v", what, d)
	}
}

// A helper that is alive but never answers must not hold its callers past
// their contexts, nor Close.
func TestSilentHelperReleasesCallersAndClose(t *testing.T) {
	helperFake(t)
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "60000")
	r, err := NewRefiner(helperModel(t), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for i := range 2 { // the second waits for its turn behind the first
		within(t, 5*time.Second, "Refine", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if _, err := r.Refine(ctx, pcm3()); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("call %d: %v, want the context's error", i, err)
			}
		})
	}
	within(t, 5*time.Second, "Close", func() { _ = r.Close() })
}

// A caller that gives up does not cost the others the loaded model: the late
// reply is dropped and the next call gets its own.
func TestAbandonedCallKeepsTheHelper(t *testing.T) {
	helperFake(t)
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "400")
	r, err := NewRefiner(helperModel(t), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	before := r.sup.h
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := r.Refine(ctx, pcm3()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if text, err := r.Refine(context.Background(), pcm3()); err != nil || text != "ok" {
		t.Fatalf("next call: %q, %v", text, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.h != before {
		t.Error("the helper was replaced")
	}
}

// A hung helper is killed at the call limit and replaced, also when its caller
// has no deadline of its own (the refinement of a live session).
func TestHungHelperIsReplaced(t *testing.T) {
	shortCallLimit(t, 300*time.Millisecond)
	helperFake(t)
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "60000")
	r, err := NewRefiner(helperModel(t), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	fastSup(r.sup)
	hung := r.sup.h
	t.Setenv("GLEANN_TEST_HELPER_DELAY_MS", "0") // the replacement answers
	within(t, 20*time.Second, "Refine", func() {
		if text, err := r.Refine(context.Background(), pcm3()); err != nil || text != "ok" {
			t.Errorf("after the replacement: %q, %v", text, err)
		}
	})
	if gone, _ := hung.died(); !gone {
		t.Error("the hung process is still there")
	}
}
