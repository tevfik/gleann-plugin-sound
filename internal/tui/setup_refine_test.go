package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func TestRecommendedPresetPrefillsWizard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LANG", "tr_TR.UTF-8")
	m := pressSetup(NewSetupModel(nil), keyEnter)
	if m.backend() != "tc" || m.language() != "tr" {
		t.Errorf("backend %q, language %q; want tc and tr", m.backend(), m.language())
	}
	if m.defaultPath != config.TinyASRPath() || m.refinePath != "" {
		t.Errorf("default model %q, refine model %q; want TinyASR alone", m.defaultPath, m.refinePath)
	}
	speech := func(m SetupModel) string {
		return strings.TrimSuffix(strings.Replace(selectedNames(m), ",silero-vad,", ",", 1), ",silero-vad-gguf")
	}
	if s := speech(m); s != "tinyasr-en-ru-uk,tinyasr-tr-az" {
		t.Errorf("selected %s", s)
	}
	// The language is chosen after the preset and decides the packs.
	in := func(m SetupModel, lang string) SetupModel {
		m.phase = phaseLanguage
		m.setLanguage(lang)
		return pressSetup(m, keyEnter)
	}
	welsh := in(m, "cy") // no pack
	if s := speech(welsh); s != "whisper-small-q8-gguf" || filepath.Base(welsh.defaultPath) != "whisper-small-Q8_0.gguf" {
		t.Errorf("Welsh: selected %s, default model %s", s, welsh.defaultPath)
	}
	german := in(welsh, "de")
	if s := speech(german); s != "tinyasr-en-ru-uk,tinyasr-fr-de" || german.defaultPath != config.TinyASRPath() {
		t.Errorf("German after Welsh: selected %s, default model %s", s, german.defaultPath)
	}
}

func TestBuildConfigKeepsUneditedSettings(t *testing.T) {
	base := &config.Config{
		Completed:           true,
		Corrections:         map[string]string{"gılan": "gleann"},
		DictateSpeakerMatch: true,
		SpeakerThreshold:    0.4,
		RefineModel:         "/models/q.gguf",
	}
	m := NewSetupModel(base)
	cfg := m.buildConfig()
	if cfg.Corrections["gılan"] != "gleann" || !cfg.DictateSpeakerMatch || cfg.SpeakerThreshold != 0.4 {
		t.Errorf("setup dropped settings it does not edit: %+v", cfg)
	}
	if cfg.RefineModel != "/models/q.gguf" {
		t.Errorf("refine model = %q, want it kept", cfg.RefineModel)
	}
}

func TestLivePresetPrefillsWizard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := pressSetup(NewSetupModel(nil), keyDown, keyEnter)
	s := selectedNames(m)
	for _, want := range []string{"nemotron-3.5-asr-q8-gguf", config.RecommendedRefineModel, "silero-vad-gguf"} {
		if !strings.Contains(s, want) {
			t.Errorf("%s should be preselected; selected %s", want, s)
		}
	}
	if m.backend() != "tc" || m.refinePath == "" || !strings.Contains(m.defaultPath, "nemotron") {
		t.Errorf("backend %q, default model %q, refine model %q", m.backend(), m.defaultPath, m.refinePath)
	}
}

func TestRefineStepOffAndSkippedForAServer(t *testing.T) {
	build(t, true)
	m := NewSetupModel(&config.Config{Completed: true, Backend: "tc", RefineModel: "/x.gguf"})
	m.phase = phaseRefine
	m.refineCursor = len(m.refineOptions()) - 1 // "Off"
	updated, _ := m.updateRefine(tea.KeyMsg{Type: tea.KeyEnter})
	if sm := updated.(SetupModel); sm.refinePath != "" {
		t.Errorf("Off left refinePath = %q", sm.refinePath)
	}

	w := NewSetupModel(&config.Config{Backend: "openai"})
	w.phase = phaseBackend
	w.advanceOnboarding()
	if w.phase != phaseHotkey {
		t.Errorf("a server: after the backend phase = %v, want hotkey (both model steps skipped)", w.phase)
	}
}
