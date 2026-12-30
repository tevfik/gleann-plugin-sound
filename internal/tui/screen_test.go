package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// fits checks that a view is complete in a terminal of 80x24: what does not
// fit is cut by the renderer, the top lines first.
func fits(t *testing.T, name, view string, want ...string) {
	t.Helper()
	l := strings.Split(view, "\n")
	if len(l) > 24 {
		t.Errorf("%s: %d lines", name, len(l))
	}
	for _, s := range l {
		if lipgloss.Width(s) > 80 {
			t.Errorf("%s: %d columns: %s", name, lipgloss.Width(s), s)
		}
	}
	for _, w := range want {
		if !strings.Contains(view, w) {
			t.Errorf("%s: %q is not shown:\n%s", name, w, view)
		}
	}
}

func TestScreensFitASmallTerminal(t *testing.T) {
	size := tea.WindowSizeMsg{Width: 80, Height: 24}
	for _, desktop := range []bool{true, false} {
		build(t, desktop)
		cfg := saved(t, config.Config{Completed: true, Backend: "openai", DictateSpeakerMatch: true, Models: threeModels})

		var m tea.Model = NewHomeModelWithConfig(cfg)
		m, _ = m.Update(size)
		for _, it := range m.(HomeModel).items {
			fits(t, "home", m.View(), "▸ "+it.icon+" "+it.title, "q quit", "companion for gleann")
			m, _ = m.Update(keyDown)
		}

		m, _ = NewSettingsModel().Update(size)
		for _, key := range m.(SettingsModel).rows() {
			want := "▸ ← Back"
			if key != "" {
				want = "▸ " + m.(SettingsModel).field(key).Label
			}
			fits(t, "settings", m.View(), want, "⚙  Settings", "esc back")
			m, _ = m.Update(keyDown)
		}

		for _, im := range []InstallModel{NewInstallModel(), NewUninstallModel()} {
			m, _ = im.Update(size)
			for _, o := range im.options {
				if o.hidden {
					continue
				}
				fits(t, "install", m.View(), "▸ ", o.label, "esc cancel")
				m, _ = m.Update(keyDown)
			}
		}
	}

	m, _ := NewSpeakersModel(seeded(t, "Ali", "Veli", "Can")).Update(size)
	for range m.(SpeakersModel).rows() {
		fits(t, "speakers", m.View(), "▸ ", "Speakers", "esc back")
		m, _ = m.Update(keyDown)
	}
	m = press(m, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyUp, keyEnter)
	fits(t, "voice", m.View(), "Re-record", "esc back")
	m = press(m, keyDown, keyEnter)
	fits(t, "forget", m.View(), "▸ Cancel")
	m = moveTo(t, press(m, keyEsc, keyEsc), rowAdd)
	m = press(m, append([]tea.KeyMsg{keyEnter}, typeKeys(strings.Repeat("long name ", 12)+"end")...)...)
	fits(t, "naming", m.View(), "end█", "esc cancel")
}

func TestSetupFitsASmallTerminal(t *testing.T) {
	build(t, true)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "") // without gleann-asr-helper: its warning takes room
	open := NewSetupModel(nil)
	open.width, open.height = 80, 24
	open.modelNotice, open.downloadErr = "", strings.Repeat("a long error message ", 8)
	for _, p := range append([]setupPhase{phaseOverview}, onboardingOrder...) {
		m := open
		m.phase = p
		n := map[setupPhase]int{phasePreset: len(setupPresets()), phaseLanguage: len(m.languages), phaseModelSelect: len(m.available),
			phaseRefine: len(m.refineOptions()), phaseHotkey: len(m.hotkeyPresets), phaseOverview: len(overviewItems)}[p]
		for range max(n, 1) {
			want := []string{" gleann-plugin-sound Setup "}
			if n > 0 {
				want = append(want, "▸ ")
			}
			fits(t, fmt.Sprint("setup step ", p), m.View(), want...)
			m = pressSetup(m, keyDown)
		}
	}
	m := open
	m.phase, m.hotkeyCustom, m.hotkeyErr = phaseHotkey, true, strings.Repeat("a long error message ", 8)
	m.hotkeyInput = strings.Repeat("ctrl+", 40) + "x"
	fits(t, "hotkey input", m.View(), "+x█")
	m.phase, m.outputEditing, m.outputDir = phaseOutput, true, strings.Repeat("/path", 40)+"/end"
	fits(t, "output input", m.View(), "/end█")
	m.phase, m.refineCustom, m.refineInput = phaseRefine, true, m.outputDir
	fits(t, "refine input", m.View(), "/end█")
}

func TestSettingsInputFits(t *testing.T) {
	m := settingsAt(t, &config.Config{Completed: true}, "hotkey")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = pressSettings(next, append([]tea.KeyMsg{keyEnter}, typeKeys(strings.Repeat("+ctrl", 30)+"+end")...)...)
	fits(t, "input", m.View(), "+end")
}

// The reset key is offered only where it does something.
func TestResetHintOnlyWhereItWorks(t *testing.T) {
	for key, want := range map[string]bool{"default_model": false, "hotkey": true, "speaker_threshold": true} {
		m := settingsAt(t, &config.Config{Completed: true, DefaultModel: "/m"}, key)
		if got := strings.Contains(m.hint(key), "del reset"); got != want {
			t.Errorf("%s: reset offered %v, want %v", key, got, want)
		}
	}
}

func TestWindowKeepsTheActiveRow(t *testing.T) {
	var rows []string
	for i := range 40 {
		rows = append(rows, fmt.Sprint("row ", i, "."))
	}
	for i := range rows {
		for room := 1; room < 45; room++ {
			got := window(rows, i, i+1, room)
			if len(got) > max(room, 1) || !strings.Contains(strings.Join(got, "\n"), rows[i]) {
				t.Fatalf("row %d in %d lines: %q", i, room, got)
			}
		}
	}
}
