package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/tevfik/gleann/modules/settings"
)

// DefaultSpeakerThreshold mirrors speaker.DefaultThreshold (a test keeps them
// equal; this package cannot import speaker).
const DefaultSpeakerThreshold = 0.35

var (
	langRe      = regexp.MustCompile(`^[a-z]{2,3}$`)
	hotkeyModRe = regexp.MustCompile(`^(ctrl|control|alt|option|shift|super|win|cmd|meta)$`)
	hotkeyKeyRe = regexp.MustCompile(`^([a-z0-9]|f[1-9]|f1[0-2]|space|return|enter|escape|esc|tab)$`)
)

// CheckHotkey reports what is wrong with a hotkey such as ctrl+shift+space:
// modifiers and one key that 'dictate' knows (its parseHotkey), joined by +.
func CheckHotkey(s string) error {
	keys := 0
	for _, p := range strings.Split(strings.ToLower(s), "+") {
		switch p = strings.TrimSpace(p); {
		case hotkeyModRe.MatchString(p):
		case hotkeyKeyRe.MatchString(p):
			keys++
		default:
			return fmt.Errorf("%q is not a key dictate knows; use keys joined by +, e.g. ctrl+shift+space or f9", p)
		}
	}
	if keys != 1 {
		return fmt.Errorf("use modifiers and exactly one key, e.g. ctrl+shift+space or f9")
	}
	return nil
}

// Settings lists every user-editable setting once. The web form (GET/PUT
// /settings), the TUI menus and their validation all come from it, so a new
// setting added here appears everywhere.
func Settings() *settings.Registry[Config] {
	return &settings.Registry[Config]{
		Title:      "gleann-plugin-sound",
		ModelsPath: "/models",
		Note:       "Saved to ~/.gleann/sound.json. Restart plugin-serve and the dictate service to apply.",
		Load: func() (*Config, error) {
			if c := Load(); c != nil {
				return c, nil
			}
			// No file yet is an empty form; a damaged one is an error (with a
			// usable value for callers that only display).
			_, err := readFile()
			return &Config{}, err
		},
		Save: Save,
		Internal: []string{
			// install state and lists the setup wizard and 'models' manage
			"models", "install_path", "completions_installed", "input_group_setup",
			"onnx_runtime_system_wide", "daemon_enabled", "completed",
			// a word map, edited in sound.json (README, "Corrections")
			"corrections",
		},
		Fields: []settings.Field[Config]{
			{Key: "language", Label: "Language", Type: settings.Select, Group: "Recognition", AllowCustom: true,
				Help: "Language of the speech. Auto-detect is slower and less accurate for streaming.",
				Options: settings.Opts("", "Auto-detect", "tr", "Türkçe", "en", "English", "de", "Deutsch", "fr", "Français",
					"es", "Español", "it", "Italiano", "pt", "Português", "nl", "Nederlands", "ru", "Русский",
					"ar", "العربية", "ja", "日本語", "zh", "中文"),
				Bind: func(c *Config) any { return &c.Language },
				Check: func(_ *Config, v any) (any, error) {
					if s := v.(string); s != "" && !langRe.MatchString(s) {
						return nil, fmt.Errorf("must be empty (auto) or a language code like tr, en")
					}
					return v, nil
				}},
			{Key: "backend", Label: "Backend", Type: settings.Select, Group: "Recognition", Default: "whisper",
				Help: "tc is the most accurate live backend (needs gleann-asr-helper); whisper and onnx are offline; openai sends audio to a server you run (see Remote server).",
				Options: settings.Opts("whisper", "whisper.cpp", "onnx", "Whisper on ONNX Runtime", "nemotron", "Nemotron int4 (ONNX)", "tc", "Nemotron Q8 (GGUF, via helper)",
					"openai", "OpenAI-compatible server (remote)"),
				Bind: func(c *Config) any { return &c.Backend }},
			{Key: "default_model", Label: "Model", Type: settings.Select, Group: "Recognition", AllowCustom: true,
				Help:        "A downloaded model, or Custom… for a file or directory elsewhere. Download more from Setup -> Models & Downloads.",
				OptionsFrom: func(c *Config) ([]settings.Option, error) { return installedModels(c, false), nil },
				Bind:        func(c *Config) any { return &c.DefaultModel },
				Check: func(_ *Config, v any) (any, error) {
					if v == "" {
						return nil, fmt.Errorf("a model is required")
					}
					return existingPath(v.(string))
				}},
			{Key: "refine_model", Label: "Refine model", Type: settings.Select, Group: "Recognition", AllowCustom: true,
				Help:        "Qwen3-ASR GGUF that re-transcribes finished utterances more accurately in the background (live backends only).",
				Options:     settings.Opts("", "Off"),
				OptionsFrom: func(c *Config) ([]settings.Option, error) { return installedModels(c, true), nil },
				Bind:        func(c *Config) any { return &c.RefineModel },
				Check:       func(_ *Config, v any) (any, error) { return existingPath(v.(string)) }},
			{Key: "refine_idle_exit", Label: "Stop idle refiner after", Type: settings.Text, Group: "Recognition",
				Help: "plugin-serve: stop the refine model's helper after this long without a request (e.g. 10m), freeing its memory; the next request loads it again. Empty or 0 = keep it loaded.",
				Bind: func(c *Config) any { return &c.RefineIdleExit },
				Check: func(_ *Config, v any) (any, error) {
					s := strings.TrimSpace(v.(string))
					if _, err := ParseIdleExit(s); err != nil {
						return nil, err
					}
					return s, nil
				}},
			{Key: "execution_provider", Label: "ONNX execution provider", Type: settings.Select, Group: "Recognition", Default: "auto",
				Options: settings.Opts("auto", "Auto (CUDA when available)", "cuda", "CUDA", "cpu", "CPU"),
				Bind:    func(c *Config) any { return &c.ExecutionProvider }},
			{Key: "remote_url", Label: "Server URL", Type: settings.Text, Group: "Remote server",
				Help:      "Base URL of a server with POST /v1/audio/transcriptions, e.g. http://localhost:8000. Audio leaves this machine.",
				VisibleIf: &settings.Cond{Key: "backend", Equals: "openai"},
				Bind:      func(c *Config) any { return &c.RemoteURL },
				Check: func(_ *Config, v any) (any, error) {
					s := strings.TrimSpace(v.(string))
					if s == "" {
						return s, nil
					}
					if u, err := url.Parse(s); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
						return nil, fmt.Errorf("use http://host:port without credentials")
					}
					return s, nil
				}},
			{Key: "remote_model", Label: "Server model", Type: settings.Text, Group: "Remote server",
				Help:      "Model name the server expects, e.g. Systran/faster-whisper-small or whisper-1.",
				VisibleIf: &settings.Cond{Key: "backend", Equals: "openai"},
				Bind:      func(c *Config) any { return &c.RemoteModel }},
			{Key: "remote_api_key", Label: "API key", Type: settings.Secret, Group: "Remote server",
				Help:      "Sent as 'Authorization: Bearer'. Leave empty for a server without authentication. Changing the server URL clears it. GLEANN_SOUND_REMOTE_API_KEY overrides it.",
				VisibleIf: &settings.Cond{Key: "backend", Equals: "openai"},
				Bind:      func(c *Config) any { return &c.RemoteAPIKey }},
			{Key: "audio_source", Label: "Audio source", Type: settings.Select, Group: "Capture", Default: "mic",
				Help:    "What 'listen' captures: the microphone, the speaker output (meetings played on this machine) or both.",
				Options: settings.Opts("mic", "Microphone", "speaker", "Speaker output (loopback)", "both", "Both"),
				Bind:    func(c *Config) any { return &c.AudioSource }},
			{Key: "hotkey", Label: "Dictation hotkey", Type: settings.Text, Group: "Dictation",
				Help: "Push-to-talk key combination, e.g. ctrl+shift+space.",
				Bind: func(c *Config) any { return &c.Hotkey },
				Check: func(_ *Config, v any) (any, error) {
					s := strings.ToLower(v.(string))
					if s == "" {
						return s, nil
					}
					return s, CheckHotkey(s)
				}},
			{Key: "output_dir", Label: "Output directory", Type: settings.Path, Group: "Output",
				Help: "Where 'transcribe' and 'listen' write results.", Bind: func(c *Config) any { return &c.OutputDir }},
			{Key: "speaker_model", Label: "Speaker model", Type: settings.Path, Group: "Speakers",
				Help:  "TitaNet ONNX file that tells voices apart. Empty = ~/.gleann/models/nemo_en_titanet_small.onnx.",
				Bind:  func(c *Config) any { return &c.SpeakerModel },
				Check: func(_ *Config, v any) (any, error) { return existingPath(v.(string)) }},
			{Key: "speaker_threshold", Label: "Speaker match threshold", Type: settings.Number, Group: "Speakers",
				Help:    "Cosine an utterance must reach to be named after an enrolled voice: per-stretch labelling of files, the one-speaker fallback and live use ('listen', /live). Higher = stricter, more '?'. Diarized files use a fixed floor of 0.45 and have no '?'.",
				Default: DefaultSpeakerThreshold, Min: settings.F(0.20), Max: settings.F(0.95), Step: settings.F(0.05),
				Bind: func(c *Config) any { return &c.SpeakerThreshold }},
			{Key: "speaker_score", Label: "Show match score", Type: settings.Bool, Group: "Speakers",
				Help: "Print the match score after a speaker's name in text transcripts and 'listen' output, e.g. Alice (0.82); an unmatched stretch shows its closest voice, e.g. ? (Bob 0.41). It is a cosine similarity, not a probability. JSON output always has it.",
				Bind: func(c *Config) any { return &c.SpeakerScore }},
			{Key: "speaker_method", Label: "Speaker labelling of files", Type: settings.Select, Group: "Speakers",
				Default: DefaultSpeakerMethod,
				Help:    "How 'transcribe' and /convert name speakers. Diarize decides who spoke when over the whole file, then names the voices (A, B, C for unknown ones): better on meetings and interviews. Per-stretch matches every stretch of speech on its own. Live dictation and 'listen' always work per utterance.",
				Options: settings.Opts("diarize", "Diarize the whole file", "per-stretch", "Per stretch"),
				Bind:    func(c *Config) any { return &c.SpeakerMethod }},
			{Key: "speaker_merge_threshold", Label: "Speaker merge threshold", Type: settings.Number, Group: "Speakers",
				Help:    "Diarization keeps two voices apart while their similarity is below this. Lower merges similar voices into one speaker, higher splits one voice into two. 0.65 was measured best; try 0.60 or 0.70 if a file merges or splits speakers.",
				Default: DefaultSpeakerMergeThreshold, Min: settings.F(0.50), Max: settings.F(0.85), Step: settings.F(0.05),
				VisibleIf: &settings.Cond{Key: "speaker_method", Equals: "diarize"},
				Bind:      func(c *Config) any { return &c.SpeakerMergeThreshold }},
			{Key: "speaker_min_cluster_s", Label: "Smallest speaker (seconds)", Type: settings.Number, Group: "Speakers",
				Help:    "A voice with less speech than this in a file is folded into the closest speaker. Short files use a tenth of their speech instead, but at least 5 s.",
				Default: DefaultSpeakerMinClusterS, Min: settings.F(10), Max: settings.F(300), Step: settings.F(10),
				VisibleIf: &settings.Cond{Key: "speaker_method", Equals: "diarize"},
				Bind:      func(c *Config) any { return &c.SpeakerMinClusterS }},
			{Key: "dictate_speaker_match", Label: "Dictate only my voice", Type: settings.Bool, Group: "Speakers",
				Help: "Type only speech that matches an enrolled voice. Words then appear when you pause.",
				Bind: func(c *Config) any { return &c.DictateSpeakerMatch }},
			{Key: "dictate_speaker_threshold", Label: "Voice threshold", Type: settings.Number, Group: "Speakers",
				Help:    "How closely speech must match your voice to be typed. Higher rejects other voices more, but may drop yours.",
				Default: DefaultDictateSpeakerThreshold, Min: settings.F(0.30), Max: settings.F(0.80), Step: settings.F(0.05),
				VisibleIf: &settings.Cond{Key: "dictate_speaker_match", Equals: true},
				Bind:      func(c *Config) any { return &c.DictateSpeakerThreshold }},
		},
	}
}

// MinIdleExit is the shortest refine_idle_exit accepted: a helper reloaded
// every few seconds costs more memory traffic and waiting than it saves.
const MinIdleExit = time.Minute

// ParseIdleExit reads refine_idle_exit / --refine-idle-exit: a Go duration
// ("90s", "10m") of at least MinIdleExit, where empty and "0" mean never. A
// shorter one is refused, like any other invalid value.
func ParseIdleExit(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("use a duration such as 10m or 90s, or 0 to keep the refiner loaded")
	}
	if d == 0 {
		return 0, nil
	}
	if d < MinIdleExit {
		return 0, fmt.Errorf("%s is too short: the model would be reloaded all the time; use at least %s, or 0 to keep the refiner loaded", v, MinIdleExit)
	}
	return d, nil
}

// installedModels lists the downloaded models: the refiners, or the others.
func installedModels(c *Config, refiners bool) []settings.Option {
	var opts []settings.Option
	for _, m := range c.Models {
		if IsRefineModel(m.Name) == refiners {
			opts = append(opts, settings.Option{Value: m.Path, Label: fmt.Sprintf("%s (%s)", m.Name, m.Size)})
		}
	}
	return opts
}

// existingPath accepts "" (unset) or a path that exists, expanding ~.
func existingPath(v string) (any, error) {
	if v == "" {
		return "", nil
	}
	p := ExpandPath(v)
	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("%s does not exist", p)
	}
	return p, nil
}
