package main

import (
	"os"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func TestModelsVerifyExitsNonZeroOnMismatchAndChangesNothing(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	_ = os.MkdirAll(config.ModelsDir(), 0o755)
	p := config.ModelPath("ggml-tiny.bin")
	_ = os.WriteFile(p, []byte("not the pinned model"), 0o644)

	cmd := newModelsVerifyCmd()
	cmd.SetArgs([]string{"tiny"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("want mismatch error, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "not the pinned model" {
		t.Error("verify modified the file")
	}

	// A model that is not installed is only "missing": exit 0.
	cmd = newModelsVerifyCmd()
	cmd.SetArgs([]string{"base.en"})
	if err := cmd.Execute(); err != nil {
		t.Errorf("missing file must not fail: %v", err)
	}
	// Unknown id is an error.
	cmd = newModelsVerifyCmd()
	cmd.SetArgs([]string{"nope"})
	if err := cmd.Execute(); err == nil {
		t.Error("unknown model accepted")
	}
}
