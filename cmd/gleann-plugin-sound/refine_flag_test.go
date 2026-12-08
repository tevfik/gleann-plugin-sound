package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRefineModelFor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".gleann")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sound.json"), []byte(`{"refine_model":"cfg.gguf"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ backend, flag, want string }{
		{"openai", "", ""},             // explicit openai: the configured refine model is not used
		{"openai", "x.gguf", "x.gguf"}, // an explicit flag still wins
		{"openai", "off", ""},          // off stays off
		{"whisper", "", "cfg.gguf"},    // other backends unchanged
		{"tc", "", "cfg.gguf"},
		{"whisper", "off", ""},
		{"whisper", "y.gguf", "y.gguf"},
	}
	for _, c := range cases {
		if got := resolveRefineModelFor(c.backend, c.flag); got != c.want {
			t.Errorf("backend %q flag %q: got %q want %q", c.backend, c.flag, got, c.want)
		}
	}
}
