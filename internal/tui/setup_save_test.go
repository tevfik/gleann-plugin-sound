package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

var (
	keySpace = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	keyQ     = runes("q")
)

// saved gives the test a home of its own with cfg in it.
func saved(t *testing.T, cfg config.Config) *config.Config {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	if err := config.Save(&cfg); err != nil {
		t.Fatal(err)
	}
	return config.Load()
}

// downloaded puts an empty file where the catalog model lies.
func downloaded(t *testing.T, name string) string {
	t.Helper()
	path := config.ModelPath(config.FindModel(name).FileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func selectedNames(m SetupModel) string {
	var out []string
	for i, a := range m.available {
		if m.selected[i] {
			out = append(out, a.Name)
		}
	}
	return strings.Join(out, ",")
}

// Setup writes only what was changed in it: what the web form or a command
// changed while it was open stays.
func TestSetupKeepsWhatChangedMeanwhile(t *testing.T) {
	build(t, true)
	m := NewSetupModel(saved(t, config.Config{Completed: true, Language: "tr", DefaultModel: "/m/a.gguf", Hotkey: "f9"}))
	other := config.Load()
	other.DefaultModel, other.Hotkey, other.RemoteAPIKey = "/m/b.gguf", "f10", "k"
	other.Models = []config.ModelEntry{{Name: "b", Path: "/m/b.gguf"}}
	if err := config.Save(other); err != nil {
		t.Fatal(err)
	}
	m = pressSetup(openSetting(t, m, phaseLanguage), keyDown, keyEnter)
	got := openSetting(t, m, phaseSummary).Result()
	if got.Language != "en" {
		t.Errorf("language = %q, want the one chosen in Setup", got.Language)
	}
	if got.DefaultModel != "/m/b.gguf" || got.Hotkey != "f10" || got.RemoteAPIKey != "k" || len(got.Models) != 1 {
		t.Errorf("a change made meanwhile was lost: %+v", got)
	}
}

// Nothing is written that the build does not ask, nor a default nobody chose.
func TestSetupWritesOnlyWhatItAsked(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		build(t, desktop)
		cfg := saved(t, config.Config{Completed: true, Language: "tr"})
		if got := NewSetupModel(cfg).buildConfig(); got.OutputDir != "" || got.Hotkey != "" || got.AudioSource != "" || got.Backend != "" {
			t.Errorf("desktop %v: saving without a change stored %+v", desktop, got)
		}
	}
	build(t, false)
	first := NewSetupModel(nil)
	if got := first.buildConfig(); got.OutputDir != "" || got.Hotkey != "" || !got.Completed {
		t.Errorf("a first setup of the server build stored %+v", got)
	}
}

func TestServerNeedsNoModel(t *testing.T) {
	build(t, false)
	m := NewSetupModel(saved(t, config.Config{Backend: "openai", RemoteURL: "http://localhost:1", DefaultModel: "/m/a.gguf"}))
	m = pressSetup(pastPreset(t, m), keyEnter) // no model selected
	if m.phase != phaseBackend {
		t.Fatalf("after the models: phase %d (%s), want the backend", m.phase, m.downloadErr)
	}
	if m = pressSetup(m, keyEnter); m.phase != phaseSummary {
		t.Fatalf("after the backend: phase %d, want the summary", m.phase)
	}
	if got := m.buildConfig(); got.Backend != "openai" || got.DefaultModel != "/m/a.gguf" {
		t.Errorf("stored %+v", got)
	}
	m.isReconfigure = true
	for i, it := range overviewItems {
		if (it.phase == phaseDefaultModel || it.phase == phaseRefine) && m.overviewRowShown(i) {
			t.Errorf("the overview shows %q for a server", it.label)
		}
	}
}

// Going back and choosing another preset leaves nothing of the first one.
func TestPresetsDoNotAddUp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LANG", "")
	m := pressSetup(NewSetupModel(nil), keyEnter)
	if s := selectedNames(m); !strings.HasPrefix(s, "tinyasr-en-ru-uk,silero") || m.refinePath != "" {
		t.Fatalf("recommended: %s", s)
	}
	live := pressSetup(m, keyEsc, keyDown, keyEnter)
	if s := selectedNames(live); strings.Contains(s, "tinyasr") || !strings.Contains(s, "nemotron") {
		t.Errorf("live after recommended selects %s", s)
	}
	live = pressSetup(live, keyEnter) // the language decides nothing here
	if s := selectedNames(live); strings.Contains(s, "tinyasr") {
		t.Errorf("live after its language step selects %s", s)
	}
	custom := pressSetup(m, keyEsc, keyDown, keyDown, keyEnter)
	if s := selectedNames(custom); s != "" || custom.refinePath != "" || custom.defaultPath != "" {
		t.Errorf("custom after recommended: models %q, refine %q, default %q", s, custom.refinePath, custom.defaultPath)
	}
}

// The language is asked first, and the language packs offered are those of it.
func TestLanguageComesBeforeTheModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LANG", "fi_FI.UTF-8")
	m := pressSetup(NewSetupModel(nil), keyEnter)
	if m.phase != phaseLanguage || m.language() != "fi" || m.languageName() != "Finnish" {
		t.Fatalf("phase %d, language %q (%s)", m.phase, m.language(), m.languageName())
	}
	offers := func(m SetupModel, lang string) bool {
		pack, _ := config.TinyASRPackFor(lang)
		for _, a := range m.available {
			if a.Name == pack.Name {
				return true
			}
		}
		return false
	}
	if !offers(m, "fi") {
		t.Error("the Finnish pack is not offered on a Finnish system")
	}
	m.langCursor = 1 // Türkçe
	m = pressSetup(m, keyEnter)
	if m.phase != phaseModelSelect || !offers(m, "tr") || offers(m, "fi") {
		t.Errorf("after choosing Turkish: phase %d, packs tr %v fi %v", m.phase, offers(m, "tr"), offers(m, "fi"))
	}
	if s := selectedNames(m); !strings.Contains(s, "tinyasr-tr-az") || !strings.Contains(s, "silero") {
		t.Error("the preset's selection was lost")
	}
	for lang, want := range map[string]string{"C.UTF-8": "", "POSIX": "", "de_AT@euro": "de", "pt_BR.UTF-8": "pt"} {
		t.Setenv("LANG", lang)
		if got := config.SystemLanguage(); got != want {
			t.Errorf("LANG=%s: language %q, want %q", lang, got, want)
		}
	}
}

// Esc leaves a step without what was moved in it; only enter chooses. q does
// the same where nothing is typed.
func TestEscUndoesAStep(t *testing.T) {
	build(t, true)
	cfg := saved(t, config.Config{Completed: true, Language: "tr", Hotkey: "f9", OutputDir: "/out", AudioSource: "speaker"})
	for _, back := range []tea.KeyMsg{keyEsc, keyQ} {
		m := NewSetupModel(cfg)
		for _, p := range []setupPhase{phaseLanguage, phaseHotkey, phaseAudioSource} {
			m = pressSetup(openSetting(t, m, p), keyUp, back)
			if m.phase != phaseOverview {
				t.Fatalf("%s in step %d leads to %d", back, p, m.phase)
			}
		}
		if m.choices() != m.opened {
			t.Errorf("after %s: %+v, want %+v", back, m.choices(), m.opened)
		}
	}
	m := openSetting(t, NewSetupModel(cfg), phaseOutput)
	m = pressSetup(m, runes("e"), runes("q"), keyEsc)
	if m.phase != phaseOutput || m.outputDir != "/out" {
		t.Errorf("esc while typing: phase %d, directory %q", m.phase, m.outputDir)
	}
	m = openSetting(t, NewSetupModel(&config.Config{Completed: true}), phaseHotkey)
	m.hotkeyCustom = true
	m = pressSetup(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ctrl+alt+d"), Paste: true})
	if m.hotkeyInput != "ctrl+alt+d" {
		t.Errorf("a pasted hotkey gives %q", m.hotkeyInput)
	}
}

func TestDownloadFailuresAreShown(t *testing.T) {
	path := downloadedRefiner(t)
	boom := errors.New("HTTP 503")
	small := *config.FindModel("whisper-small-q8-gguf")

	// A failed model download stays on the list.
	m := NewSetupModel(nil)
	m.phase = phaseDownloading
	next, _ := m.Update(downloadDoneMsg{model: small, err: boom})
	m = next.(SetupModel)
	if v := m.View(); m.phase != phaseModelSelect || !strings.Contains(v, "HTTP 503") {
		t.Errorf("phase %d:\n%s", m.phase, v)
	}

	// Esc stops the download, which reports it.
	m.phase, m.downloadErr = phaseDownloading, ""
	m.downloadQ = []config.WhisperModel{small}
	stopped := false
	m.stop = func() { stopped = true }
	m = pressSetup(m, keyEsc)
	next, cmd := m.Update(downloadDoneMsg{model: small, err: context.Canceled})
	m = next.(SetupModel)
	if !stopped || cmd != nil || m.phase != phaseModelSelect || len(m.downloadQ) != 0 || !strings.Contains(m.View(), "stopped") {
		t.Errorf("stopped %v, phase %d, queue %d", stopped, m.phase, len(m.downloadQ))
	}

	// A failed refine model download keeps the refine model there was.
	r := NewSetupModel(&config.Config{Completed: true, RefineModel: path})
	r.phase, r.afterDownload, r.refineNext, r.returnPhase = phaseDownloading, phaseRefine, "/new.gguf", phaseOverview
	next, _ = r.Update(downloadDoneMsg{model: small, err: boom})
	r = next.(SetupModel)
	if r.phase != phaseRefine || r.refinePath != path || !strings.Contains(r.View(), "HTTP 503") {
		t.Errorf("phase %d, refine model %q", r.phase, r.refinePath)
	}
}

// downloadedRefiner makes a home with a refine model of the user in it.
func downloadedRefiner(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(os.Getenv("HOME"), "own.gguf")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestModelListSaysWhatItDoes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := pressSetup(pastPreset(t, NewSetupModel(nil)), keyEnter)
	if v := m.View(); m.phase != phaseModelSelect || !strings.Contains(v, "Select at least one speech model") {
		t.Errorf("enter with nothing selected: phase %d\n%s", m.phase, v)
	}

	whisper := slices.IndexFunc(m.available, func(a config.WhisperModel) bool { return a.Name == "whisper-tiny-q8-gguf" })
	path := downloaded(t, m.available[whisper].Name)
	m = pastPreset(t, NewSetupModel(nil))
	m.modelCursor = whisper
	m = pressSetup(m, keySpace)
	if !m.selected[whisper] || !strings.Contains(m.View(), "Already downloaded: "+path) {
		t.Errorf("space on a downloaded model:\n%s", m.View())
	}
	// Enter goes on with it.
	if m = pressSetup(m, keyEnter); m.phase != phaseDefaultModel || m.defaultModel() != path {
		t.Errorf("phase %d, model %q", m.phase, m.defaultModel())
	}
}

// Without a model the Model row leads to the list, and from there back to the
// overview.
func TestEmptyModelStepLeadsToTheList(t *testing.T) {
	cfg := saved(t, config.Config{Completed: true})
	m := openSetting(t, NewSetupModel(cfg), phaseDefaultModel)
	if v := m.View(); !strings.Contains(v, "enter go to the model list") {
		t.Errorf("view:\n%s", v)
	}
	if m = pressSetup(m, keyEnter); m.phase != phaseModelSelect {
		t.Fatalf("enter leads to phase %d", m.phase)
	}
	if m = pressSetup(m, keyEsc); m.phase != phaseOverview {
		t.Errorf("esc leads to phase %d", m.phase)
	}
}

// A default model of a removed engine becomes its successor once that is
// there; the stored value changes only by a choice.
func TestDefaultModelOfARemovedEngine(t *testing.T) {
	cfg := saved(t, config.Config{Completed: true, DefaultModel: "/m/ggml-small.bin"})
	if w := strings.Join(NewHomeModelWithConfig(cfg).warnings, " "); !strings.Contains(w, "models download whisper-small-q8-gguf") {
		t.Errorf("the home screen does not warn: %q", w)
	}
	path := downloaded(t, "whisper-small-q8-gguf")
	m := NewSetupModel(cfg)
	if m.defaultModel() != path || m.buildConfig().DefaultModel != "/m/ggml-small.bin" {
		t.Errorf("model %q, stored %q", m.defaultModel(), m.buildConfig().DefaultModel)
	}
	if w := NewHomeModelWithConfig(cfg).warnings; len(w) != 0 {
		t.Errorf("warnings although the replacement is there: %q", w)
	}
}

func TestHomeNamesADamagedConfig(t *testing.T) {
	saved(t, config.Config{Completed: true})
	if err := os.WriteFile(config.ConfigPath(), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v := NewHomeModel().View(); !strings.Contains(v, "is not valid") {
		t.Errorf("view:\n%s", v)
	}
}
