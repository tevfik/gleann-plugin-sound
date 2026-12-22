package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFallbackModelPath(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	m := FindModel(DefaultModelName)
	if m == nil || !m.Multilingual || m.FileName != "ggml-base.bin" {
		t.Fatalf("default model = %+v, want the multilingual base", m)
	}
	want := func(step, file string) {
		t.Helper()
		if got := filepath.Base(FallbackModelPath()); got != file {
			t.Errorf("%s: %s, want %s", step, got, file)
		}
	}
	add := func(file string) {
		t.Helper()
		if err := os.MkdirAll(ModelsDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ModelPath(file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want("nothing installed", "ggml-base.bin")
	add("ggml-base.en.bin")
	want("an older installation", "ggml-base.en.bin")
	add("ggml-base.bin")
	want("both", "ggml-base.bin")
}
