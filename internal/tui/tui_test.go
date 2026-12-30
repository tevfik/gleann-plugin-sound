package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// TestMain keeps the tests away from the settings and models of the user who
// runs them; a test that writes sets its own HOME.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "tui-test")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"GLEANN_CONFIG_DIR", "LC_ALL", "LC_MESSAGES", "LANG"} {
		_ = os.Unsetenv(k)
	}
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("USERPROFILE", home)
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// ── Home Model Tests ───────────────────────────────────────────

func TestHomeModelInit(t *testing.T) {
	m := NewHomeModel()
	if m.Quitting() {
		t.Error("new HomeModel should not be quitting")
	}
	if m.Chosen() != ScreenHome {
		t.Errorf("initial screen = %v, want ScreenHome", m.Chosen())
	}
}

func TestHomeModelNavigation(t *testing.T) {
	m := NewHomeModel()

	// First item selected by default.
	view := m.View()
	if view == "" {
		t.Error("View() returned empty string")
	}

	// Navigate down.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = updated.(HomeModel)

	// Navigate up.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = updated.(HomeModel)

	// Quit with q.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m = updated.(HomeModel)
	if !m.Quitting() {
		t.Error("pressing q should set quitting")
	}
	if cmd == nil {
		t.Error("quit should return a command")
	}
}

func TestHomeModelSelectSetup(t *testing.T) {
	// Use explicit nil config so menu is pre-setup (Setup + Quit).
	m := NewHomeModelWithConfig(nil)
	// Press enter on first item (Setup).
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(HomeModel)
	if m.Chosen() != ScreenSetup {
		t.Errorf("chosen = %v, want ScreenSetup", m.Chosen())
	}
	if cmd == nil {
		t.Error("enter should return a quit command")
	}
}

// ── Setup Model Tests ──────────────────────────────────────────

func TestSetupModelInit(t *testing.T) {
	m := NewSetupModel(nil)
	if m.Cancelled() {
		t.Error("new SetupModel should not be cancelled")
	}
	if m.Done() {
		t.Error("new SetupModel should not be done")
	}
	if m.phase != phasePreset {
		t.Errorf("initial phase = %v, want phasePreset", m.phase)
	}
}

// pastPreset picks the "Custom" preset, landing on the model list unchanged.
func pastPreset(t *testing.T, m SetupModel) SetupModel {
	t.Helper()
	m.presetCursor = len(setupPresets()) - 1
	sm := pressSetup(m, keyEnter)
	if sm.phase != phaseLanguage {
		t.Fatalf("after the preset phase = %v, want phaseLanguage", sm.phase)
	}
	sm = pressSetup(sm, keyEnter)
	if sm.phase != phaseModelSelect {
		t.Fatalf("after the language phase = %v, want phaseModelSelect", sm.phase)
	}
	return sm
}

func TestSetupModelWithExistingConfig(t *testing.T) {
	cfg := &config.Config{
		Language: "tr",
		Hotkey:   "ctrl+alt+space",
	}
	m := NewSetupModel(cfg)

	// Language cursor should match "tr".
	if m.langCursor == 0 {
		t.Error("langCursor should not be 0 when config has language=tr")
	}

	// Hotkey should be pre-filled from config.
	if m.hotkeyPresets[m.hotkeyCursor].value != "ctrl+alt+space" {
		t.Errorf("hotkey preset value = %q, want ctrl+alt+space", m.hotkeyPresets[m.hotkeyCursor].value)
	}
}

func TestSetupModelCancel(t *testing.T) {
	m := NewSetupModel(nil)
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	sm := updated.(SetupModel)
	if !sm.Cancelled() {
		t.Error("ctrl+c should cancel setup")
	}
}

func TestSetupModelNavigation(t *testing.T) {
	m := pastPreset(t, NewSetupModel(nil))

	// Navigate model list.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	sm := updated.(SetupModel)
	if sm.modelCursor != 1 {
		t.Errorf("modelCursor = %d, want 1", sm.modelCursor)
	}

	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyUp})
	sm = updated.(SetupModel)
	if sm.modelCursor != 0 {
		t.Errorf("modelCursor = %d, want 0", sm.modelCursor)
	}
}

func TestSetupModelToggle(t *testing.T) {
	m := pastPreset(t, NewSetupModel(nil))

	// Toggle first model.
	wasSel := m.selected[0]
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	sm := updated.(SetupModel)
	if sm.selected[0] == wasSel {
		t.Error("space should toggle model selection")
	}
}

func TestSetupModelView(t *testing.T) {
	m := NewSetupModel(nil)
	v := m.View()
	if v == "" {
		t.Error("View() returned empty")
	}
}

// ── Install Model Tests ────────────────────────────────────────

func TestInstallModelInit(t *testing.T) {
	m := NewInstallModel()
	if m.Done() {
		t.Error("new InstallModel should not be done")
	}
	if m.Cancelled() {
		t.Error("new InstallModel should not be cancelled")
	}
	if m.uninstall {
		t.Error("NewInstallModel should not be uninstall")
	}
}

func TestUninstallModelInit(t *testing.T) {
	m := NewUninstallModel()
	if !m.uninstall {
		t.Error("NewUninstallModel should be uninstall")
	}
}

func TestInstallModelNavigation(t *testing.T) {
	m := NewInstallModel()

	// Navigate down.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	im := updated.(InstallModel)
	if im.cursor != 1 {
		t.Errorf("cursor = %d, want 1", im.cursor)
	}

	// Toggle.
	was := im.options[1].selected
	updated, _ = im.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	im = updated.(InstallModel)
	if im.options[1].selected == was {
		t.Error("space should toggle option")
	}
}

func TestInstallModelCancel(t *testing.T) {
	m := NewInstallModel()
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	im := updated.(InstallModel)
	if !im.Cancelled() {
		t.Error("esc should cancel install")
	}
}

func TestInstallModelView(t *testing.T) {
	m := NewInstallModel()
	v := m.View()
	if v == "" {
		t.Error("View() returned empty")
	}
}

// ── Shell Completion Tests ─────────────────────────────────────

func TestCompletionFor(t *testing.T) {
	old := CompletionScript
	defer func() { CompletionScript = old }()

	CompletionScript = nil
	if got := completionFor("bash"); got != "" {
		t.Errorf("without a generator completionFor = %q, want empty", got)
	}

	CompletionScript = func(shell string) (string, error) { return "# " + shell, nil }
	for _, shell := range []string{"bash", "zsh", "fish"} {
		if got := completionFor(shell); got != "# "+shell {
			t.Errorf("completionFor(%q) = %q", shell, got)
		}
	}

	CompletionScript = func(string) (string, error) { return "x", fmt.Errorf("boom") }
	if got := completionFor("bash"); got != "" {
		t.Errorf("failing generator: completionFor = %q, want empty", got)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(s) > 0 && containsStr(s, sub))
}

func containsStr(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ── Home Model Config-Aware Tests ──────────────────────────────

func TestHomeModelPreSetup(t *testing.T) {
	if got := titles(NewHomeModelWithConfig(nil)); got != "Setup,Update,Quit" {
		t.Errorf("menu before setup: %s", got)
	}
}

func TestHomeModelPostSetup(t *testing.T) {
	build(t, true)
	cfg := &config.Config{Completed: true, DefaultModel: "test", Language: "tr", Hotkey: "ctrl+space"}
	m := NewHomeModelWithConfig(cfg)
	// What only the desktop build has comes first; the rest is the same in both
	// builds and in the other gleann plugins.
	const common = "Serve,Models,Setup,Settings,Update,Install,Uninstall,Quit"
	if got := titles(m); got != "Dictate,Listen,Daemon,Test,Speakers,"+common {
		t.Errorf("desktop menu: %s", got)
	}
	desktopBuild = false
	if got := titles(NewHomeModelWithConfig(cfg)); got != common {
		t.Errorf("server menu: %s", got)
	}
	// Config should be accessible.
	if m.Config() == nil {
		t.Error("Config() should not be nil")
	}
	if m.Config().Language != "tr" {
		t.Errorf("Config().Language = %q, want tr", m.Config().Language)
	}
}

// titles are the menu entries without their state ("Serve (Enable)").
func titles(m HomeModel) string {
	var out []string
	for _, it := range m.items {
		title, _, _ := strings.Cut(it.title, " (")
		out = append(out, title)
	}
	return strings.Join(out, ",")
}

func TestHomeModelSelectDaemon(t *testing.T) {
	build(t, true)
	cfg := &config.Config{Completed: true}
	m := NewHomeModelWithConfig(cfg)
	for range 2 { // to the Daemon item
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = updated.(HomeModel)
	}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	h := updated.(HomeModel)
	if h.Chosen() != ScreenDaemonToggle {
		t.Errorf("chosen = %v, want ScreenDaemonToggle", h.Chosen())
	}
	if cmd == nil {
		t.Error("enter should return a command")
	}
}

func TestHomeModelPostSetupSelectDictate(t *testing.T) {
	build(t, true)
	cfg := &config.Config{Completed: true}
	m := NewHomeModelWithConfig(cfg)
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	h := updated.(HomeModel)
	if h.Chosen() != ScreenDictate {
		t.Errorf("chosen = %v, want ScreenDictate", h.Chosen())
	}
	if cmd == nil {
		t.Error("enter should return a command")
	}
}

func TestHomeModelStatusLine(t *testing.T) {
	build(t, true)
	cfg := &config.Config{Completed: true, Language: "tr", Hotkey: "ctrl+space",
		Models: []config.ModelEntry{{Name: "small"}}}
	m := NewHomeModelWithConfig(cfg)
	v := m.View()
	if !containsStr(v, "small") {
		t.Error("View should show model name in status line")
	}
	if !containsStr(v, "tr") {
		t.Error("View should show language in status line")
	}
	if !containsStr(v, "ctrl+space") {
		t.Error("View should show hotkey in status line")
	}
	cfg.Hotkey = ""
	if s := NewHomeModelWithConfig(cfg).status(); !strings.Contains(s, "hotkey: "+config.DefaultHotkey) {
		t.Errorf("status without a hotkey: %s", s)
	}
	desktopBuild = false
	if s := NewHomeModelWithConfig(cfg).status(); strings.Contains(s, "hotkey") {
		t.Errorf("the server build has no hotkey: %s", s)
	}
}

// ── Hotkey Preset Tests ────────────────────────────────────────

func TestHotkeyPresetSelection(t *testing.T) {
	build(t, true)
	m := NewSetupModel(nil)
	m.phase = phaseHotkey

	// Default cursor should be at first preset (ctrl+shift+space).
	if m.hotkeyCursor != 0 {
		t.Errorf("hotkeyCursor = %d, want 0", m.hotkeyCursor)
	}

	// Navigate down to second preset.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	sm := updated.(SetupModel)
	if sm.hotkeyCursor != 1 {
		t.Errorf("hotkeyCursor = %d, want 1", sm.hotkeyCursor)
	}

	// Select it (enter) — should advance to the output phase.
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	sm = updated.(SetupModel)
	if sm.phase != phaseOutput {
		t.Errorf("phase = %d, want phaseOutput", sm.phase)
	}
	if sm.selectedHotkey() != "ctrl+alt+space" {
		t.Errorf("selectedHotkey = %q, want ctrl+alt+space", sm.selectedHotkey())
	}
}

func TestHotkeyCustomInput(t *testing.T) {
	m := NewSetupModel(nil)
	m.phase = phaseHotkey

	// Navigate to last item (Custom…).
	for i := 0; i < len(defaultHotkeyPresets)-1; i++ {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = updated.(SetupModel)
	}

	// Select Custom.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	sm := updated.(SetupModel)
	if !sm.hotkeyCustom {
		t.Error("selecting Custom should enable hotkeyCustom")
	}

	// Type "f5".
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	sm = updated.(SetupModel)
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	sm = updated.(SetupModel)
	if sm.hotkeyInput != "f5" {
		t.Errorf("hotkeyInput = %q, want f5", sm.hotkeyInput)
	}

	// Backspace should remove last char.
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	sm = updated.(SetupModel)
	if sm.hotkeyInput != "f" {
		t.Errorf("hotkeyInput after backspace = %q, want f", sm.hotkeyInput)
	}

	// Backspace on empty should go back to list.
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	sm = updated.(SetupModel)
	updated, _ = sm.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	sm = updated.(SetupModel)
	if sm.hotkeyCustom {
		t.Error("backspace on empty input should exit custom mode")
	}
}

func TestHotkeyViewPresets(t *testing.T) {
	m := NewSetupModel(nil)
	m.phase = phaseHotkey
	v := m.View()
	if !containsStr(v, "Ctrl+Shift+Space") {
		t.Error("hotkey view should show preset options")
	}
	if !containsStr(v, "Custom") {
		t.Error("hotkey view should show Custom option")
	}
}

func TestHotkeyViewCustomInput(t *testing.T) {
	m := NewSetupModel(nil)
	m.phase = phaseHotkey
	m.hotkeyCustom = true
	m.hotkeyInput = "ctrl+f5"
	v := m.View()
	if !containsStr(v, "ctrl+f5") {
		t.Error("hotkey view should show custom input")
	}
}

// ── Style Tests ────────────────────────────────────────────────

func TestLogo(t *testing.T) {
	logo := Logo()
	if logo == "" {
		t.Error("Logo() returned empty")
	}
}
