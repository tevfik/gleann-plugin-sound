package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func pressSetup(m tea.Model, keys ...tea.KeyMsg) SetupModel {
	for _, k := range keys {
		m, _ = m.Update(k)
	}
	return m.(SetupModel)
}

func typeKeys(s string) (out []tea.KeyMsg) {
	for _, r := range s {
		if r == ' ' {
			out = append(out, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
			continue
		}
		out = append(out, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return out
}

// openSetting opens the overview row of phase.
func openSetting(t *testing.T, m SetupModel, phase setupPhase) SetupModel {
	t.Helper()
	for i, it := range overviewItems {
		if it.phase == phase {
			m.overviewCursor = i
			return pressSetup(m, keyEnter)
		}
	}
	t.Fatalf("no overview row for phase %d", phase)
	return m
}

var threeModels = []config.ModelEntry{
	{Name: "nemotron-3.5-asr-q8-gguf", Path: "/m/nemotron.gguf"},
	{Name: "whisper-base-q8-gguf", Path: "/m/whisper-base.gguf"},
	{Name: "whisper-small-q8-gguf", Path: "/m/whisper-small.gguf"},
}

// "Save & Exit" without touching anything keeps every setting, also those the
// wizard has no row for.
func TestSetupSaveKeepsValuesItDoesNotOffer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for name, cfg := range map[string]config.Config{
		"remote backend": {Backend: "openai", RemoteURL: "http://localhost:8000", DefaultModel: "/m/whisper-base.gguf", Models: threeModels},
		"other language": {Backend: "tc", Language: "nl", DefaultModel: "/m/whisper-base.gguf", Models: threeModels},
		"own model file": {Backend: "tc", DefaultModel: "/elsewhere/my.gguf", Models: threeModels},
		"no model list":  {Backend: "tc", DefaultModel: "/elsewhere/my.gguf"},
	} {
		cfg.Completed = true
		got := openSetting(t, NewSetupModel(&cfg), phaseSummary).Result()
		if got == nil || got.Backend != cfg.Backend || got.Language != cfg.Language || got.DefaultModel != cfg.DefaultModel {
			t.Errorf("%s: saved %+v, want backend %q, language %q, model %q", name, got, cfg.Backend, cfg.Language, cfg.DefaultModel)
		}
	}
}

// The list shows only the backend's models; the cursor must stand on the
// default one, and only Enter may change it.
func TestSetupDefaultModelCursor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{Completed: true, Backend: "tc", DefaultModel: "/m/whisper-base.gguf", Models: threeModels}
	open := func() SetupModel { return openSetting(t, NewSetupModel(cfg), phaseDefaultModel) }
	if got := pressSetup(open(), keyEnter).buildConfig().DefaultModel; got != cfg.DefaultModel {
		t.Errorf("enter on the unchanged row saved %q, want %q", got, cfg.DefaultModel)
	}
	if got := pressSetup(open(), keyDown, keyEnter).buildConfig().DefaultModel; got != "/m/whisper-small.gguf" {
		t.Errorf("the row below saved %q", got)
	}
	if got := pressSetup(open(), keyDown, keyEsc).buildConfig().DefaultModel; got != cfg.DefaultModel {
		t.Errorf("esc saved %q, want %q", got, cfg.DefaultModel)
	}
	// Confirming the backend that is already set is not a change either.
	cfg2 := *cfg
	cfg2.Backend, cfg2.DefaultModel = "openai", "/m/whisper-small.gguf"
	if got := pressSetup(openSetting(t, NewSetupModel(&cfg2), phaseBackend), keyEnter).buildConfig().DefaultModel; got != cfg2.DefaultModel {
		t.Errorf("enter on the unchanged backend saved the model %q, want %q", got, cfg2.DefaultModel)
	}
}

func TestSetupCustomHotkeyIsCheckedAndKept(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{Completed: true, Hotkey: "ctrl+alt+d"}
	if got := pressSetup(openSetting(t, NewSetupModel(cfg), phaseHotkey), keyEsc, keyEsc).buildConfig().Hotkey; got != "ctrl+alt+d" {
		t.Errorf("looking at the hotkey changed it to %q", got)
	}
	m := openSetting(t, NewSetupModel(cfg), phaseHotkey)
	m.hotkeyInput = ""
	m = pressSetup(m, append(typeKeys("ctrl+banana"), keyEnter)...)
	if m.phase != phaseHotkey || m.hotkeyErr == "" {
		t.Errorf("a hotkey dictate cannot use was accepted (phase %d)", m.phase)
	}
}

// Typed and pasted paths may hold spaces and any letters.
func TestSetupPathInputs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := openSetting(t, NewSetupModel(&config.Config{Completed: true}), phaseOutput)
	m.outputDir, m.outputEditing = "", true
	m = pressSetup(m, typeKeys("/s é")...)
	m = pressSetup(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/notes"), Paste: true})
	if m.outputDir != "/s é/notes" {
		t.Errorf("output directory = %q", m.outputDir)
	}
	m.outputDir = "/é"
	if m = pressSetup(m, tea.KeyMsg{Type: tea.KeyBackspace}); m.outputDir != "/" {
		t.Errorf("backspace left %q", m.outputDir)
	}

	r := openSetting(t, NewSetupModel(&config.Config{Completed: true, Backend: "tc"}), phaseRefine)
	r.refineCustom, r.refineInput = true, ""
	if r = pressSetup(r, typeKeys("/my models/q.gguf")...); r.refineInput != "/my models/q.gguf" {
		t.Errorf("refine model path = %q", r.refineInput)
	}
}

func TestSettingsMenuRefusesAnUnusableHotkey(t *testing.T) {
	m := settingsAt(t, &config.Config{Hotkey: "f9", DefaultModel: "/m"}, "hotkey")
	m = pressSettings(m, keyEnter)
	m.input.SetValue("ctrl+banana")
	m = pressSettings(m, keyEnter)
	if m.err == nil || config.Load().Hotkey != "f9" {
		t.Errorf("err = %v, stored hotkey %q", m.err, config.Load().Hotkey)
	}
}

// The cursor never stands on a row that is not shown.
func TestSetupOverviewSkipsHiddenRows(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := NewSetupModel(&config.Config{Completed: true, Backend: "tc"})
	for range overviewItems {
		if overviewItems[m.overviewCursor].phase == phaseBackend {
			t.Fatal("the cursor is on the backend row, which is hidden without a server to choose")
		}
		m = pressSetup(m, keyDown)
	}
	if overviewItems[m.overviewCursor].phase != phaseSummary {
		t.Error("the last row was not reached")
	}
}

// Without a server there is one backend, so the wizard does not ask; with
// one it does. A model of an engine that no longer exists is not offered as
// the default.
func TestSetupBackendStepNeedsAChoice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := NewSetupModel(nil)
	m.phase = phaseModelSelect
	m.advanceOnboarding()
	if m.phase != phaseDefaultModel {
		t.Errorf("after the models comes phase %d, want the default model", m.phase)
	}
	if !m.goBackOnboarding() || m.phase != phaseModelSelect {
		t.Errorf("back from the default model leads to phase %d", m.phase)
	}
	s := NewSetupModel(&config.Config{Backend: "openai"})
	s.phase = phaseModelSelect
	s.advanceOnboarding()
	if s.phase != phaseBackend {
		t.Errorf("with a server: phase %d, want the backend step", s.phase)
	}

	old := &config.Config{Completed: true, DefaultModel: "/m/ggml-base.bin", Models: []config.ModelEntry{
		{Name: "base", Path: "/m/ggml-base.bin"}, {Name: "whisper-small-q8-gguf", Path: "/m/whisper-small.gguf"}}}
	o := NewSetupModel(old)
	if got := o.buildConfig(); got.DefaultModel != "/m/ggml-base.bin" || got.Backend != "" {
		t.Errorf("saving without a change stored model %q with backend %q", got.DefaultModel, got.Backend)
	}
	if v := o.defaultModelName(); !strings.Contains(v, "whisper-base-q8-gguf") {
		t.Errorf("the overview does not name the replacement: %s", v)
	}
	if got := pressSetup(openSetting(t, o, phaseDefaultModel), keyEnter).buildConfig(); got.DefaultModel != "/m/whisper-small.gguf" {
		t.Errorf("the list offers %q", got.DefaultModel)
	}
}

func TestSpeakersMenuNamesADamagedConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Dir(config.ConfigPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigPath(), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewSpeakersModel(filepath.Join(home, "speakers.json"))
	m.save(func(*config.Config) error { return nil })
	if m.err == nil || strings.Contains(m.err.Error(), "run Setup first") {
		t.Errorf("err = %v, want the problem in the file", m.err)
	}
}
