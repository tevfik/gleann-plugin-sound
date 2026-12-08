package httpserver

import (
	"errors"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

func TestGetEngineCachesFailure(t *testing.T) {
	calls := 0
	s := New(func() (core.Transcriber, error) { calls++; return nil, errors.New("down") }, "", 0)
	clock := time.Unix(1000, 0)
	s.now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		if _, err := s.getEngine(); err == nil {
			t.Fatal("no error")
		}
	}
	if calls != 1 {
		t.Fatalf("factory called %d times within the window", calls)
	}
	clock = clock.Add(engineRetryAfter + time.Second)
	_, _ = s.getEngine()
	if calls != 2 {
		t.Fatalf("no retry after the window: %d", calls)
	}
}
