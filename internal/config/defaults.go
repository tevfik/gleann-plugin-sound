package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
)

// WhisperFallbackName is the speech model for languages TinyASR has no pack
// for. It is multilingual: an English-only model turns other languages into
// invented English text instead of failing.
const WhisperFallbackName = "whisper-base-q8-gguf"

// DefaultBackend runs a local model in the gleann-asr-helper sidecar.
const DefaultBackend = "tc"

// SystemLanguage returns the language code of the locale environment ("tr" for
// tr_TR.UTF-8), "" when it names none.
func SystemLanguage() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(os.Getenv(k))
		if v == "" {
			continue
		}
		if i := strings.IndexAny(v, "_.@"); i >= 0 {
			v = v[:i]
		}
		l, err := CheckLanguage(v)
		if err != nil { // C, POSIX
			return ""
		}
		return l
	}
	return ""
}

// SpokenLanguages returns the languages recordings are expected in ("tr",
// "tr,en"): the language of sound.json, else the audio_language of gleann, else
// that of the system; "" when nothing names one.
func SpokenLanguages() string {
	if cfg := Load(); cfg != nil && cfg.Language != "" {
		return cfg.Language
	}
	var gleann struct {
		AudioLanguage string `json:"audio_language"`
	}
	if data, err := os.ReadFile(filepath.Join(datadir.Dir(), "config.json")); err == nil && json.Unmarshal(data, &gleann) == nil {
		if l, err := CheckLanguage(gleann.AudioLanguage); err == nil && l != "" {
			return l
		}
	}
	return SystemLanguage()
}

// DefaultModels are the models a new installation needs for recordings in
// langs: the speech model first - the TinyASR packs of these languages and of
// English, or Whisper base when one of them has no pack - then voice activity
// detection.
func DefaultModels(langs string) []WhisperModel {
	var out []WhisperModel
	for _, l := range append(strings.Split(langs, ","), "en") {
		if l == "" {
			continue
		}
		pack, ok := TinyASRPackFor(l)
		if !ok {
			out = []WhisperModel{*FindModel(WhisperFallbackName)}
			break
		}
		if !slices.ContainsFunc(out, func(m WhisperModel) bool { return m.Name == pack.Name }) {
			out = append(out, pack)
		}
	}
	return append(out, SileroVADModel(), SileroVADGGUFModel())
}

// tinyASRInstalled reports whether a language pack is there.
func tinyASRInstalled() bool {
	return slices.ContainsFunc(AvailableTinyASRModels(), func(m WhisperModel) bool { return IsModelDownloaded(m.FileName) })
}

// FallbackModelPath is the model used when nothing names one: the TinyASR
// packs; Whisper base where only that is installed.
func FallbackModelPath() string {
	if whisper := FindModel(WhisperFallbackName).FileName; !tinyASRInstalled() && IsModelDownloaded(whisper) {
		return ModelPath(whisper)
	}
	return TinyASRPath()
}
