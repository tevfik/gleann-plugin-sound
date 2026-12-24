//go:build whisper
// +build whisper

// Package whisper provides the CGO-backed Whisper transcription engine.
//
// This file is compiled ONLY when the "whisper" build tag is set.  When
// building without the tag, the stub in stub.go is used instead.
//
// The implementation wraps the whisper.cpp Go bindings and ensures all memory
// allocated through CGO is properly freed.
//
// Build requirements:
//   - whisper.cpp must be built as a shared or static library
//   - Set WHISPER_DIR to the whisper.cpp source/install directory
//   - The Makefile passes CGO_CFLAGS and CGO_LDFLAGS via environment variables;
//     do NOT duplicate those directives here.
package whisper

/*
#include "whisper.h"
#include "ggml.h"
#include <stdlib.h>

// gleann_abort is whisper's abort callback: data points to an int that is set
// when the Go context ends.
static bool gleann_abort(void * data) {
    return __atomic_load_n((int *) data, __ATOMIC_RELAXED) != 0;
}

static void gleann_set_abort(struct whisper_full_params * params, int * flag) {
    params->abort_callback = gleann_abort;
    params->abort_callback_user_data = flag;
}

static void gleann_raise(int * flag) { __atomic_store_n(flag, 1, __ATOMIC_RELAXED); }
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// ---------------------------------------------------------------------------
// Engine — CGO whisper.cpp implementation
// ---------------------------------------------------------------------------

// Engine wraps a whisper.cpp context and exposes it through core.Transcriber
// and core.StreamingTranscriber.
//
// It is NOT safe for concurrent use; the caller must serialise calls or create
// multiple Engine instances.
type Engine struct {
	mu    sync.Mutex
	ctx   *C.struct_whisper_context
	model string
	lang  string // language code (e.g. "tr", "en"); empty = auto-detect

	// multilingual is read once at load: asking the model takes mu, which a
	// running transcription holds.
	multilingual bool

	floatBuf core.FloatBuffer

	// streamPrompt holds the previous window's transcription text for
	// context carryover in streaming mode (used as initial_prompt).
	streamPrompt string
}

// Compile-time interface checks.
var _ core.Transcriber = (*Engine)(nil)
var _ core.StreamingTranscriber = (*Engine)(nil)
var _ core.LanguageDetector = (*Engine)(nil)
var _ core.LanguageTranscriber = (*Engine)(nil)

func init() {
	core.RegisterBackend("whisper", func(model string) (core.Transcriber, error) {
		return NewEngine(model)
	})
}

// NewEngine loads the GGML model file and returns a ready-to-use Engine.
//
//	model: path to a ggml model file (e.g. "models/ggml-base.en.bin")
func NewEngine(model string) (*Engine, error) {
	cpath := C.CString(model)
	defer C.free(unsafe.Pointer(cpath))

	cparams := C.whisper_context_default_params()
	wctx := C.whisper_init_from_file_with_params(cpath, cparams)
	if wctx == nil {
		return nil, fmt.Errorf("whisper: failed to load model %q", model)
	}

	log.Printf("[whisper] model loaded: %s", model)
	return &Engine{ctx: wctx, model: model, multilingual: C.whisper_is_multilingual(wctx) != 0}, nil
}

// errClosed is returned by calls that arrive after Close, such as a request
// that was queued behind another one while the server shut down.
var errClosed = errors.New("whisper: engine is closed")

// usable reports why the engine cannot run: the caller is gone, or the model
// has been freed. The caller holds e.mu.
func (e *Engine) usable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.ctx == nil {
		return errClosed
	}
	return nil
}

// infer runs whisper_full on samples and stops soon after ctx ends (whisper
// asks the abort callback between compute steps); the error is then ctx's. The
// caller holds e.mu.
func (e *Engine) infer(ctx context.Context, params C.struct_whisper_full_params, samples []float32) error {
	flag := (*C.int)(C.calloc(1, C.sizeof_int))
	raised := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		C.gleann_raise(flag)
		close(raised)
	})
	defer func() {
		if !stop() {
			<-raised // the callback still uses the flag
		}
		C.free(unsafe.Pointer(flag))
	}()
	C.gleann_set_abort(&params, flag)
	ret := C.whisper_full(e.ctx, params, (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)))
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("whisper: inference stopped: %w", err)
	}
	if ret != 0 {
		return fmt.Errorf("whisper: inference failed (code %d)", int(ret))
	}
	return nil
}

// SetLanguage sets the language for transcription.
// Use ISO 639-1 codes (e.g. "tr", "en", "de", "fr").
// Empty string means auto-detect (default for multilingual models).
func (e *Engine) SetLanguage(lang string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lang = lang
	log.Printf("[whisper] language set to: %q", lang)
}

// DetectLanguage runs whisper's language detection on the start of the audio
// and returns the most probable of the candidate codes ("" when none is a
// language the model knows). Detection uses the first 30 seconds of the PCM it is given (the caller trims
// leading silence).
func (e *Engine) DetectLanguage(ctx context.Context, pcmData []int16, candidates []string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(pcmData) == 0 {
		return "", nil
	}
	if err := e.usable(ctx); err != nil {
		return "", err
	}
	n := len(pcmData)
	if n > 30*16000 {
		n = 30 * 16000
	}
	buf := make([]float32, n)
	for i := 0; i < n; i++ {
		buf[i] = float32(pcmData[i]) / 32768.0
	}
	nThreads := runtime.NumCPU()
	if nThreads > 16 {
		nThreads = 16
	}
	if nThreads < 1 {
		nThreads = 1
	}
	if rc := C.whisper_pcm_to_mel(e.ctx, (*C.float)(unsafe.Pointer(&buf[0])), C.int(n), C.int(nThreads)); rc != 0 {
		return "", fmt.Errorf("whisper: computing the spectrogram failed (%d)", int(rc))
	}
	probs := make([]float32, int(C.whisper_lang_max_id())+1)
	if id := C.whisper_lang_auto_detect(e.ctx, 0, C.int(nThreads), (*C.float)(unsafe.Pointer(&probs[0]))); id < 0 {
		return "", fmt.Errorf("whisper: language detection failed (%d)", int(id))
	}
	probOf := func(code string) (float32, bool) {
		cc := C.CString(code)
		defer C.free(unsafe.Pointer(cc))
		id := int(C.whisper_lang_id(cc))
		if id < 0 || id >= len(probs) {
			return 0, false
		}
		return probs[id], true
	}
	top := 0
	for i, p := range probs {
		if p > probs[top] {
			top = i
		}
	}
	// "" when no candidate passes the guards: the caller uses the first one.
	best := core.ChooseCandidate(candidates, probOf, probs[top])
	var ps []string
	for _, c := range candidates {
		cc := C.CString(c)
		if id := int(C.whisper_lang_id(cc)); id >= 0 && id < len(probs) {
			ps = append(ps, fmt.Sprintf("%s=%.3f", c, probs[id]))
		}
		C.free(unsafe.Pointer(cc))
	}
	log.Printf("[whisper] language detection among %v: %q (%s; most probable overall %s=%.3f)", candidates, best, strings.Join(ps, " "),
		C.GoString(C.whisper_lang_str(C.int(top))), probs[top])
	return best, nil
}

// TranscribeStream processes raw 16 kHz 16-bit mono PCM samples and returns
// the concatenated transcription text.
func (e *Engine) TranscribeStream(ctx context.Context, pcmData []int16) (string, error) {
	segments, err := e.TranscribeStreamSegments(ctx, pcmData)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, seg := range segments {
		sb.WriteString(seg.Text)
	}
	result := strings.TrimSpace(sb.String())

	// Final safety net: detect repetitive decoder-loop output.
	if core.IsRepetitive(result) {
		log.Printf("[whisper] repetitive output detected and discarded: %q", truncate(result, 80))
		return "", nil
	}

	return result, nil
}

// truncate shortens a string to maxLen runes, appending "…" if truncated.
func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "…"
}

// TranscribeStreamSegments processes raw PCM and returns timestamped segments.
func (e *Engine) TranscribeStreamSegments(ctx context.Context, pcmData []int16) ([]core.Segment, error) {
	return e.transcribeSegments(ctx, pcmData, nil)
}

// PerRequestLanguage reports that whisper takes the language per call. An
// English-only model (*.en.bin) has no languages to choose from, and its
// detection would give meaningless probabilities, so it reports false and the
// field is ignored. It never waits for a running transcription.
func (e *Engine) PerRequestLanguage() bool { return e.multilingual }

// usedLanguage is the code of the language the last whisper_full ran in, the
// detected one included. The caller holds e.mu.
func (e *Engine) usedLanguage() string {
	if !e.multilingual {
		return "en"
	}
	id := C.whisper_full_lang_id(e.ctx)
	if id < 0 {
		return ""
	}
	return C.GoString(C.whisper_lang_str(id))
}

// ResolveLanguage returns whisper's short code for code (a language name or a
// region form such as "pt-br" works too), or false when whisper does not know
// the language.
func (e *Engine) ResolveLanguage(code string) (string, bool) {
	try := func(c string) (string, bool) {
		cc := C.CString(c)
		defer C.free(unsafe.Pointer(cc))
		id := C.whisper_lang_id(cc)
		if id < 0 {
			return "", false
		}
		return C.GoString(C.whisper_lang_str(id)), true
	}
	if r, ok := try(code); ok {
		return r, true
	}
	if i := strings.IndexByte(code, '-'); i > 0 {
		return try(code[:i])
	}
	return "", false
}

// TranscribeSegmentsLang is TranscribeStreamSegments in lang ("" = detect)
// for this call only; the engine's own language is not touched.
func (e *Engine) TranscribeSegmentsLang(ctx context.Context, pcmData []int16, lang string) ([]core.Segment, error) {
	return e.transcribeSegments(ctx, pcmData, &lang)
}

func (e *Engine) transcribeSegments(ctx context.Context, pcmData []int16, langOverride *string) ([]core.Segment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lang := e.lang
	if langOverride != nil {
		lang = *langOverride
	}

	if len(pcmData) == 0 {
		return nil, nil
	}
	if err := e.usable(ctx); err != nil {
		return nil, err
	}

	// Convert int16 → float32 in [-1, 1] for the whisper C API.
	n := len(pcmData)
	samples := e.floatBuf.Convert(pcmData)

	// Set up default full params — "greedy" strategy is fine for short clips.
	params := C.whisper_full_default_params(C.WHISPER_SAMPLING_GREEDY)
	params.print_progress = C.bool(false)
	params.print_special = C.bool(false)
	params.print_realtime = C.bool(false)
	params.print_timestamps = C.bool(false)
	params.single_segment = C.bool(false)

	// Prevent previous transcription context from bleeding into the next one.
	params.no_context = C.bool(true)

	// Suppress blank output and non-speech tokens.
	params.suppress_blank = C.bool(true)
	params.suppress_nst = C.bool(true)

	// ── Anti-repetition / decoder loop prevention ───────────────
	// Limit max tokens per segment. Whisper's decoder can get stuck
	// repeating the same token indefinitely (e.g. "bir amca yapar" × 28).
	// For dictation clips (1-30s), 64 tokens per segment is generous.
	params.max_tokens = 64

	// Entropy threshold: if a segment's average token entropy exceeds this,
	// it's likely a decoder loop. Default is 2.4; we use a tighter 2.2.
	params.entropy_thold = 2.2

	// Log probability threshold: if average log prob < this, the segment
	// quality is too low. Default is -1.0.
	params.logprob_thold = -1.0

	// ── Speed optimisations ──────────────────────────────────────
	// Disable temperature fallback retries — run once at temp 0 and done.
	params.temperature = 0.0
	params.temperature_inc = 0.0

	// Use available CPU cores for faster inference.
	nCPU := runtime.NumCPU()
	if nCPU > 16 {
		nCPU = 16
	}
	if nCPU < 1 {
		nCPU = 1
	}
	params.n_threads = C.int(nCPU)

	// Set language if specified; otherwise auto-detect.
	if lang != "" {
		cLang := C.CString(lang)
		defer C.free(unsafe.Pointer(cLang))
		params.language = cLang
		log.Printf("[whisper] using language: %s", lang)
	} else {
		// nil language = auto-detect for multilingual models
		params.language = nil
	}

	log.Printf("[whisper] running inference on %d float samples (%.2fs)...",
		n, float64(n)/float64(audio.WhisperSampleRate))

	// Run inference.
	if err := e.infer(ctx, params, samples); err != nil {
		return nil, err
	}
	core.NoteLanguage(ctx, e.usedLanguage())

	// Collect segments, filtering out likely hallucinations.
	nSeg := int(C.whisper_full_n_segments(e.ctx))
	log.Printf("[whisper] inference complete: %d segments", nSeg)
	segments := make([]core.Segment, 0, nSeg)
	for i := 0; i < nSeg; i++ {
		t0 := int64(C.whisper_full_get_segment_t0(e.ctx, C.int(i))) * 10 // centiseconds → ms
		t1 := int64(C.whisper_full_get_segment_t1(e.ctx, C.int(i))) * 10
		text := C.GoString(C.whisper_full_get_segment_text(e.ctx, C.int(i)))
		text = strings.TrimSpace(text)

		// Skip empty or very short segments (single char / punctuation only).
		if len([]rune(text)) < 2 {
			continue
		}

		// Skip segments where whisper itself is not confident there is speech.
		noSpeechProb := float64(C.whisper_full_get_segment_no_speech_prob(e.ctx, C.int(i)))
		if noSpeechProb > 0.6 {
			log.Printf("[whisper] segment %d skipped: no_speech_prob=%.2f text=%q", i, noSpeechProb, text)
			continue
		}

		// Skip known whisper hallucination patterns (common on silence/noise).
		if core.IsHallucination(text) {
			log.Printf("[whisper] segment %d skipped: hallucination pattern text=%q", i, text)
			continue
		}

		// Skip repetitive decoder-loop output.
		if core.IsRepetitive(text) {
			log.Printf("[whisper] segment %d skipped: repetitive text=%q", i, truncate(text, 60))
			continue
		}

		segments = append(segments, core.Segment{
			Start: time.Duration(t0) * time.Millisecond,
			End:   time.Duration(t1) * time.Millisecond,
			Text:  text,
		})
	}

	return segments, nil
}

// TranscribeWindow processes a single sliding window of PCM data with context
// from the previous transcription.  The promptText carries the prior window's
// output to condition the decoder (set as initial_prompt in whisper.cpp).
//
// Returns the transcription result and the prompt text to carry forward.
func (e *Engine) TranscribeWindow(ctx context.Context, pcmData []int16, promptText string) (core.StreamResult, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(pcmData) == 0 {
		return core.StreamResult{}, promptText, nil
	}
	if err := e.usable(ctx); err != nil {
		return core.StreamResult{}, promptText, err
	}

	// Convert int16 → float32 in [-1, 1].
	n := len(pcmData)
	samples := e.floatBuf.Convert(pcmData)

	params := C.whisper_full_default_params(C.WHISPER_SAMPLING_GREEDY)
	params.print_progress = C.bool(false)
	params.print_special = C.bool(false)
	params.print_realtime = C.bool(false)
	params.print_timestamps = C.bool(false)
	params.single_segment = C.bool(false)
	params.suppress_blank = C.bool(true)
	params.suppress_nst = C.bool(true)
	params.max_tokens = 64
	params.entropy_thold = 2.2
	params.logprob_thold = -1.0
	params.temperature = 0.0
	params.temperature_inc = 0.0

	nCPU := runtime.NumCPU()
	if nCPU > 16 {
		nCPU = 16
	}
	if nCPU < 1 {
		nCPU = 1
	}
	params.n_threads = C.int(nCPU)

	// Language.
	if e.lang != "" {
		cLang := C.CString(e.lang)
		defer C.free(unsafe.Pointer(cLang))
		params.language = cLang
	} else {
		params.language = nil
	}

	// Context carryover: use previous window's text as initial prompt.
	// This conditions the decoder to continue naturally from the prior output.
	if promptText != "" {
		params.no_context = C.bool(false)
		cPrompt := C.CString(promptText)
		defer C.free(unsafe.Pointer(cPrompt))
		params.initial_prompt = cPrompt
		log.Printf("[whisper] streaming window with prompt: %q", truncate(promptText, 60))
	} else {
		params.no_context = C.bool(true)
	}

	log.Printf("[whisper] streaming window: %d samples (%.2fs)",
		n, float64(n)/float64(audio.WhisperSampleRate))

	if err := e.infer(ctx, params, samples); err != nil {
		return core.StreamResult{}, promptText, err
	}

	// Collect segments with per-segment timestamps for deduplication.
	nSeg := int(C.whisper_full_n_segments(e.ctx))
	var sb strings.Builder
	var segments []core.Segment
	for i := 0; i < nSeg; i++ {
		t0 := int64(C.whisper_full_get_segment_t0(e.ctx, C.int(i))) * 10 // centiseconds → ms
		t1 := int64(C.whisper_full_get_segment_t1(e.ctx, C.int(i))) * 10
		text := C.GoString(C.whisper_full_get_segment_text(e.ctx, C.int(i)))
		text = strings.TrimSpace(text)

		if len([]rune(text)) < 2 {
			continue
		}
		noSpeechProb := float64(C.whisper_full_get_segment_no_speech_prob(e.ctx, C.int(i)))
		if noSpeechProb > 0.6 {
			continue
		}
		if core.IsHallucination(text) || core.IsRepetitive(text) {
			continue
		}
		segments = append(segments, core.Segment{
			Start: time.Duration(t0) * time.Millisecond,
			End:   time.Duration(t1) * time.Millisecond,
			Text:  text,
		})
		if sb.Len() > 0 {
			sb.WriteString(" ")
		}
		sb.WriteString(text)
	}

	resultText := strings.TrimSpace(sb.String())
	durSec := float64(n) / float64(audio.WhisperSampleRate)

	result := core.StreamResult{
		Text:     resultText,
		Segments: segments,
		End:      time.Duration(durSec * float64(time.Second)),
	}

	// Carry forward: use the last portion of this transcription as prompt
	// for the next window.  Keep short (~50 chars) to reduce decoder bias
	// and prompt poisoning risk.
	nextPrompt := resultText
	if len(nextPrompt) > 50 {
		nextPrompt = nextPrompt[len(nextPrompt)-50:]
		// Trim to word boundary.
		if idx := strings.Index(nextPrompt, " "); idx >= 0 {
			nextPrompt = nextPrompt[idx+1:]
		}
	}

	return result, nextPrompt, nil
}

// ResetStream clears accumulated streaming context.
func (e *Engine) ResetStream() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.streamPrompt = ""
	log.Println("[whisper] stream context reset")
}

// TranscribeFile transcribes an audio/video file by first converting it to
// 16 kHz mono WAV via ffmpeg, then running Whisper on the resulting PCM.
func (e *Engine) TranscribeFile(ctx context.Context, filepath string) ([]core.Segment, error) {
	// Shared decoder: honours the duration cap carried by ctx (core.WithMaxDecode).
	pcm, err := core.DecodeFile(ctx, filepath)
	if err != nil {
		return nil, fmt.Errorf("whisper: %w", err)
	}

	return e.TranscribeStreamSegments(ctx, pcm)
}

// Close releases the whisper.cpp context and frees all associated memory.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.ctx != nil {
		C.whisper_free(e.ctx)
		e.ctx = nil
		log.Println("[whisper] engine closed")
	}
	return nil
}
