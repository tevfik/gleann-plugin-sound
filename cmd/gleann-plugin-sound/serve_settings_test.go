package main

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// The settings form and an editor write sound.json without "completed", the
// mark of the setup wizard; what they set counts all the same.
func TestSavedDefaultsDoNotNeedCompletedSetup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, completed := range []string{"false", "true"} {
		writeSoundConfig(t, home, `{"default_model":"/m/x.gguf","backend":"tc","execution_provider":"cpu","completed":`+completed+`}`)
		if m, b := savedDefaults(config.Load()); m != config.ExpandPath("/m/x.gguf") || b != "tc" {
			t.Errorf("completed=%s: %q %q", completed, m, b)
		}
	}
	for _, cfg := range []*config.Config{nil, {Language: "tr"}} {
		if m, b := savedDefaults(cfg); m != config.FallbackModelPath() || b != config.DefaultBackend {
			t.Errorf("without settings: %q %q", m, b)
		}
	}
}

// A service or plugin entry of an older version carries flags that beat
// sound.json; the server says so when they differ.
func TestOverriddenSettingsAreReported(t *testing.T) {
	cfg := &config.Config{Language: "", DefaultModel: "/m/a.gguf", Backend: "tc"}
	for _, tc := range []struct {
		flags map[string]string
		want  []string // a word of each message
	}{
		{nil, nil},
		{map[string]string{"language": "auto", "model": "/m/a.gguf", "backend": "tc"}, nil},
		{map[string]string{"language": "tr"}, []string{`--language tr is used, not language "auto"`}},
		{map[string]string{"model": "/m/b.gguf", "backend": "openai"}, []string{"default_model", "--backend openai"}},
		{map[string]string{"refine-model": "off"}, nil}, // sound.json names none
	} {
		cmd := newPluginServeCmd()
		cmd.Flags().String("model", "", "")
		cmd.Flags().String("backend", "", "")
		for k, v := range tc.flags {
			if err := cmd.Flags().Set(k, v); err != nil {
				t.Fatal(err)
			}
		}
		got := overriddenSettings(cmd, cfg)
		if len(got) != len(tc.want) {
			t.Errorf("%v: %q, want %d messages", tc.flags, got, len(tc.want))
			continue
		}
		for i, w := range tc.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%v: %q does not mention %q", tc.flags, got[i], w)
			}
		}
	}
	if got := overriddenSettings(newPluginServeCmd(), nil); got != nil {
		t.Errorf("no sound.json: %q", got)
	}
}
