package tcasr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// Caps is what a model can do, as transcribe.cpp reports it.
type Caps struct {
	Arch       string   `json:"arch"`         // "whisper", "qwen3_asr", ...
	Streaming  bool     `json:"streaming"`    // text while the audio arrives
	Detect     bool     `json:"detect"`       // names the language it hears
	MaxAudioMS int64    `json:"max_audio_ms"` // longest piece, 0: no limit
	Languages  []string `json:"languages"`    // empty: the model does not say
	// Live: the helper can also run the model in stream mode, in one language
	// (TinyASR; a helper from before that does not say so).
	Live bool `json:"live"`

	IsCaps bool `json:"caps"`
}

// probeTimeout bounds the helper's "caps" run, which only maps the model file.
const probeTimeout = time.Minute

// Probe asks the helper what model can do. known is false for a helper from
// before the question existed; such a helper only ever ran streaming models.
func Probe(ctx context.Context, model string) (c Caps, known bool, err error) {
	bin, err := FindHelper()
	if err != nil {
		return Caps{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var stderr limitedTail
	cmd := exec.CommandContext(ctx, bin, "caps", model)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 2 {
			return Caps{}, false, nil // prints its usage: no "caps" yet
		}
		return Caps{}, false, fmt.Errorf("asr helper cannot read %s: %w: %s", model, err, stderr.String())
	}
	line := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(line, '\n'); i >= 0 {
		line = line[i+1:]
	}
	if err := json.Unmarshal(line, &c); err != nil || !c.IsCaps {
		return Caps{}, false, fmt.Errorf("asr helper gave no capabilities for %s", model)
	}
	return c, true, nil
}

// limitedTail keeps the last bytes of what a process wrote, for an error text.
type limitedTail struct{ b []byte }

func (l *limitedTail) Write(p []byte) (int, error) {
	const keep = 400
	l.b = append(l.b, p...)
	if len(l.b) > keep {
		l.b = l.b[len(l.b)-keep:]
	}
	return len(p), nil
}

func (l *limitedTail) String() string { return strings.TrimSpace(string(l.b)) }

// archTinyASR is what the helper calls a directory of TinyASR language packs.
const archTinyASR = "tinyasr"

// Open loads a GGUF model or the TinyASR packs behind the helper and returns the engine that suits
// it: the streaming Engine for a model that streams (text while the speaker
// talks), otherwise an engine that cuts audio into pieces at pauses and has
// the helper transcribe each piece - Whisper, Qwen3-ASR and every other
// transcribe.cpp model that takes a whole utterance, and TinyASR, which also
// streams live audio when it is told the language.
func Open(model string) (core.Transcriber, error) {
	if _, err := os.Stat(model); err != nil {
		return nil, fmt.Errorf("tc backend: model %s: %w", model, err)
	}
	caps, known, err := Probe(context.Background(), model)
	if err != nil {
		return nil, err
	}
	if !known || caps.Streaming {
		return NewEngine(model)
	}
	// The language goes with every piece, so the helper starts without one.
	ref, err := NewRefiner(model, "auto")
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	knows := func(lang string) (bool, []string) {
		mu.Lock()
		defer mu.Unlock()
		if lang == "" || len(caps.Languages) == 0 || slices.Contains(caps.Languages, lang) {
			return true, nil
		}
		// A language pack may have been added since.
		if caps.Arch == archTinyASR {
			if now, ok, err := Probe(context.Background(), model); err == nil && ok {
				caps = now
			}
		}
		return slices.Contains(caps.Languages, lang), caps.Languages
	}
	// refuse is the error for a language the model does not have.
	refuse := func(lang string) error {
		ok, known := knows(lang)
		if ok {
			return nil
		}
		detail := "the model knows " + strings.Join(known, ", ")
		if caps.Arch == archTinyASR {
			detail = missingPack(lang)
		}
		return &remote.UnsupportedLanguageError{Language: lang, Detail: detail, Local: true}
	}
	piece := func(ctx context.Context, pcm []int16, lang string) (string, string, error) {
		if err := refuse(lang); err != nil {
			return "", "", err
		}
		return ref.RefineLang(ctx, pcm, lang)
	}
	eng := remote.NewPieces(piece, ref.Close)
	if caps.Arch == archTinyASR {
		// Without this a recording in another language would be written down in
		// one the packs have: fluent, and wrong.
		eng.SetRecordingCheck(func(ctx context.Context, pcm []int16) error {
			lang, err := ref.MissingLanguage(ctx, pcm)
			if err != nil || lang == "" {
				return nil // the pieces report a helper that does not work
			}
			return &remote.UnsupportedLanguageError{Language: lang, Detail: missingPack(lang), Local: true, Heard: true}
		})
	}
	if caps.Live {
		eng.SetLive(func(lang string) (core.LiveStream, error) {
			if err := refuse(lang); err != nil {
				return nil, err
			}
			return newTinyStream(model, lang)
		})
	}
	return eng, nil
}

// missingPack says how to get a language that no installed pack has.
func missingPack(lang string) string {
	if m, found := config.TinyASRPackFor(lang); found {
		return "no installed language pack has it; get it with: gleann-plugin-sound models download " + m.Name
	}
	return "TinyASR has no language pack for it; use a Whisper model"
}
