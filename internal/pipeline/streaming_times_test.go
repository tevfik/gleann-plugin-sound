package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

type countingTranscriber struct {
	core.StreamingTranscriber
	n int
}

func (c *countingTranscriber) TranscribeWindow(context.Context, []int16, string) (core.StreamResult, string, error) {
	c.n++
	return core.StreamResult{Text: fmt.Sprintf("word%d other%d", c.n, c.n)}, "", nil
}
func (c *countingTranscriber) TranscribeStream(context.Context, []int16) (string, error) {
	return "the last words", nil
}
func (c *countingTranscriber) ResetStream() {}

// The windows overlap, the results do not: each one covers the audio its
// window added, and the last one ends where the audio ends.
func TestStreamingPipeline_ResultTimesDoNotOverlap(t *testing.T) {
	ch := make(chan []int16, 4096)
	for _, c := range split(tone(10500)) {
		ch <- c
	}
	close(ch)
	p := NewStreamingPipeline(&countingTranscriber{}, loudVAD{}, DefaultConfig())
	var end time.Duration
	n := 0
	if err := p.Run(context.Background(), ch, func(r core.StreamResult) {
		n++
		if r.Start != end {
			t.Errorf("window %d starts at %v, the one before ended at %v", r.WindowSeq, r.Start, end)
		}
		end = r.End
	}); err != nil {
		t.Fatal(err)
	}
	if n != 4 || end != 10500*time.Millisecond {
		t.Errorf("%d results up to %v, want 4 up to 10.5s", n, end)
	}
}
