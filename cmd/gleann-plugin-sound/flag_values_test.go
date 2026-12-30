package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func TestSpeakersWindowFlagsAreChecked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{
		{"test", "x.wav", "--window", "0"},
		{"test", "x.wav", "--window", "-3"},
		{"enroll", "Alice", "x.wav", "--windows", "-1"},
		{"record", "Alice", "--windows", "0"},
	} {
		cmd := newSpeakersCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--window") {
			t.Errorf("%v: err = %v, want one about the flag", args, err)
		}
	}
}

// Every hotkey the settings accept must be one dictate can register.
func TestSettingsAndDictateAgreeOnHotkeys(t *testing.T) {
	keys := strings.Fields("space return enter escape esc tab f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11 f12")
	for c := 'a'; c <= 'z'; c++ {
		keys = append(keys, string(c))
	}
	for c := '0'; c <= '9'; c++ {
		keys = append(keys, string(c))
	}
	for _, k := range keys {
		for _, mod := range strings.Fields("ctrl control alt option shift super win cmd meta") {
			s := mod + "+" + k
			if err := config.CheckHotkey(s); err != nil {
				t.Errorf("CheckHotkey(%q) = %v", s, err)
			}
			if _, _, err := parseHotkey(s); err != nil {
				t.Errorf("parseHotkey(%q) = %v", s, err)
			}
		}
	}
	for _, s := range []string{"ctrl", "ctrl+", "ctrl+banana", "f13", "a+b", "ctrl shift a"} {
		if config.CheckHotkey(s) == nil {
			t.Errorf("CheckHotkey(%q) accepted it", s)
		}
	}
}

func TestHotkeyFlagBeatsTheConfig(t *testing.T) {
	cfg := &config.Config{Hotkey: "f9"}
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "f9"},
		{[]string{"--key", "ctrl+alt+space"}, "ctrl+alt+space"}, // also the flag's default
		{[]string{"--key", "f10"}, "f10"},
	} {
		cmd := newDictateCmd()
		if err := cmd.ParseFlags(c.args); err != nil {
			t.Fatal(err)
		}
		if got := dictateHotkey(cmd, cfg); got != c.want {
			t.Errorf("%v: hotkey %q, want %q", c.args, got, c.want)
		}
	}
}

// evaluate finds a model by its file name like the other commands.
func TestEvaluateResolvesTheModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GLEANN_ASR_HELPER", filepath.Join(home, "no-helper")) // the engine itself must not start
	path := filepath.Join(home, ".gleann", "models", "my.gguf")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(model string) error {
		root := &cobra.Command{Use: "x", SilenceUsage: true, SilenceErrors: true}
		root.PersistentFlags().String("model", "", "")
		root.PersistentFlags().String("backend", "tc", "")
		root.AddCommand(newEvaluateCmd())
		root.SetArgs([]string{"evaluate", "--model", model})
		return root.Execute()
	}
	if err := run("missing.gguf"); err == nil || !strings.Contains(err.Error(), "not found on disk") {
		t.Errorf("missing model: %v", err)
	}
	if err := run("my.gguf"); err != nil && strings.Contains(err.Error(), "not found") {
		t.Errorf("model in the models directory: %v", err)
	}
}
