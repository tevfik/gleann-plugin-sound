package tcasr

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// Refiner re-transcribes finished utterances with an offline model (Qwen3-ASR),
// which is markedly more accurate than the streaming model but cannot run live.
//
// It is one supervised helper process: a death is reaped and restarted, and
// while that is happening callers get core.ErrRefinerUnavailable instead of a
// dead pipe, /health reports "restarting" or "down", and /convert answers 503
// with a Retry-After. The supervision state is what makes "is the refiner
// usable?" answerable without asking it to transcribe something.
type Refiner struct {
	supervisor
	// sup is an alias for the embedded supervisor, so a caller that holds a
	// *supervisor and one that holds the Refiner see the same state.
	sup  *supervisor
	once sync.Once // guards Close
}

var (
	_ core.Refiner       = (*Refiner)(nil)
	_ core.RefinerHealth = (*Refiner)(nil)
)

// NewRefiner loads an offline GGUF model (e.g. Qwen3-ASR-1.7B-Q8_0.gguf).
// lang is a code like "tr" or "auto". The helper is started here, so a model
// that cannot be loaded is reported to whoever asked for the refiner, rather
// than surfacing on the first utterance that needs one.
func NewRefiner(model, lang string) (*Refiner, error) {
	if _, err := os.Stat(model); err != nil {
		return nil, fmt.Errorf("refiner model %s: %w", model, err)
	}
	r := new(Refiner)
	r.sup = &r.supervisor
	r.mode, r.model, r.lang, r.attRight = "offline", model, offlineLang(lang), -1
	if err := r.sup.start(); err != nil {
		return nil, err
	}
	return r, nil
}

// offlineLang: Qwen3-ASR takes one plain code ("tr"), not a locale tag; it
// hears the language itself when several are given.
func offlineLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if strings.EqualFold(lang, "auto") || strings.Contains(lang, ",") {
		return ""
	}
	if i := strings.IndexByte(lang, '-'); i > 0 {
		lang = lang[:i]
	}
	return strings.ToLower(lang)
}

// Refine re-transcribes a finished utterance. A helper that died is restarted
// by the supervision; the call that ran into the death waits its retry window
// and is retried once on the replacement, and if there is no replacement by
// then the answer is ErrRefinerUnavailable.
//
// There is no minimum length here on purpose: the pipeline only refines turns
// of half a second or more (pipeline guards it), and what an utterance is too
// short to be worth re-hearing is the model's call, not a sample count baked
// next to the transport.
func (r *Refiner) Refine(ctx context.Context, pcm []int16) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rep, err := r.sup.call(ctx, 'T', pcm)
	if err != nil {
		return "", err
	}
	noteCut(rep, pcm)
	return rep.text(), nil
}

// noteCut logs a decode that stopped early (reply.Cut). The piece keeps the
// text it had until then, so the recording goes on; only the length of the
// piece is logged, never what was said.
func noteCut(rep reply, pcm []int16) {
	if rep.Cut != "" {
		log.Printf("[tcasr] the model stopped early on a piece of %.1f s (%s): the text up to there is kept",
			float64(len(pcm))/16000, rep.Cut)
	}
}

// RefineLang is Refine in lang for this piece only ("": the model decides, when
// it can). heard is the language the model named for the piece, "" when it
// named none. A helper from before per-piece languages uses the language it
// was started with.
func (r *Refiner) RefineLang(ctx context.Context, pcm []int16, lang string) (text, heard string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	rep, err := r.sup.callLang(ctx, lang, pcm)
	if err != nil {
		return "", "", err
	}
	noteCut(rep, pcm)
	return rep.text(), rep.Language, nil
}

// MissingLanguage returns the language of pcm when the model does not have it,
// "" when it does or the helper cannot tell (only TinyASR can, whose languages
// are the installed packs).
func (r *Refiner) MissingLanguage(ctx context.Context, pcm []int16) (string, error) {
	rep, err := r.sup.callLang(ctx, "", pcm)
	return rep.Missing, err
}

// SetIdleExit stops the helper after d without a Refine call and starts it
// again on the next one, which then waits for the model to load (0, the
// default: the helper stays up). Stopping it gives back everything it holds:
// the model mapping and the memory inference allocated, which a running
// helper keeps. The stop is not a failure: no restart runs, Status reports
// "idle", and /health stays healthy.
func (r *Refiner) SetIdleExit(d time.Duration) { r.sup.setIdleExit(d) }

// Status is "off", "up", "restarting", "down", "idle" or "idle-failed" for
// /health. "idle-failed" is an idle (stopped) helper whose last start failed:
// requests are refused with ErrRefinerUnavailable and a RetryAfter until a
// back-off (30 s, doubling to 10 minutes) has run out; a start that works
// clears it.
func (r *Refiner) Status() string { return r.sup.status() }

// RetryAfter is the seconds a refused /convert should tell the caller to
// wait; it is the supervision's own back-off, not a made-up number.
func (r *Refiner) RetryAfter() int { return r.sup.retryAfter() }

// Alive reports whether the sidecar process is up right now: false while it
// is restarting, down, or stopped for being idle (a healthy state; use Status
// to tell them apart). It never waits on the helper's mutex during a long
// Refine (it reads the supervisor's state).
func (r *Refiner) Alive() bool { return r.sup.status() == stateUp }

func (r *Refiner) Close() error {
	var err error
	r.once.Do(func() { err = r.sup.close() })
	return err
}
