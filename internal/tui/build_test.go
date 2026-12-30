package tui

import (
	"strings"
	"testing"
)

// build sets which build the test sees (the desktop build has the commands
// that use a microphone, hotkeys and the keyboard) and puts it back.
func build(t *testing.T, desktop bool) {
	t.Helper()
	prev := desktopBuild
	desktopBuild = desktop
	t.Cleanup(func() { desktopBuild = prev })
}

// The server build offers nothing that needs a microphone, hotkeys or the
// keyboard: no such menu entries, and the wizard asks for neither a hotkey
// nor an audio source.
func TestServerBuildLeavesOutTheDesktop(t *testing.T) {
	build(t, false)
	for _, it := range buildPostSetupMenuItems() {
		switch it.screen {
		case ScreenDictate, ScreenListen, ScreenDaemonToggle, ScreenTest, ScreenSpeakers:
			t.Errorf("menu offers %q", it.title)
		}
	}
	m := NewSetupModel(nil) // first-time setup, not an edit from the overview
	for _, p := range onboardingOrder {
		if (p == phaseHotkey || p == phaseOutput || p == phaseAudioSource) && m.phaseApplies(p) {
			t.Errorf("the wizard asks for phase %d", p)
		}
	}
	m.phase = phaseRefine
	m.advanceOnboarding()
	if m.phase != phaseSummary {
		t.Errorf("after the refiner: phase %d, want the summary", m.phase)
	}
	if !m.goBackOnboarding() || m.phase != phaseRefine {
		t.Errorf("back from the summary: phase %d, want the refiner", m.phase)
	}
	for i, it := range overviewItems {
		if (it.phase == phaseHotkey || it.phase == phaseOutput || it.phase == phaseAudioSource) && m.overviewRowShown(i) {
			t.Errorf("the overview shows %q", it.label)
		}
	}

	// Nor do the texts promise dictation.
	for _, p := range []setupPhase{phasePreset, phaseRefine} {
		w := NewSetupModel(nil)
		w.phase = p
		if v := strings.ToLower(w.View()); strings.Contains(v, "dictat") || strings.Contains(v, "type live") {
			t.Errorf("step %d of the server build speaks of dictation:\n%s", p, v)
		}
	}

	// Install: no sudo for an input group and no dictate daemon, neither
	// shown, nor reachable, nor selected.
	im := NewInstallModel()
	for range im.options {
		if o := im.options[im.cursor]; o.hidden {
			t.Errorf("the cursor reached the hidden option %q", o.label)
		}
		im.moveCursor(1)
	}
	view := im.View()
	for _, o := range im.options {
		if !strings.Contains(o.label, "input group") && !strings.Contains(o.label, "daemon") {
			continue
		}
		if !o.hidden || o.selected || strings.Contains(view, o.label) {
			t.Errorf("install offers %q (hidden %v, selected %v)", o.label, o.hidden, o.selected)
		}
	}
}

// The desktop build keeps them.
func TestDesktopBuildKeepsThem(t *testing.T) {
	build(t, true)
	var titles []string
	for _, it := range buildPostSetupMenuItems() {
		titles = append(titles, it.title)
	}
	if got := strings.Join(titles, ","); !strings.Contains(got, "Dictate") || !strings.Contains(got, "Listen") {
		t.Errorf("menu: %s", got)
	}
	m := NewSetupModel(nil)
	m.phase = phaseRefine
	m.advanceOnboarding()
	if m.phase != phaseHotkey {
		t.Errorf("after the refiner: phase %d, want the hotkey", m.phase)
	}
	m.phase = phaseOutput
	m.advanceOnboarding()
	if m.phase != phaseAudioSource {
		t.Errorf("after the output directory: phase %d, want the audio source", m.phase)
	}
	if view := NewInstallModel().View(); !strings.Contains(view, "Setup input group") || !strings.Contains(view, "Start dictate daemon") {
		t.Errorf("install does not offer the input group and the daemon:\n%s", view)
	}
}
