package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveMapsRemovedEnginesToTheirSuccessors(t *testing.T) {
	tmpHome(t)
	if err := os.MkdirAll(ModelsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	old := ModelPath("ggml-base.en.bin")
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The successor is missing: a clear error, nothing downloaded or touched.
	_, err := Resolve(old, "whisper")
	if err == nil {
		t.Fatal("a GGML model was accepted")
	}
	for _, s := range []string{"ggml-base.en.bin", "models download whisper-base-q8-gguf", "not touched"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error lacks %q: %v", s, err)
		}
	}
	if ents, _ := os.ReadDir(ModelsDir()); len(ents) != 1 {
		t.Errorf("models directory changed: %v", ents)
	}

	// Once it is installed it is used, with the default backend and a note.
	succ := ModelPath("whisper-base-Q8_0.gguf")
	if err := os.WriteFile(succ, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"whisper", "onnx", "", "tc"} {
		e, err := Resolve(old, backend)
		if err != nil || e.Model != succ || e.Backend != DefaultBackend || !strings.Contains(e.Note, "whisper-base-Q8_0.gguf") {
			t.Errorf("Resolve(old, %q) = %+v, %v", backend, e, err)
		}
	}
	if _, err := os.Stat(old); err != nil {
		t.Error("the old model was removed")
	}

	// Current settings pass through unchanged and without a note.
	for _, c := range [][2]string{{succ, "tc"}, {"/elsewhere/my.gguf", "tc"}, {"", "tc"}, {"ggml-base.bin", "openai"}, {"whisper-1", "openai"}} {
		e, err := Resolve(c[0], c[1])
		if err != nil || e.Model != c[0] || e.Backend != c[1] || e.Note != "" {
			t.Errorf("Resolve(%q, %q) = %+v, %v", c[0], c[1], e, err)
		}
	}
	// Only the backend's name is out of date.
	if e, err := Resolve(succ, "nemotron"); err != nil || e.Model != succ || e.Backend != DefaultBackend || e.Note == "" {
		t.Errorf("removed backend with a current model: %+v, %v", e, err)
	}
	// A file no engine of this version loads.
	for _, m := range []string{filepath.Join(ModelsDir(), "my-bundle"), "/x/ggml-custom.bin"} {
		if _, err := Resolve(m, "tc"); err == nil || !strings.Contains(err.Error(), "not a GGUF file") {
			t.Errorf("Resolve(%q): %v", m, err)
		}
	}
}

// A sound.json written for a removed engine loads with the default backend;
// the file itself is not rewritten.
func TestLoadForgetsARemovedBackend(t *testing.T) {
	tmpHome(t)
	if err := os.MkdirAll(DefaultDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	const file = `{"default_model":"/m/ggml-small.bin","backend":"whisper","execution_provider":"cuda","completed":true}`
	if err := os.WriteFile(ConfigPath(), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Load()
	if c == nil || c.Backend != "" || c.DefaultModel != "/m/ggml-small.bin" || c.ExecutionProvider != "cuda" {
		t.Fatalf("loaded %+v", c)
	}
	if b, _ := os.ReadFile(ConfigPath()); string(b) != file {
		t.Errorf("sound.json was rewritten: %s", b)
	}
}

func TestFindModelKnowsTheOldIDs(t *testing.T) {
	for name, want := range map[string]string{
		"base": "whisper-base-q8-gguf", "Small-q5_1": "whisper-small-q8-gguf", "tiny.en": "whisper-tiny-q8-gguf",
		"large-v3-turbo-q8_0": "whisper-large-v3-turbo-q8-gguf", "onnx-medium.en": "whisper-medium-q8-gguf",
		"nemotron-3.5-asr-int4": "nemotron-3.5-asr-q8-gguf", "ggml-base.bin": "whisper-base-q8-gguf",
		"whisper-base-q8-gguf": "whisper-base-q8-gguf", "whisper-base-Q8_0.gguf": "whisper-base-q8-gguf",
		"silero-vad": "silero-vad",
	} {
		if m := FindModel(name); m == nil || m.Name != want {
			t.Errorf("FindModel(%q) = %v, want %s", name, m, want)
		}
	}
	for _, name := range []string{"", "basement", "onnx-huge", "whisper", "gguf"} {
		if m := FindModel(name); m != nil {
			t.Errorf("FindModel(%q) = %s", name, m.Name)
		}
	}
}
