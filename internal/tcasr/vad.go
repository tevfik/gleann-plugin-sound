package tcasr

import (
	"context"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
)

// VADModelFile is the Silero VAD model as GGUF, in ~/.gleann/models.
const VADModelFile = "silero-vad-v6.2-F32.gguf"

// vadCallLimit bounds one question to the helper. A frame takes a fraction of
// a millisecond; a helper that needs this long is not coming back, and the
// caller may be the audio capture, which cannot wait.
const vadCallLimit = 2 * time.Second

// The thresholds of the ONNX Silero detector (audio.SileroVAD): speech starts
// at enter and ends below exit, so a wavering frame does not cut a word.
const (
	vadEnter = 0.5
	vadExit  = 0.35
)

func init() { audio.RegisterHelperVAD(openVAD) }

// openVAD is what audio.OpenVAD tries first: Silero VAD in the helper, when
// the model ($GLEANN_SILERO_VAD naming a .gguf, else ~/.gleann/models) and
// the helper are there.
func openVAD() (core.VADProvider, func(), bool) {
	model := datadir.Path("models", VADModelFile)
	if p := os.Getenv("GLEANN_SILERO_VAD"); p != "" {
		if !strings.HasSuffix(p, ".gguf") {
			return nil, nil, false // an ONNX model: not ours
		}
		model = p
	}
	if _, err := os.Stat(model); err != nil {
		return nil, nil, false
	}
	v, err := NewVAD(model)
	if err != nil {
		log.Printf("[vad] silero in the helper is unavailable (%v)", err)
		return nil, nil, false
	}
	return v, func() { _ = v.Close() }, true
}

// VAD is Silero VAD running in a helper process (transcribe.cpp). The helper
// keeps the model's state; audio is fed as it comes and every finished frame
// (32 ms) moves the decision. If the helper dies or stops answering, the
// energy detector takes over for the rest of this VAD's life: a detector must
// always answer.
type VAD struct {
	mu        sync.Mutex
	h         *helper // nil once the helper is gone
	triggered bool
	energy    *audio.VAD
}

var _ core.VADProvider = (*VAD)(nil)

// NewVAD starts a helper with the Silero VAD model at model.
func NewVAD(model string) (*VAD, error) {
	h, err := startHelper("vad", model, "-", -1)
	if err != nil {
		return nil, err
	}
	return &VAD{h: h, energy: audio.DefaultVAD()}, nil
}

// IsSpeech feeds pcm (16 kHz mono) and reports whether speech is going on.
// Audio short of a frame waits in the helper for the next call.
func (v *VAD) IsSpeech(pcm []int16) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.h == nil {
		return v.energy.IsSpeech(pcm)
	}
	r, err := v.ask('V', pcm)
	if err != nil {
		v.giveUp(err)
		return v.energy.IsSpeech(pcm)
	}
	for _, p := range r.Probs {
		if !v.triggered && p >= vadEnter {
			v.triggered = true
		} else if v.triggered && p < vadExit {
			v.triggered = false
		}
	}
	return v.triggered
}

// Reset forgets the audio heard so far.
func (v *VAD) Reset() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.triggered = false
	v.energy.Reset()
	if v.h == nil {
		return
	}
	if _, err := v.ask('R', nil); err != nil {
		v.giveUp(err)
	}
}

// Close ends the helper.
func (v *VAD) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.h == nil {
		return nil
	}
	h := v.h
	v.h = nil
	return h.close()
}

func (v *VAD) ask(op byte, pcm []int16) (reply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), vadCallLimit)
	defer cancel()
	return v.h.call(ctx, op, pcm)
}

// giveUp ends a helper that failed and leaves the energy detector in charge.
// v.mu is held.
func (v *VAD) giveUp(err error) {
	log.Printf("[vad] silero helper failed (%v); using the energy detector", err)
	_ = v.h.close()
	v.h = nil
}
