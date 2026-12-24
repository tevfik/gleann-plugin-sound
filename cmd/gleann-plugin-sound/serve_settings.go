package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// savedDefaults returns the default --model, --backend and --provider: what
// sound.json names, else the built-in ones. A setting counts as soon as it is
// in the file, also before the setup wizard marked the file completed: the
// settings form and an editor write it without that mark.
func savedDefaults(cfg *config.Config) (model, backend, provider string) {
	model, backend, provider = config.FallbackModelPath(), "whisper", "auto"
	if cfg == nil {
		return model, backend, provider
	}
	if cfg.DefaultModel != "" {
		model = cfg.DefaultModel
	}
	if cfg.Backend != "" {
		backend = cfg.Backend
	}
	if cfg.ExecutionProvider != "" {
		provider = cfg.ExecutionProvider
	}
	return model, backend, provider
}

// serveEngine returns the model and backend plugin-serve runs: the flags (whose
// defaults come from sound.json), or, when neither --model nor default_model
// names a model, the only one that is installed, with its backend.
func serveEngine(cmd *cobra.Command, cfg *config.Config) (model, backend string) {
	model, _ = cmd.Flags().GetString("model")
	backend, _ = cmd.Flags().GetString("backend")
	if cfg == nil || cfg.DefaultModel != "" || cmd.Flags().Changed("model") {
		return model, backend
	}
	want := cfg.Backend
	if cmd.Flags().Changed("backend") {
		want = backend
	}
	if m, b := soleInstalledModel(cfg.Models, want); m != "" {
		return m, b
	}
	return model, backend
}

// addLanguageFlag gives install and plugin-serve enable a --language to fix.
func addLanguageFlag(cmd *cobra.Command) {
	cmd.Flags().String("language", "",
		"Always run the server with this language (e.g. tr, or auto). Without it the server follows language in sound.json")
}

// explicitSettings returns the settings given on cmd's own command line, as
// arguments for plugin-serve. Everything else is left out: an argument stored
// in a service or a plugin entry beats sound.json for good, so a later change
// of the file would do nothing.
func explicitSettings(cmd *cobra.Command) []string {
	var args []string
	for _, name := range []string{"model", "backend", "language", "provider", "remote-url", "remote-model"} {
		f := cmd.Flags().Lookup(name)
		if f == nil || !f.Changed {
			continue
		}
		v := f.Value.String()
		if name == "model" && v != "" {
			v = config.ExpandPath(v)
			if p, err := resolveModelPath(v); err == nil {
				if abs, err := filepath.Abs(p); err == nil { // the server runs in another directory
					v = abs
				}
			}
		}
		args = append(args, "--"+name, v)
	}
	return args
}

// overriddenSettings describes the flags of this plugin-serve that beat a
// different value in sound.json. Services and plugin entries made by v1.5.0 and
// older carry such flags although nobody asked for them.
func overriddenSettings(cmd *cobra.Command, cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	language := cfg.Language
	if language == "" {
		language = "auto"
	}
	var out []string
	for _, s := range []struct{ flag, key, saved string }{
		{"language", "language", language},
		{"model", "default_model", cfg.DefaultModel},
		{"backend", "backend", cfg.Backend},
		{"provider", "execution_provider", cfg.ExecutionProvider},
		{"refine-model", "refine_model", cfg.RefineModel},
	} {
		f := cmd.Flags().Lookup(s.flag)
		if f == nil || !f.Changed || s.saved == "" {
			continue
		}
		v := f.Value.String()
		same := strings.EqualFold(v, s.saved)
		switch s.flag {
		case "language":
			same = same || (v == "" && language == "auto")
		case "model", "refine-model":
			same = config.ExpandPath(v) == config.ExpandPath(s.saved)
		}
		if !same {
			out = append(out, fmt.Sprintf("--%s %s is used, not %s %q from %s", s.flag, v, s.key, s.saved, config.ConfigPath()))
		}
	}
	return out
}
