package config

import (
	"path/filepath"
	"testing"
)

func TestFallbackModelPath(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	m := FindModel(DefaultModelName)
	if m == nil || !m.Multilingual || BackendForModel(ModelEntry{Name: m.Name, Path: ModelPath(m.FileName)}) != DefaultBackend {
		t.Fatalf("default model = %+v, want a multilingual model of the default backend", m)
	}
	if got := filepath.Base(FallbackModelPath()); got != m.FileName {
		t.Errorf("FallbackModelPath is %s, the default model's file is %s", got, m.FileName)
	}
}
