package config

import (
	"os"
	"testing"
)

func TestCatalogListsEveryModelAndRegistersDownloads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_ = os.MkdirAll(ModelsDir(), 0o755)
	_ = os.WriteFile(ModelPath("whisper-tiny-Q8_0.gguf"), []byte("x"), 0o644)

	byID := map[string]bool{}
	groups := map[string]bool{}
	for _, m := range Catalog().List() {
		byID[m.ID] = m.Installed
		groups[m.Group] = true
	}
	if len(byID) < len(AllAvailableModels()) {
		t.Fatalf("catalog has %d models, want all %d", len(byID), len(AllAvailableModels()))
	}
	if !byID["whisper-tiny-q8-gguf"] || byID["whisper-small-q8-gguf"] {
		t.Errorf("installed flags: tiny=%v small=%v", byID["whisper-tiny-q8-gguf"], byID["whisper-small-q8-gguf"])
	}
	for _, g := range []string{"Whisper", "Refiner (checks each utterance)", "Nemotron (live)", "Voice activity detection", "TinyASR (language packs)"} {
		if !groups[g] {
			t.Errorf("no group %q in %v", g, groups)
		}
	}

	m := FindModel("whisper-tiny-q8-gguf")
	if err := RegisterModel(*m); err != nil {
		t.Fatal(err)
	}
	_ = RegisterModel(*m) // twice: listed once
	_ = RegisterModel(SileroVADModel())
	if c := Load(); len(c.Models) != 1 || c.Models[0].Path != ModelPath("whisper-tiny-Q8_0.gguf") {
		t.Errorf("models after registering: %+v", c.Models)
	}
}
