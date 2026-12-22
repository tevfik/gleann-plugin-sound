package pipeline

import (
	"context"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// ctxTranscriber answers only while its context is alive, as the engines do.
type ctxTranscriber struct{ mockTranscriber }

func (c *ctxTranscriber) TranscribeStream(ctx context.Context, _ []int16) (string, error) {
	return "last words", ctx.Err()
}

// Ctrl+C ends the session's context; what was heard until then still comes out.
func TestStreamingFlushAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	audio := make(chan []int16)
	go func() {
		audio <- make([]int16, SampleRate)
		cancel()
	}()
	var got []string
	p := NewStreamingPipeline(&ctxTranscriber{}, nil, Config{WindowSizeSec: 3, StepSizeSec: 2})
	_ = p.Run(ctx, audio, func(r core.StreamResult) { got = append(got, r.Text) })
	if len(got) != 1 || got[0] != "last words" {
		t.Errorf("results %q, want the last words", got)
	}
}
