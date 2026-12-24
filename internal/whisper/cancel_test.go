//go:build whisper

package whisper_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/whisper"
)

// testEngine loads the weightless model that whisper.cpp ships for its own
// tests ($WHISPER_DIR/models): its output means nothing, but it computes like a
// real one.
func testEngine(t *testing.T) *whisper.Engine {
	t.Helper()
	dir := os.Getenv("WHISPER_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, "whisper.cpp")
	}
	model := filepath.Join(dir, "models", "for-tests-ggml-tiny.bin")
	if _, err := os.Stat(model); err != nil {
		t.Skipf("no whisper.cpp test model (set WHISPER_DIR): %v", err)
	}
	e, err := whisper.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	e.SetLanguage("en")
	return e
}

func TestInferenceStopsWithContext(t *testing.T) {
	e := testEngine(t)
	pcm := make([]int16, 16000*60*10)
	for i := range pcm {
		pcm[i] = int16(i * 7919 % 8000)
	}
	start := time.Now()
	if _, err := e.TranscribeStreamSegments(context.Background(), pcm); err != nil {
		t.Fatal(err)
	}
	whole := time.Since(start)

	ctx, cancel := context.WithTimeout(context.Background(), whole/10)
	defer cancel()
	start = time.Now()
	_, err := e.TranscribeStreamSegments(ctx, pcm)
	took := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the context's", err)
	}
	t.Logf("whole run %v, cancelled at a tenth of it: %v", whole, took)
	if took > whole/2 {
		t.Errorf("inference went on for %v after its context ended at %v (a whole run takes %v)", took, whole/10, whole)
	}
	// The engine is still usable afterwards.
	if _, err := e.TranscribeStreamSegments(context.Background(), pcm[:16000]); err != nil {
		t.Errorf("next call: %v", err)
	}
}

func TestClosedEngineAnswersAnError(t *testing.T) {
	e := testEngine(t)
	_ = e.Close()
	pcm := make([]int16, 16000)
	if _, err := e.TranscribeStreamSegments(context.Background(), pcm); err == nil {
		t.Error("TranscribeStreamSegments worked on a closed engine")
	}
	if _, _, err := e.TranscribeWindow(context.Background(), pcm, ""); err == nil {
		t.Error("TranscribeWindow worked on a closed engine")
	}
	if _, err := e.DetectLanguage(context.Background(), pcm, []string{"en"}); err == nil {
		t.Error("DetectLanguage worked on a closed engine")
	}
}

// A /convert asks for this before it queues, where a client that leaves is
// noticed; waiting here for the file in progress would hide that.
func TestPerRequestLanguageDoesNotWaitForInference(t *testing.T) {
	e := testEngine(t)
	pcm := make([]int16, 16000*60*20)
	for i := range pcm {
		pcm[i] = int16(i * 7919 % 8000)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.TranscribeStreamSegments(ctx, pcm)
		done <- err
	}()
	time.Sleep(200 * time.Millisecond) // the inference holds the engine now
	multi := e.PerRequestLanguage()
	select {
	case err := <-done:
		t.Errorf("answered only after the transcription ended (%v)", err)
	default:
		cancel()
		<-done
	}
	if !multi {
		t.Error("the multilingual test model takes no language per call")
	}
}

func TestTheLanguageUsedIsReported(t *testing.T) {
	e := testEngine(t)
	pcm := make([]int16, 16000*2)
	for i := range pcm {
		pcm[i] = int16(i * 7919 % 8000)
	}
	ctx, rep := core.WithFileReport(context.Background())
	if _, err := e.TranscribeSegmentsLang(ctx, pcm, "tr"); err != nil || rep.Language() != "tr" {
		t.Errorf("forced: %q, %v", rep.Language(), err)
	}
	for _, auto := range []string{"", "auto"} {
		ctx, rep = core.WithFileReport(context.Background())
		_, err := e.TranscribeSegmentsLang(ctx, pcm, auto)
		if l := rep.Language(); err != nil || l == "" || l == "auto" {
			t.Errorf("detected with %q: %q, %v", auto, l, err)
		}
	}
}
