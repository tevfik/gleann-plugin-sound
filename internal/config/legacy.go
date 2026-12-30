package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Three engines no longer exist: whisper.cpp ("whisper", GGML files),
// Whisper on ONNX Runtime ("onnx") and Nemotron on ONNX Runtime ("nemotron").
// The same models run as GGUF in the gleann-asr-helper sidecar (backend "tc").
// This file is what an installation from before needs: which model replaces
// the one its sound.json names, and what to tell the user.

// RemovedBackend reports whether name is a backend that no longer exists.
func RemovedBackend(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "whisper", "onnx", "nemotron":
		return true
	}
	return false
}

// Successor returns the catalog model that replaces a model file of a removed
// engine: the same Whisper size as GGUF (an English-only model gets the
// multilingual one of its size, a large one large-v3-turbo), and the GGUF
// Nemotron for the ONNX one. ok is false for every other path, also for a
// file with such a name that is not one of the catalog's sizes.
func Successor(model string) (m WhisperModel, ok bool) {
	base := strings.ToLower(filepath.Base(strings.TrimRight(model, `/\`)))
	var size string
	switch {
	case base == "nemotron-3.5-asr-int4-onnx":
		return catalogModel("nemotron-3.5-asr-q8-gguf")
	case strings.HasPrefix(base, "ggml-") && strings.HasSuffix(base, ".bin"):
		// ggml-<size>[.en][-q5_1].bin
		size, _, _ = strings.Cut(strings.TrimSuffix(strings.TrimPrefix(base, "ggml-"), ".bin"), "-q")
	case strings.HasPrefix(base, "whisper-") && strings.HasSuffix(base, "-onnx"):
		size = strings.TrimSuffix(strings.TrimPrefix(base, "whisper-"), "-onnx")
	default:
		return WhisperModel{}, false
	}
	size = strings.TrimSuffix(size, ".en")
	switch {
	case size == "tiny", size == "base", size == "small", size == "medium":
		return catalogModel("whisper-" + size + "-q8-gguf")
	case size == "large" || strings.HasPrefix(size, "large-"):
		return catalogModel("whisper-large-v3-turbo-q8-gguf")
	}
	return WhisperModel{}, false
}

// catalogModel is the catalog entry with this id.
func catalogModel(id string) (WhisperModel, bool) {
	for _, m := range AllAvailableModels() {
		if m.Name == id {
			return m, true
		}
	}
	return WhisperModel{}, false
}

// Engine is what Resolve decided: the model and backend to run, and what the
// user should read about it ("" when the settings were used as they are).
type Engine struct {
	Model, Backend string
	Note           string
}

// Resolve turns a model and a backend, as sound.json or the flags name them,
// into what this version can run. Settings of a removed engine are mapped to
// the tc backend and the model's successor; the settings file is not changed.
// When the successor is not installed yet the error says how to get it:
// nothing is downloaded without being asked. The openai backend names its
// model on the server, so its settings pass through.
func Resolve(model, backend string) (Engine, error) {
	if backend == "openai" {
		return Engine{Model: model, Backend: backend}, nil
	}
	e := Engine{Model: model, Backend: backend}
	if RemovedBackend(backend) {
		e.Backend = DefaultBackend
		e.Note = fmt.Sprintf("the %q backend no longer exists; using %q", backend, DefaultBackend)
	}
	succ, legacy := Successor(model)
	switch {
	case legacy && !IsModelDownloaded(succ.FileName):
		return Engine{}, fmt.Errorf("%s belongs to an engine that no longer exists (whisper.cpp and the ONNX engines); "+
			"models now run as GGUF in gleann-asr-helper. Get its replacement with:\n  gleann-plugin-sound models download %s\n"+
			"It is used automatically afterwards; the old file is not touched and may be deleted", filepath.Base(model), succ.Name)
	case legacy:
		e.Model, e.Backend = ModelPath(succ.FileName), DefaultBackend
		e.Note = fmt.Sprintf("%s belongs to an engine that no longer exists; using %s instead", filepath.Base(model), succ.FileName)
	case model != "" && !strings.HasSuffix(strings.ToLower(model), ".gguf") && !IsTinyASR(model):
		return Engine{}, fmt.Errorf("%s is not a GGUF file: local models run in gleann-asr-helper, which loads GGUF "+
			"and TinyASR language packs (see 'gleann-plugin-sound models list')", model)
	}
	return e, nil
}
