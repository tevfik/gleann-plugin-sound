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
	{Name: "base", Path: "/m/ggml-base.bin"},
	{Name: "small", Path: "/m/ggml-small.bin"},
}

// "Save & Exit" without touching anything keeps every setting, also those the
// wizard has no row for.
func TestSetupSaveKeepsValuesItDoesNotOffer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for name, cfg := range map[string]config.Config{
		"remote backend": {Backend: "openai", RemoteURL: "http://localhost:8000", DefaultModel: "/m/ggml-base.bin", Models: threeModels},
		"other language": {Backend: "whisper", Language: "nl", DefaultModel: "/m/ggml-base.bin", Models: threeModels},
		"own model file": {Backend: "whisper", DefaultModel: "/elsewhere/my.bin", Models: threeModels},
		"no model list":  {Backend: "whisper", DefaultModel: "/elsewhere/my.bin"},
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
	cfg := &config.Config{Completed: true, Backend: "whisper", DefaultModel: "/m/ggml-base.bin", Models: threeModels}
	open := func() SetupModel { return openSetting(t, NewSetupModel(cfg), phaseDefaultModel) }
	if got := pressSetup(open(), keyEnter).buildConfig().DefaultModel; got != cfg.DefaultModel {
		t.Errorf("enter on the unchanged row saved %q, want %q", got, cfg.DefaultModel)
	}
	if got := pressSetup(open(), keyDown, keyEnter).buildConfig().DefaultModel; got != "/m/ggml-small.bin" {
		t.Errorf("the second row saved %q", got)
	}
	if got := pressSetup(open(), keyDown, keyEsc).buildConfig().DefaultModel; got != cfg.DefaultModel {
		t.Errorf("esc saved %q, want %q", got, cfg.DefaultModel)
	}
	// Confirming the backend that is already set is not a change either.
	cfg2 := *cfg
	cfg2.DefaultModel = "/m/ggml-small.bin"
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
	m := NewSetupModel(&config.Config{Completed: true, Backend: "whisper"})
	for range overviewItems {
		if overviewItems[m.overviewCursor].phase == phaseExecutionProvider {
			t.Fatal("the cursor is on the hidden execution provider row")
		}
		m = pressSetup(m, keyDown)
	}
	if overviewItems[m.overviewCursor].phase != phaseSummary {
		t.Error("the last row was not reached")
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
