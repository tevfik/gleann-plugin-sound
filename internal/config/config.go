// Package config manages gleann-plugin-sound configuration stored in ~/.gleann/sound.json.
//
// If the config file does not exist, the application falls back to CLI flags.
// The TUI wizard creates and updates this file.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
	"github.com/tevfik/gleann-plugin-sound/internal/fsutil"
)

// Config holds the persisted gleann-plugin-sound configuration.
type Config struct {
	// Model settings.
	DefaultModel string `json:"default_model"`      // e.g. "~/.gleann/models/whisper-small-Q8_0.gguf"
	Language     string `json:"language,omitempty"` // e.g. "tr" or "tr,en", "" = auto-detect

	// Hotkey settings (dictate mode).
	Hotkey string `json:"hotkey,omitempty"` // e.g. "ctrl+alt+d", "" = DefaultHotkey

	// Installed models metadata.
	Models []ModelEntry `json:"models,omitempty"`

	// Backend selection.
	Backend string `json:"backend,omitempty"` // "tc" (default: a GGUF model in the helper) or "openai"

	// Remote engine (Backend "openai"): any server implementing OpenAI's
	// POST /v1/audio/transcriptions. Environment variables GLEANN_SOUND_REMOTE_URL,
	// _MODEL and _API_KEY override these; the key is a secret.
	RemoteURL    string `json:"remote_url,omitempty"`     // e.g. "http://localhost:8000"
	RemoteModel  string `json:"remote_model,omitempty"`   // model name on that server
	RemoteAPIKey string `json:"remote_api_key,omitempty"` // optional bearer token

	// ExecutionProvider was the ONNX Runtime provider of the onnx and nemotron
	// backends, which no longer exist. It is kept so that an existing
	// sound.json is read and written back unchanged; nothing uses it.
	ExecutionProvider string `json:"execution_provider,omitempty"`

	// Audio source: "mic" (default), "speaker" (loopback), "both".
	AudioSource string `json:"audio_source,omitempty"`

	// RefineModel is a GGUF model (Qwen3-ASR) that re-transcribes finished
	// utterances in the background; see 'listen --refine-model'.
	RefineModel string `json:"refine_model,omitempty"`
	// RefineIdleExit stops the refiner's helper process after this long
	// without a request (a Go duration such as "10m"; empty or "0": never),
	// which gives its memory back; the next request starts it again and waits
	// for the model to load. plugin-serve's --refine-idle-exit overrides it.
	RefineIdleExit string `json:"refine_idle_exit,omitempty"`

	// SpeakerModel is the TitaNet ONNX file (default
	// ~/.gleann/models/nemo_en_titanet_small.onnx); SpeakerThreshold the cosine
	// an utterance must reach to count as an enrolled voice (default 0.35).
	SpeakerModel     string  `json:"speaker_model,omitempty"`
	SpeakerThreshold float64 `json:"speaker_threshold,omitempty"`
	// SpeakerScore shows the match score next to a speaker's name in
	// human-readable output ("Tevfik (0.82)"). The JSON output always carries
	// it; --speaker-score and the per-request speaker_score override this.
	SpeakerScore bool `json:"speaker_score,omitempty"`
	// SpeakerMethod is how files are labelled: "diarize" (default; cluster the
	// voices of the whole file, then name them) or "per-stretch". The merge
	// threshold and the smallest cluster tune diarization (see the README).
	// --speaker-method and the per-request speaker_method override the method.
	SpeakerMethod         string  `json:"speaker_method,omitempty"`
	SpeakerMergeThreshold float64 `json:"speaker_merge_threshold,omitempty"`
	SpeakerMinClusterS    float64 `json:"speaker_min_cluster_s,omitempty"`

	// DictateSpeakerMatch makes dictation type only speech that matches an
	// enrolled voice (set from the Speakers menu). Words then appear when the
	// speaker pauses, not as they are spoken, because the voice can only be
	// judged on a whole utterance.
	DictateSpeakerMatch bool `json:"dictate_speaker_match,omitempty"`
	// DictateSpeakerThreshold is the cosine an utterance must reach to be
	// typed in that mode (default DefaultDictateSpeakerThreshold). It is
	// stricter than SpeakerThreshold: a stranger's words typed into your
	// window cost more than a missed label in a transcript.
	DictateSpeakerThreshold float64 `json:"dictate_speaker_threshold,omitempty"`

	// Corrections rewrites words the recogniser gets systematically wrong
	// (names, jargon): {"gılan": "gleann"}. Keys with spaces match phrases.
	Corrections map[string]string `json:"corrections,omitempty"`

	// Output directory for the transcripts of Listen in the TUI menu.
	OutputDir string `json:"output_dir,omitempty"` // e.g. "~/transcriptions"

	// Install state.
	InstallPath           string `json:"install_path,omitempty"`
	CompletionsInstalled  bool   `json:"completions_installed,omitempty"`
	InputGroupSetup       bool   `json:"input_group_setup,omitempty"`
	ONNXRuntimeSystemWide bool   `json:"onnx_runtime_system_wide,omitempty"`
	DaemonEnabled         bool   `json:"daemon_enabled,omitempty"`

	// Flag indicating setup was completed.
	Completed bool `json:"completed"`
}

// BackendForModel returns the backend that loads model e: tc (transcribe.cpp
// in the helper) for every GGUF that is not a refine model, and for the TinyASR language
// packs. A refine model
// gives "": it is chosen as refine_model, and is the primary model only when
// a user names it with --backend tc. A file of an engine that was removed
// (see Successor) gives "" too: nothing loads it any more.
func BackendForModel(e ModelEntry) string {
	if IsTinyASR(e.Path) || (strings.HasSuffix(e.Path, ".gguf") && !isRefineModel(e)) {
		return "tc"
	}
	return ""
}

// isRefineModel reports whether e is one of the catalog's refine models, by
// its catalog name or its file.
func isRefineModel(e ModelEntry) bool {
	for _, m := range AvailableRefineModels() {
		if e.Name == m.Name || filepath.Base(e.Path) == m.FileName {
			return true
		}
	}
	return false
}

// ModelEntry describes a downloaded model.
type ModelEntry struct {
	Name     string `json:"name"`     // e.g. "whisper-small-q8-gguf"
	Path     string `json:"path"`     // absolute path
	Size     string `json:"size"`     // human-readable
	Language string `json:"language"` // "multilingual" or "en"
}

// WhisperModel describes a model of the catalog (the name is from the time
// when every model was a Whisper): one file, pinned to a revision and a hash.
type WhisperModel struct {
	Name         string // catalog id, e.g. "whisper-base-q8-gguf"
	DisplayName  string // e.g. "[Whisper] base Q8 — 85 MB"
	FileName     string // e.g. "whisper-base-Q8_0.gguf"
	Size         string // e.g. "85 MB"
	Multilingual bool
	URL          string // download URL, at an immutable revision
	// SHA256 is the hex sha256 of the file at URL. A download that does not
	// hash to it is discarded. Empty means unpinned (no check).
	SHA256 string
}

// AvailableNemotronModels returns the Nemotron ASR models available for
// download: the streaming model, which types words as they are spoken.
func AvailableNemotronModels() []WhisperModel {
	return []WhisperModel{
		{
			Name:         "nemotron-3.5-asr-q8-gguf",
			DisplayName:  "[Nemotron] Streaming ASR Q8 GGUF (live text) — ~716 MB",
			FileName:     "nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf",
			Size:         "716 MB",
			Multilingual: true,
			URL:          "https://huggingface.co/handy-computer/nemotron-3.5-asr-streaming-0.6b-gguf/resolve/" + nemotronGGUFRev + "/nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf",
			SHA256:       nemotronGGUFSHA256,
		},
	}
}

// AvailableGGUFModels returns the Whisper models (GGUF), which the tc backend
// runs in the gleann-asr-helper sidecar (transcribe.cpp): the plugin cuts the
// audio at pauses and the helper transcribes each piece.
func AvailableGGUFModels() []WhisperModel {
	var out []WhisperModel
	for _, w := range whisperGGUF {
		file := w.name + "-Q8_0.gguf"
		out = append(out, WhisperModel{
			Name:         w.name + "-q8-gguf",
			DisplayName:  "[Whisper] " + strings.TrimPrefix(w.name, "whisper-") + " Q8 — " + w.size,
			FileName:     file,
			Size:         w.size,
			Multilingual: true,
			URL:          "https://huggingface.co/handy-computer/" + w.name + "-gguf/resolve/" + w.rev + "/" + file,
			SHA256:       w.sha256,
		})
	}
	return out
}

// AvailableRefineModels returns the GGUF models that re-transcribe each
// finished utterance (refine_model). Qwen3-ASR-1.7B Q8 measured 11.95 % WER on
// FLEURS Turkish against 16.5 % for live Nemotron, and 17 % against 39 % on
// conversational TEDx speech (README, "Meeting pipeline"). It runs in the
// gleann-asr-helper sidecar, like the tc backend.
func AvailableRefineModels() []WhisperModel {
	return []WhisperModel{
		{
			Name:         RecommendedRefineModel,
			DisplayName:  "[Refiner] Qwen3-ASR-1.7B Q8 GGUF — most accurate, checks each utterance — ~2.2 GB",
			FileName:     "Qwen3-ASR-1.7B-Q8_0.gguf",
			Size:         "2.2 GB",
			Multilingual: true,
			URL:          "https://huggingface.co/handy-computer/Qwen3-ASR-1.7B-gguf/resolve/" + qwen3ASRRev + "/Qwen3-ASR-1.7B-Q8_0.gguf",
			SHA256:       qwen3ASRQ8SHA256,
		},
	}
}

// RecommendedRefineModel is the catalog name of the recommended refiner.
const RecommendedRefineModel = "qwen3-asr-1.7b-q8-gguf"

// IsRefineModel reports whether a catalog name is a refiner, not a live or
// batch transcription model.
func IsRefineModel(name string) bool {
	for _, m := range AvailableRefineModels() {
		if m.Name == name {
			return true
		}
	}
	return false
}

// DefaultDir returns the gleann config directory: $GLEANN_CONFIG_DIR, else ~/.gleann.
func DefaultDir() string {
	return datadir.Dir()
}

// ModelsDir returns ~/.gleann/models
func ModelsDir() string {
	return datadir.Path("models")
}

// LibDir returns ~/.gleann/lib — used for auto-downloaded runtime libraries.
func LibDir() string {
	return datadir.Path("lib")
}

// ConfigPath returns ~/.gleann/sound.json
func ConfigPath() string {
	return datadir.Path("sound.json")
}

// Load reads the config from disk. Returns nil if not found.
func Load() *Config {
	cfg := loadFile()
	if cfg == nil {
		return nil
	}
	cfg.expandPaths()
	if cfg.RemoteAPIKey != "" {
		// A hand-edited file may be group/world readable; it holds a secret.
		if fi, err := os.Stat(ConfigPath()); err == nil && fi.Mode().Perm()&0o077 != 0 {
			_ = os.Chmod(ConfigPath(), 0o600)
		}
	}
	return cfg
}

// Check reports why sound.json exists but cannot be used (nil for a missing
// one); saving refuses to overwrite such a file.
func Check() error {
	_, err := readFile()
	return err
}

// loadFile reads sound.json as it is, without expanding paths; nil when it is
// missing or cannot be used (which is logged).
func loadFile() *Config {
	cfg, err := readFile()
	if err != nil {
		log.Printf("[config] %v; it is ignored", err)
		return nil
	}
	return cfg
}

// readFile is loadFile that tells a missing (or empty) file (nil, nil) from
// one that exists but cannot be used, which must never be overwritten: it
// still holds the user's settings behind, say, one stray comma.
func readFile() (*Config, error) {
	data, err := os.ReadFile(ConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the settings: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", ConfigPath(), err)
	}
	cfg.SpeakerMethod = strings.ToLower(strings.TrimSpace(cfg.SpeakerMethod))
	if RemovedBackend(cfg.Backend) {
		// The default backend runs what that engine ran (see Resolve for the
		// model); the file itself changes only when the user saves settings.
		cfg.Backend = ""
	}
	return &cfg, nil
}

// expandPaths expands ~ in the path settings.
func (cfg *Config) expandPaths() {
	// Expand paths.
	if cfg.DefaultModel != "" {
		cfg.DefaultModel = ExpandPath(cfg.DefaultModel)
	}
	if cfg.OutputDir != "" {
		cfg.OutputDir = ExpandPath(cfg.OutputDir)
	}
	for i := range cfg.Models {
		if cfg.Models[i].Path != "" {
			cfg.Models[i].Path = ExpandPath(cfg.Models[i].Path)
		}
	}
}

// NormalizeRemoteURL reduces a server URL to what identifies the server, so a
// cosmetic edit (case of scheme/host, trailing "/", "/v1") is not mistaken for
// pointing the engine somewhere else.
func NormalizeRemoteURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(raw, "/"))
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/audio/transcriptions")
	p = strings.TrimSuffix(p, "/v1")
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + p
}

// Save persists the configuration to disk.
//
// The stored remote API key belongs to one server: when remote_url changes and
// the caller did not supply a different key, the key is dropped (cfg is
// updated), so changing the URL can never send the old key somewhere new.
// The file is written through a 0600 temp file and renamed, so it is never
// readable by others, not even for a moment.
//
// A sound.json that exists but cannot be read or parsed is left alone and
// reported: saving would replace everything in it with what this caller knows.
func Save(cfg *Config) error {
	dir := DefaultDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	old, err := readFile()
	if err != nil {
		return fmt.Errorf("%w; correct or remove it first: nothing was saved", err)
	}
	if old != nil && old.RemoteAPIKey != "" && cfg.RemoteAPIKey == old.RemoteAPIKey &&
		old.RemoteURL != "" && NormalizeRemoteURL(old.RemoteURL) != NormalizeRemoteURL(cfg.RemoteURL) {
		cfg.RemoteAPIKey = ""
		log.Printf("[config] remote_url changed: the stored remote API key was cleared; set it again for the new server")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(ConfigPath(), data, 0o600)
}

// ExpandPath expands ~ prefix to the user's home directory.
func ExpandPath(p string) string {
	if p == "" {
		return p
	}
	if p == "~" {
		home, _ := os.UserHomeDir()
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}
	if runtime.GOOS == "windows" {
		p = strings.ReplaceAll(p, "/", "\\")
	}
	return filepath.Clean(p)
}

// ModelPath returns the full path to a model file in the models directory.
func ModelPath(filename string) string {
	return filepath.Join(ModelsDir(), filename)
}

// DefaultModelName is the speech model a new installation downloads. It is
// multilingual: an English-only model turns other languages into invented
// English text instead of failing.
const DefaultModelName = "whisper-base-q8-gguf"

// DefaultBackend runs a local GGUF model in the gleann-asr-helper sidecar.
const DefaultBackend = "tc"

// FallbackModelPath is the model used when nothing names one: the default
// model.
func FallbackModelPath() string {
	return ModelPath("whisper-base-Q8_0.gguf")
}

// IsModelDownloaded checks if a model file exists in the models directory, with
// the files it needs next to it.
func IsModelDownloaded(filename string) bool {
	info, err := os.Stat(ModelPath(filename))
	return err == nil && !info.IsDir() && supportInstalled(filename)
}

// SileroVADModel returns the Silero VAD model metadata for download.
func SileroVADModel() WhisperModel {
	return WhisperModel{
		Name:        "silero-vad",
		DisplayName: "Silero VAD — 2 MB (neural speech detection)",
		FileName:    "silero_vad.onnx",
		Size:        "2 MB",
		URL:         "https://github.com/snakers4/silero-vad/raw/" + sileroTag + "/src/silero_vad/data/silero_vad.onnx",
		SHA256:      sileroVADSHA256,
	}
}

// SileroVADGGUFModel is Silero VAD for the gleann-asr-helper sidecar: the
// same detector without ONNX Runtime.
func SileroVADGGUFModel() WhisperModel {
	const file = "silero-vad-v6.2-F32.gguf"
	return WhisperModel{
		Name:        "silero-vad-gguf",
		DisplayName: "Silero VAD (helper) — 1.2 MB (neural speech detection, no ONNX Runtime)",
		FileName:    file,
		Size:        "1.2 MB",
		URL:         "https://huggingface.co/handy-computer/silero-vad-v6.2-gguf/resolve/" + sileroGGUFRev + "/" + file,
		SHA256:      sileroGGUFSHA256,
	}
}

// IsVADModel reports whether a catalog name is a voice activity model, which
// is downloaded but never offered as a transcription model.
func IsVADModel(name string) bool {
	return name == SileroVADModel().Name || name == SileroVADGGUFModel().Name
}

// SileroVADPath returns the path to the Silero VAD ONNX model.
func SileroVADPath() string {
	return ModelPath("silero_vad.onnx")
}

// Defaults of the file diarization settings; speaker's DefaultMerge and
// DefaultMinClusterSec mirror them (a test keeps them equal).
const (
	DefaultSpeakerMethod         = "diarize"
	DefaultSpeakerMergeThreshold = 0.65
	DefaultSpeakerMinClusterS    = 60.0
)

// FileSpeakerMethod is the configured method for file transcription.
func (c *Config) FileSpeakerMethod() string {
	if c != nil && c.SpeakerMethod != "" {
		return c.SpeakerMethod
	}
	return DefaultSpeakerMethod
}

// DefaultDictateSpeakerThreshold: measured against 30 FLEURS Turkish speakers,
// other voices reached at most 0.38-0.42 against an enrolled profile (1-3 s
// pieces), the enrolled user 0.45-0.54 on a laptop microphone.
const DefaultDictateSpeakerThreshold = 0.45

// DictateThreshold returns the voice-match threshold dictation uses.
func (c *Config) DictateThreshold() float64 {
	if c != nil && c.DictateSpeakerThreshold > 0 {
		return c.DictateSpeakerThreshold
	}
	return DefaultDictateSpeakerThreshold
}

// UnmarshalJSON reads sound.json. refine_idle_exit is a duration string such
// as "10m", but a bare number is accepted as seconds ("refine_idle_exit": 600),
// which is what a hand-edited file tends to hold; anything else is an error
// instead of a file that decodes to nothing.
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	aux := struct {
		*plain
		RefineIdleExit json.RawMessage `json:"refine_idle_exit"`
	}{plain: (*plain)(c)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	raw := strings.TrimSpace(string(aux.RefineIdleExit))
	switch {
	case raw == "" || raw == "null":
		c.RefineIdleExit = ""
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(aux.RefineIdleExit, &s); err != nil {
			return fmt.Errorf("refine_idle_exit: %w", err)
		}
		c.RefineIdleExit = s
	default:
		var secs float64
		if err := json.Unmarshal(aux.RefineIdleExit, &secs); err != nil {
			return fmt.Errorf("refine_idle_exit: use a duration such as \"10m\" or a number of seconds")
		}
		c.RefineIdleExit = strconv.FormatFloat(secs, 'f', -1, 64) + "s"
	}
	return nil
}
