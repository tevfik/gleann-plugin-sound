package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// strictStream refuses work under an ended context, like the real backends.
type strictStream struct {
	fakeStream
	onAccept func()
}

func (s *strictStream) Accept(ctx context.Context, pcm []int16) (core.LiveUpdate, error) {
	if s.onAccept != nil {
		s.onAccept()
	}
	if err := ctx.Err(); err != nil {
		return core.LiveUpdate{}, err
	}
	return s.fakeStream.Accept(ctx, pcm)
}

func (s *strictStream) Flush(ctx context.Context) (core.LiveUpdate, error) {
	if err := ctx.Err(); err != nil {
		return core.LiveUpdate{}, err
	}
	return s.fakeStream.Flush(ctx)
}

// Stopping while audio is still arriving (Ctrl+C during speech) must release
// the words heard so far and end with the bare context error.
func TestRunLive_CancelWithAudioWaitingKeepsTheLastWords(t *testing.T) {
	for _, at := range []int{20, 59} { // mid-utterance, and just before the endpoint
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		st := &strictStream{onAccept: func() {
			if n++; n == at {
				cancel()
			}
		}}
		ch := make(chan []int16, 4096)
		for _, c := range split(append(tone(1200), quiet(3000)...)) {
			ch <- c
		}
		var evs []LiveEvent
		err := RunLive(ctx, st, loudVAD{}, ch, DefaultLiveConfig(), func(e LiveEvent) { evs = append(evs, e) })
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "transcription") {
			t.Errorf("cancel at buffer %d: err = %v, want context.Canceled", at, err)
		}
		if f := finals(evs); len(f) != 1 || f[0].Text == "" {
			t.Errorf("cancel at buffer %d: finals = %+v, want the words heard so far", at, f)
		}
	}
}

// The clock of a session that has been listening for more than a week.
func TestSampleTimeOfALongSession(t *testing.T) {
	const days = 10 * 24 * time.Hour
	if got := sampleTime(int(days/time.Second)*SampleRate + SampleRate/2); got != days+500*time.Millisecond {
		t.Errorf("sampleTime = %v, want %v", got, days+500*time.Millisecond)
	}
}
