package main

import (
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// rootLikeCmd has --model and --backend with their defaults from sound.json,
// as the root command gives them to every subcommand.
func rootLikeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "x"}
	model, backend := savedDefaults(config.Load())
	cmd.Flags().String("model", model, "")
	cmd.Flags().String("backend", backend, "")
	return cmd
}

// A sound.json written for whisper.cpp keeps working once the GGUF model that
// replaced its model is installed; before that the error names the download.
func TestSettingsOfARemovedEngineAreAdopted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(config.ModelsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	old := config.ModelPath("ggml-small-q5_1.bin")
	_ = os.WriteFile(old, []byte("x"), 0o644)
	const file = `{"default_model":"~/.gleann/models/ggml-small-q5_1.bin","backend":"whisper","execution_provider":"cuda","completed":true}`
	writeSoundConfig(t, home, file)

	cmd := rootLikeCmd()
	adoptSuccessors(cmd)
	if m, _ := cmd.Flags().GetString("model"); m != old {
		t.Errorf("without the successor --model became %q", m)
	}
	m, b := serveEngine(cmd, config.Load())
	_, _, err := localEngine(m, b)
	if err == nil || !strings.Contains(err.Error(), "models download whisper-small-q8-gguf") {
		t.Fatalf("localEngine: %v", err)
	}

	succ := config.ModelPath("whisper-small-Q8_0.gguf")
	_ = os.WriteFile(succ, []byte("x"), 0o644)
	cmd = rootLikeCmd()
	adoptSuccessors(cmd)
	m, b = serveEngine(cmd, config.Load())
	if m != succ || b != "tc" {
		t.Errorf("with the successor: %q %q, want %q tc", m, b, succ)
	}
	if cmd.Flags().Changed("model") || cmd.Flags().Changed("backend") {
		t.Error("an adopted default counts as given on the command line")
	}
	if over := overriddenSettings(cmd, config.Load()); len(over) != 0 {
		t.Errorf("reported as overriding sound.json: %q", over)
	}
	if path, name, err := localEngine(m, b); err != nil || path != succ || name != "tc" {
		t.Errorf("localEngine: %q %q %v", path, name, err)
	}

	// Flags of an old service entry: --backend whisper --model <ggml> --provider cpu.
	flagged := rootLikeCmd()
	_ = flagged.Flags().Set("model", old)
	_ = flagged.Flags().Set("backend", "whisper")
	adoptSuccessors(flagged)
	if m, b := serveEngine(flagged, config.Load()); m != succ || b != "tc" {
		t.Errorf("old flags: %q %q", m, b)
	}

	// Nothing was written or removed.
	if got, _ := os.ReadFile(config.ConfigPath()); string(got) != file {
		t.Errorf("sound.json was rewritten: %s", got)
	}
	if _, err := os.Stat(old); err != nil {
		t.Error("the old model was removed")
	}
}
