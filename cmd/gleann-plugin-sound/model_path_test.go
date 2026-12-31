package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// An installation without any model (or with those of a removed engine only)
// is told what to download, not where a file it never named was looked for.
func TestMissingModelMessages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", "")

	_, err := resolveModelPath(config.TinyASRPath())
	if err == nil || !strings.Contains(err.Error(), "no speech model is installed") || !strings.Contains(err.Error(), "models download --default") {
		t.Errorf("without a model: %v", err)
	}
	abs := filepath.Join(home, "gone.gguf")
	if _, err = resolveModelPath(abs); err == nil || strings.Contains(err.Error(), "searched "+abs+" and ") {
		t.Errorf("an absolute path has one place to be: %v", err)
	}
	if _, err = resolveModelPath("gone.gguf"); err == nil || !strings.Contains(err.Error(), config.ModelPath("gone.gguf")) {
		t.Errorf("a file name is also looked for in the models directory: %v", err)
	}
}
