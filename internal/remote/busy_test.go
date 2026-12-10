package remote

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// busyServer answers 503 (with retryAfter, when set) to the first busy
// requests and {"text":"ok"} afterwards; it keeps every body it got.
type busyServer struct {
	mu         sync.Mutex
	busy       int
	status     int
	retryAfter string
	bodies     [][]byte
}

func (b *busyServer) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.bodies = append(b.bodies, data)
		n := len(b.bodies)
		b.mu.Unlock()
		if n <= b.busy {
			if b.retryAfter != "" {
				w.Header().Set("Retry-After", b.retryAfter)
			}
			status := b.status
			if status == 0 {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, "busy", status)
			return
		}
		_, _ = io.WriteString(w, `{"text":"ok"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (b *busyServer) calls() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bodies
}

func TestBusyServerIsAskedAgainWithTheSameBody(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		b := &busyServer{busy: 2, status: status}
		e := newEngine(t, Options{URL: b.start(t).URL, Model: "m", BusyWait: 10 * time.Second})
		text, err := e.Refine(context.Background(), make([]int16, sampleRate))
		if err != nil || text != "ok" {
			t.Fatalf("%d: %q, %v", status, text, err)
		}
		calls := b.calls()
		if len(calls) != 3 {
			t.Fatalf("%d: %d requests, want 3", status, len(calls))
		}
		if !bytes.Equal(calls[0], calls[2]) || len(calls[0]) < 2*sampleRate {
			t.Errorf("%d: the retry did not send the same body (%d and %d bytes)", status, len(calls[0]), len(calls[2]))
		}
	}
}

func TestBusyServerWithoutBusyWaitFailsAtOnce(t *testing.T) {
	b := &busyServer{busy: 1}
	e := newEngine(t, Options{URL: b.start(t).URL, Model: "m"})
	_, err := e.Refine(context.Background(), make([]int16, sampleRate))
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v, want the 503", err)
	}
	if n := len(b.calls()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestBusyWaitHasALimit(t *testing.T) {
	b := &busyServer{busy: 1000}
	e := newEngine(t, Options{URL: b.start(t).URL, Model: "m", BusyWait: 1200 * time.Millisecond})
	start := time.Now()
	_, err := e.Refine(context.Background(), make([]int16, sampleRate))
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v, want the last 503", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("gave up after %s", d)
	}
	if n := len(b.calls()); n < 2 || n > 4 {
		t.Errorf("%d requests in 1.2 s at 0.5 s apart", n)
	}
}

func TestBusyWaitHonoursRetryAfterAndItsCap(t *testing.T) {
	b := &busyServer{busy: 1, retryAfter: "1"}
	e := newEngine(t, Options{URL: b.start(t).URL, Model: "m", BusyWait: 5 * time.Second})
	start := time.Now()
	if _, err := e.Refine(context.Background(), make([]int16, sampleRate)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Errorf("Retry-After 1 waited only %s", d)
	}
	// A Retry-After beyond the remaining wait ends the attempts at once.
	b2 := &busyServer{busy: 1, retryAfter: "3600"}
	e2 := newEngine(t, Options{URL: b2.start(t).URL, Model: "m", BusyWait: 2 * time.Second})
	start = time.Now()
	if _, err := e2.Refine(context.Background(), make([]int16, sampleRate)); err == nil {
		t.Fatal("no error")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("waited %s past the limit", d)
	}
}

func TestBusyWaitStopsWithTheContext(t *testing.T) {
	b := &busyServer{busy: 1000}
	e := newEngine(t, Options{URL: b.start(t).URL, Model: "m", BusyWait: time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.Refine(ctx, make([]int16, sampleRate))
	if err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stopped after %s", d)
	}
}

func TestBusyWaitFromTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want time.Duration
	}{{"", 0}, {"0", 0}, {"2m", 2 * time.Minute}, {"soon", 0}} {
		t.Setenv(EnvBusyWait, tc.env)
		if got := Resolve(nil, "", "").BusyWait; got != tc.want {
			t.Errorf("%s=%q: %s, want %s", EnvBusyWait, tc.env, got, tc.want)
		}
	}
}
