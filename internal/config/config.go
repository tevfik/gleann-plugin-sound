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
	DefaultModel string `json:"default_model"`      // e.g. "~/.gleann/models/ggml-small.bin"
	Language     string `json:"language,omitempty"` // e.g. "tr", "" = auto-detect

	// Hotkey settings (dictate mode).
	Hotkey string `json:"hotkey,omitempty"` // e.g. "ctrl+shift+space"

	// Installed models metadata.
	Models []ModelEntry `json:"models,omitempty"`

	// Backend selection.
	Backend string `json:"backend,omitempty"` // "whisper" (default), "onnx", "nemotron", "tc" or "openai"

	// Remote engine (Backend "openai"): any server implementing OpenAI's
	// POST /v1/audio/transcriptions. Environment variables GLEANN_SOUND_REMOTE_URL,
	// _MODEL and _API_KEY override these; the key is a secret.
	RemoteURL    string `json:"remote_url,omitempty"`     // e.g. "http://localhost:8000"
	RemoteModel  string `json:"remote_model,omitempty"`   // model name on that server
	RemoteAPIKey string `json:"remote_api_key,omitempty"` // optional bearer token

	// Execution provider for ONNX backend: "auto" (default), "cuda", "cpu".
	// "auto" tries CUDA first, falls back to CPU.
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

	// Output directory for transcription results.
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

// ModelEntry describes a downloaded Whisper model.
// BackendForModel returns the backend that loads model e: whisper takes GGML
// files, onnx the "onnx-" bundles, nemotron the int4 ONNX bundle and tc
// (transcribe.cpp) every GGUF that is not a refine model. A refine model gives
// "": it is chosen as refine_model, and is the primary model only when a user
// names it with --backend tc.
func BackendForModel(e ModelEntry) string {
	gguf := strings.HasSuffix(e.Path, ".gguf")
	switch {
	case strings.HasPrefix(e.Name, "onnx-"):
		return "onnx"
	case gguf && isRefineModel(e):
		return ""
	case gguf:
		return "tc"
	case strings.HasPrefix(e.Name, "nemotron-"):
		return "nemotron"
	}
	return "whisper"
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

type ModelEntry struct {
	Name     string `json:"name"`     // e.g. "small"
	Path     string `json:"path"`     // absolute path
	Size     string `json:"size"`     // human-readable
	Language string `json:"language"` // "multilingual" or "en"
}

// WhisperModel describes an available model for download.
// For single-file models (GGML, Silero VAD), URL and FileName are used.
// For multi-file bundles (ONNX), BundleFiles lists relative paths and URLs,
// and FileName is the subdirectory name (e.g. "whisper-base.en-onnx").
type WhisperModel struct {
	Name         string // e.g. "tiny", "base", "small"
	DisplayName  string // e.g. "Tiny (75 MB)"
	FileName     string // e.g. "ggml-tiny.bin" or "whisper-base.en-onnx" (directory)
	Size         string // e.g. "75 MB"
	Multilingual bool
	URL          string // single-file download URL (empty for bundles)
	// Retired, when not empty, says why the model can no longer be downloaded
	// (its upstream repository is gone). A retired model stays in the catalog
	// with its id, FileName and layout, so an installed copy keeps being
	// listed and usable; only the download is refused.
	Retired string `json:"-"`
	// SHA256 is the hex sha256 of the single file at URL. A download that does
	// not hash to it is discarded. Empty means unpinned (no check).
	SHA256 string

	// BundleFiles lists files to download into a subdirectory.
	// Each entry maps a relative filename to its download URL.
	// When non-nil, this is a multi-file model (e.g. ONNX encoder+decoder).
	BundleFiles []BundleFile `json:"-"`
}

// BundleFile describes a single file within a multi-file model bundle.
type BundleFile struct {
	Name   string // relative filename, e.g. "encoder.onnx"
	URL    string // download URL
	SHA256 string // hex sha256 of the file; empty means unpinned (no check)
}

// IsBundle returns true if this model requires multi-file download.
func (m WhisperModel) IsBundle() bool {
	return len(m.BundleFiles) > 0
}

// AvailableModels returns the list of Whisper models available for download.
// Includes both full-precision (f16) and quantized (q5, q8) variants.
// Quantized models are significantly smaller and faster with minimal quality loss.
func AvailableModels() []WhisperModel {
	base := "https://huggingface.co/ggerganov/whisper.cpp/resolve/" + whisperCppRev
	ms := []WhisperModel{
		// ── Full-precision models ──────────────────────────────
		{Name: "tiny", DisplayName: "Tiny — 75 MB, fastest", FileName: "ggml-tiny.bin", Size: "75 MB", Multilingual: true, URL: base + "/ggml-tiny.bin"},
		{Name: "tiny.en", DisplayName: "Tiny English — 75 MB, fastest (EN only)", FileName: "ggml-tiny.en.bin", Size: "75 MB", Multilingual: false, URL: base + "/ggml-tiny.en.bin"},
		{Name: "base", DisplayName: "Base — 142 MB, fast", FileName: "ggml-base.bin", Size: "142 MB", Multilingual: true, URL: base + "/ggml-base.bin"},
		{Name: "base.en", DisplayName: "Base English — 142 MB, fast (EN only)", FileName: "ggml-base.en.bin", Size: "142 MB", Multilingual: false, URL: base + "/ggml-base.en.bin"},
		{Name: "small", DisplayName: "Small — 466 MB, good balance ★", FileName: "ggml-small.bin", Size: "466 MB", Multilingual: true, URL: base + "/ggml-small.bin"},
		{Name: "small.en", DisplayName: "Small English — 466 MB (EN only)", FileName: "ggml-small.en.bin", Size: "466 MB", Multilingual: false, URL: base + "/ggml-small.en.bin"},
		{Name: "medium", DisplayName: "Medium — 1.5 GB, high quality", FileName: "ggml-medium.bin", Size: "1.5 GB", Multilingual: true, URL: base + "/ggml-medium.bin"},
		{Name: "medium.en", DisplayName: "Medium English — 1.5 GB (EN only)", FileName: "ggml-medium.en.bin", Size: "1.5 GB", Multilingual: false, URL: base + "/ggml-medium.en.bin"},
		{Name: "large-v3-turbo", DisplayName: "Large V3 Turbo — 1.6 GB, best quality", FileName: "ggml-large-v3-turbo.bin", Size: "1.6 GB", Multilingual: true, URL: base + "/ggml-large-v3-turbo.bin"},

		// ── Quantized models (smaller & faster) ─────────────
		{Name: "tiny-q5_1", DisplayName: "Tiny Q5 — 31 MB, fastest quantized", FileName: "ggml-tiny-q5_1.bin", Size: "31 MB", Multilingual: true, URL: base + "/ggml-tiny-q5_1.bin"},
		{Name: "tiny.en-q5_1", DisplayName: "Tiny English Q5 — 31 MB (EN only)", FileName: "ggml-tiny.en-q5_1.bin", Size: "31 MB", Multilingual: false, URL: base + "/ggml-tiny.en-q5_1.bin"},
		{Name: "base-q5_1", DisplayName: "Base Q5 — 57 MB, fast quantized", FileName: "ggml-base-q5_1.bin", Size: "57 MB", Multilingual: true, URL: base + "/ggml-base-q5_1.bin"},
		{Name: "base.en-q5_1", DisplayName: "Base English Q5 — 57 MB (EN only)", FileName: "ggml-base.en-q5_1.bin", Size: "57 MB", Multilingual: false, URL: base + "/ggml-base.en-q5_1.bin"},
		{Name: "small-q5_1", DisplayName: "Small Q5 — 181 MB, great balance ★★", FileName: "ggml-small-q5_1.bin", Size: "181 MB", Multilingual: true, URL: base + "/ggml-small-q5_1.bin"},
		{Name: "small.en-q5_1", DisplayName: "Small English Q5 — 181 MB (EN only)", FileName: "ggml-small.en-q5_1.bin", Size: "181 MB", Multilingual: false, URL: base + "/ggml-small.en-q5_1.bin"},
		{Name: "medium-q5_0", DisplayName: "Medium Q5 — 514 MB, quality quantized", FileName: "ggml-medium-q5_0.bin", Size: "514 MB", Multilingual: true, URL: base + "/ggml-medium-q5_0.bin"},
		{Name: "medium.en-q5_0", DisplayName: "Medium English Q5 — 514 MB (EN only)", FileName: "ggml-medium.en-q5_0.bin", Size: "514 MB", Multilingual: false, URL: base + "/ggml-medium.en-q5_0.bin"},
		{Name: "large-v3-turbo-q5_0", DisplayName: "Large V3 Turbo Q5 — 547 MB, best quantized ★★★", FileName: "ggml-large-v3-turbo-q5_0.bin", Size: "547 MB", Multilingual: true, URL: base + "/ggml-large-v3-turbo-q5_0.bin"},
		{Name: "large-v3-turbo-q8_0", DisplayName: "Large V3 Turbo Q8 — 834 MB, near-lossless", FileName: "ggml-large-v3-turbo-q8_0.bin", Size: "834 MB", Multilingual: true, URL: base + "/ggml-large-v3-turbo-q8_0.bin"},
	}
	for i := range ms {
		ms[i].SHA256 = ggmlSHA256[ms[i].FileName]
	}
	return ms
}

// AvailableONNXModels returns ONNX Runtime whisper models available for download.
// Each model is a bundle of encoder.onnx, decoder.onnx, and tokenizer.json.
//
// Source: onnx-community on HuggingFace (pre-exported ONNX models).
// Files are renamed during download to match what the engine expects:
//
//	encoder_model.onnx → encoder.onnx
//	decoder_model.onnx → decoder.onnx  (non-merged, no KV cache)
//	tokenizer.json     → tokenizer.json
//
// We use decoder_model.onnx (NOT decoder_model_merged.onnx) because the
// merged model requires a use_cache_branch boolean + past_key_values tensors
// which adds complexity. The non-merged model is simpler: just input_ids +
// encoder_hidden_states → logits.
func AvailableONNXModels() []WhisperModel {
	makeBundle := func(slug, name, display, size string, multi bool) WhisperModel {
		pin := onnxPins[slug]
		repo := fmt.Sprintf("https://huggingface.co/onnx-community/whisper-%s/resolve/%s", slug, pin.rev)
		return WhisperModel{
			Name:         name,
			DisplayName:  display,
			FileName:     "whisper-" + slug + "-onnx",
			Size:         size,
			Multilingual: multi,
			BundleFiles: []BundleFile{
				{Name: "encoder.onnx", URL: repo + "/onnx/encoder_model.onnx", SHA256: pin.encoder},
				{Name: "decoder.onnx", URL: repo + "/onnx/decoder_model.onnx", SHA256: pin.decoder},
				{Name: "tokenizer.json", URL: repo + "/tokenizer.json", SHA256: pin.tokenizer},
			},
		}
	}

	// retiredBundle keeps the entry of a model whose upstream repository
	// (onnx-community/whisper-<slug>) answers HTTP 401 today: nothing can be
	// downloaded or pinned, but an installed copy keeps its catalog entry.
	retiredBundle := func(slug, name, display, size string, multi bool) WhisperModel {
		return WhisperModel{
			Name:         name,
			DisplayName:  display,
			FileName:     "whisper-" + slug + "-onnx",
			Size:         size,
			Multilingual: multi,
			Retired:      "upstream repository is no longer available (HTTP 401); an installed copy keeps working",
			BundleFiles: []BundleFile{
				{Name: "encoder.onnx"}, {Name: "decoder.onnx"}, {Name: "tokenizer.json"},
			},
		}
	}

	return []WhisperModel{
		makeBundle("tiny.en", "onnx-tiny.en", "[ONNX] Tiny English — ~150 MB", "150 MB", false),
		makeBundle("tiny", "onnx-tiny", "[ONNX] Tiny — ~150 MB", "150 MB", true),
		makeBundle("base.en", "onnx-base.en", "[ONNX] Base English — ~290 MB", "290 MB", false),
		makeBundle("base", "onnx-base", "[ONNX] Base — ~290 MB", "290 MB", true),
		makeBundle("small.en", "onnx-small.en", "[ONNX] Small English — ~950 MB", "950 MB", false),
		makeBundle("small", "onnx-small", "[ONNX] Small — ~950 MB", "950 MB", true),
		retiredBundle("medium.en", "onnx-medium.en", "[ONNX] Medium English — ~3 GB", "3 GB", false),
		retiredBundle("medium", "onnx-medium", "[ONNX] Medium — ~3 GB", "3 GB", true),
	}
}

// AvailableNemotronModels returns the Nemotron ASR models available for download.
func AvailableNemotronModels() []WhisperModel {
	repo := "https://huggingface.co/onnx-community/nemotron-3.5-asr-streaming-0.6b-onnx-int4/resolve/" + nemotronONNXRev
	bf := func(name string) BundleFile {
		return BundleFile{Name: name, URL: repo + "/" + name, SHA256: nemotronONNXSHA256[name]}
	}
	return []WhisperModel{
		{
			Name:         "nemotron-3.5-asr-int4",
			DisplayName:  "[Nemotron ASR] Causal Streaming ASR tr/en (INT4 ONNX) — ~450 MB",
			FileName:     "nemotron-3.5-asr-int4-onnx",
			Size:         "450 MB",
			Multilingual: true,
			BundleFiles: []BundleFile{
				bf("encoder.onnx"),
				bf("encoder.onnx.data"),
				bf("decoder.onnx"),
				bf("decoder.onnx.data"),
				bf("joint.onnx"),
				bf("joint.onnx.data"),
				bf("vocab.txt"),
				bf("tokenizer.json"),
			},
		},
		{
			Name:         "nemotron-3.5-asr-q8-gguf",
			DisplayName:  "[Nemotron TC] Streaming ASR Q8 GGUF (tc backend) — ~716 MB",
			FileName:     "nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf",
			Size:         "716 MB",
			Multilingual: true,
			URL:          "https://huggingface.co/handy-computer/nemotron-3.5-asr-streaming-0.6b-gguf/resolve/" + nemotronGGUFRev + "/nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf",
			SHA256:       nemotronGGUFSHA256,
		},
	}
}

// AvailableGGUFModels returns the Whisper models as GGUF, which the tc backend
// runs in the gleann-asr-helper sidecar (transcribe.cpp): the plugin cuts the
// audio at pauses and the helper transcribes each piece.
func AvailableGGUFModels() []WhisperModel {
	var out []WhisperModel
	for _, w := range whisperGGUF {
		file := w.name + "-Q8_0.gguf"
		out = append(out, WhisperModel{
			Name:         w.name + "-q8-gguf",
			DisplayName:  "[Whisper GGUF] " + strings.TrimPrefix(w.name, "whisper-") + " Q8 (tc backend) — " + w.size,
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
const DefaultModelName = "base"

// FallbackModelPath is the model used when nothing names one: the default
// model or, in installations made before it was the default, base.en while that
// is the only one of the two.
func FallbackModelPath() string {
	const file, old = "ggml-base.bin", "ggml-base.en.bin"
	if !IsModelDownloaded(file) && IsModelDownloaded(old) {
		return ModelPath(old)
	}
	return ModelPath(file)
}

// IsModelDownloaded checks if a model file (or bundle directory) exists in the models directory.
func IsModelDownloaded(filename string) bool {
	info, err := os.Stat(ModelPath(filename))
	if err != nil {
		return false
	}
	// For bundle directories, check that at least encoder.onnx exists inside.
	if info.IsDir() {
		_, err := os.Stat(filepath.Join(ModelPath(filename), "encoder.onnx"))
		return err == nil
	}
	return true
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
