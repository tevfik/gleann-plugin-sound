package pipeline

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// What a person says is in no log line, neither when a window repeats the one before nor when it is filtered.
func TestLogHasNoSpokenWords(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	for text, line := range map[string]string{
		"the secret word is marzipan":                      "same as previous",
		strings.TrimSpace(strings.Repeat("marzipan ", 20)): "filtered",
	} {
		buf.Reset()
		audio := make(chan []int16, 1)
		audio <- make([]int16, 2*SampleRate)
		close(audio)
		p := NewStreamingPipeline(&mockTranscriber{results: []string{text, text, text, text}}, &mockVAD{},
			Config{WindowSizeSec: 1, StepSizeSec: 0.5, MinSpeechSec: 0.01})
		_ = p.Run(context.Background(), audio, func(core.StreamResult) {})
		if got := buf.String(); strings.Contains(got, "marzipan") || !strings.Contains(got, line) || !strings.Contains(got, "characters)") {
			t.Errorf("%s: %s", line, got)
		}
	}
}
