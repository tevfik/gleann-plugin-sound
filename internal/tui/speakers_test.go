package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
)

func press(m tea.Model, keys ...tea.KeyMsg) SpeakersModel {
	for _, k := range keys {
		m, _ = m.Update(k)
	}
	return m.(SpeakersModel)
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func seeded(t *testing.T, names ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "speakers.json")
	reg, _ := speaker.LoadRegistry(path)
	for _, n := range names {
		if err := reg.Enroll(n, [][]float32{{1, 0}, {1, 0}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	return path
}

var (
	keyUp    = tea.KeyMsg{Type: tea.KeyUp}
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
	keyLeft  = tea.KeyMsg{Type: tea.KeyLeft}
	keyRight = tea.KeyMsg{Type: tea.KeyRight}
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyEsc   = tea.KeyMsg{Type: tea.KeyEsc}
)

// moveTo puts the cursor on the first row of kind.
func moveTo(t *testing.T, m SpeakersModel, kind spRowKind) SpeakersModel {
	t.Helper()
	for i, r := range m.rows() {
		if r.kind == kind {
			m.cursor = i
			return m
		}
	}
	t.Fatalf("no row of kind %d in %+v", kind, m.rows())
	return m
}

func TestSpeakersAddAsksForRecording(t *testing.T) {
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowAdd)
	m = press(m, keyEnter, runes("A"), runes("y"), runes("s"), runes("e"),
		tea.KeyMsg{Type: tea.KeyBackspace}, runes("e"), keyEnter)
	if a, name := m.Action(); a != spActionRecord || name != "Ayse" {
		t.Fatalf("action = %v %q, want record Ayse", a, name)
	}
}

func TestSpeakersEmptyNameDoesNothing(t *testing.T) {
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowAdd)
	m = press(m, keyEnter, keyEnter)
	if a, _ := m.Action(); a != spActionNone {
		t.Fatal("empty name must not start a recording")
	}
}

func TestSpeakersArrowsReachEveryRow(t *testing.T) {
	m := NewSpeakersModel(seeded(t, "Ali"))
	n := len(m.rows())
	for i := 0; i < n+3; i++ {
		m = press(m, keyDown)
	}
	if m.cursor != n-1 || m.rows()[m.cursor].kind != rowBack {
		t.Fatalf("down stops at %d of %d", m.cursor, n)
	}
	m = press(m, keyEnter)
	if !m.Done() {
		t.Fatal("Back must leave the screen")
	}
}

func TestSpeakersReRecordSelected(t *testing.T) {
	m := press(NewSpeakersModel(seeded(t, "Ali", "Veli")), keyDown, keyEnter, keyEnter)
	if a, name := m.Action(); a != spActionRecord || name != "Veli" {
		t.Fatalf("action = %v %q", a, name)
	}
}

func TestSpeakersForgetNeedsConfirmation(t *testing.T) {
	path := seeded(t, "Ali", "Veli")
	// Ali → Forget → Cancel (the default row) keeps him.
	m := press(NewSpeakersModel(path), keyEnter, keyDown, keyEnter, keyEnter)
	if m.reg.Len() != 2 || m.state != spVoice {
		t.Fatalf("cancel must keep the voice and return to its menu: %d voices, state %d", m.reg.Len(), m.state)
	}
	m = press(m, keyEsc)
	m = press(m, keyEnter, keyDown, keyEnter, keyDown, keyEnter)
	if m.reg.Len() != 1 || m.reg.Profiles[0].Name != "Veli" || m.state != spList {
		t.Fatalf("profiles after forget: %+v", m.reg.Profiles)
	}
	again, _ := speaker.LoadRegistry(path)
	if again.Len() != 1 {
		t.Fatalf("forget was not saved: %d", again.Len())
	}
}

func TestSpeakersViewListsVoices(t *testing.T) {
	v := NewSpeakersModel(seeded(t, "Ali")).View()
	if !contains(v, "Ali") || !contains(v, "Add a voice") || !contains(v, "↑/↓ navigate") {
		t.Errorf("view missing content:\n%s", v)
	}
	if !contains(NewSpeakersModel(seeded(t)).View(), "No voices enrolled") {
		t.Error("empty view should explain how to start")
	}
}

func TestSpeakersNamingShowsReadingTextAndTabSwitchesLanguage(t *testing.T) {
	m := NewSpeakersModel(seeded(t))
	m.lang = "en"
	m = press(moveTo(t, m, rowAdd), keyEnter)
	if v := m.View(); !contains(v, "weather is lovely") || !contains(v, "English") {
		t.Fatalf("english text missing:\n%s", v)
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyTab})
	if v := m.View(); !contains(v, "Bugün hava çok güzel") || !contains(v, "Türkçe") {
		t.Fatalf("turkish text missing:\n%s", v)
	}
	if m.Lang() != "tr" {
		t.Fatalf("lang = %q", m.Lang())
	}
	m = press(m, keyRight)
	if m.Lang() != "en" {
		t.Fatalf("tab should cycle back, got %q", m.Lang())
	}
}

func TestSpeakersNameKeepsSingleSpaces(t *testing.T) {
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowAdd)
	m = press(m, keyEnter, runes("Test"), tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}, runes("Kişi"))
	if m.input != "Test Kişi" {
		t.Errorf("name = %q", m.input)
	}
}

// scoreHome gives a test its own sound.json and a dictate daemon that is never
// touched (the transcription rows must not restart it at all).
func scoreHome(t *testing.T) *int {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	if err := config.Save(&config.Config{Completed: true}); err != nil {
		t.Fatal(err)
	}
	restarts := new(int)
	restartDictate = func() (bool, error) { *restarts++; return true, nil }
	t.Cleanup(func() { restartDictate = RestartDaemon })
	return restarts
}

func TestSpeakersShowMatchScoreToggleAndPreview(t *testing.T) {
	restarts := scoreHome(t)
	m := moveTo(t, NewSpeakersModel(seeded(t, "Tevfik")), rowScore)
	if !strings.Contains(m.View(), "Show match score  [off]") || !strings.Contains(m.View(), "Preview: Tevfik  •") {
		t.Fatalf("off view:\n%s", m.View())
	}
	if strings.Contains(m.View(), "Preview: Tevfik (0.82)") {
		t.Fatal("preview shows a score while the option is off")
	}
	m = press(m, keyEnter)
	if !config.Load().SpeakerScore || !m.scoreOn() {
		t.Fatal("toggle on was not saved")
	}
	if v := m.View(); !strings.Contains(v, "Show match score  [on]") || !strings.Contains(v, "Preview: Tevfik (0.82)") {
		t.Fatalf("on view:\n%s", v)
	}
	m = press(m, keyEnter)
	if config.Load().SpeakerScore || m.scoreOn() || strings.Contains(m.View(), "Preview: Tevfik (0.82)") {
		t.Fatal("toggle off was not saved")
	}
	if *restarts != 0 {
		t.Errorf("dictate daemon restarted %d times for a transcript setting", *restarts)
	}
}

func TestSpeakersPreviewWithoutVoices(t *testing.T) {
	scoreHome(t)
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowScore)
	if got := m.preview(); got != "Alex" {
		t.Errorf("off preview = %q", got)
	}
	m = press(m, keyEnter)
	if got := m.preview(); got != "Alex (0.82)" {
		t.Errorf("on preview = %q", got)
	}
}

func TestSpeakersTranscriptionThresholdRow(t *testing.T) {
	restarts := scoreHome(t)
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowTranscribeTh)
	if v := m.View(); !strings.Contains(v, "0.35") || !strings.Contains(v, "(default)") || !strings.Contains(v, "fixed floor of 0.45") {
		t.Fatalf("view:\n%s", v)
	}
	m = press(m, keyRight)
	if got := config.Load().SpeakerThreshold; got != 0.40 {
		t.Errorf("after →: %.2f, want 0.40", got)
	}
	m = press(m, keyLeft, keyLeft)
	if got := config.Load().SpeakerThreshold; got != 0.30 {
		t.Errorf("after ← ←: %.2f, want 0.30", got)
	}
	if strings.Contains(rowLine(m.View(), "Transcription match threshold"), "(default)") {
		t.Error("0.30 is not the default")
	}
	m = press(m, keyEnter) // reset: stored as unset
	if c := config.Load(); c.SpeakerThreshold != 0 {
		t.Errorf("reset stored %.2f", c.SpeakerThreshold)
	}
	m = press(m, keyRight, keyLeft) // back on the default stays unset
	if c := config.Load(); c.SpeakerThreshold != 0 {
		t.Errorf("default stored explicitly: %.2f", c.SpeakerThreshold)
	}
	// Bounds of the schema: 0.20 to 0.95.
	for i := 0; i < 20; i++ {
		m = press(m, keyLeft)
	}
	if got := config.Load().SpeakerThreshold; got != 0.20 {
		t.Errorf("lower bound %.2f", got)
	}
	for i := 0; i < 20; i++ {
		m = press(m, keyRight)
	}
	if got := config.Load().SpeakerThreshold; got != 0.95 {
		t.Errorf("upper bound %.2f", got)
	}
	if *restarts != 0 {
		t.Errorf("dictate daemon restarted %d times", *restarts)
	}
}

func TestSpeakersScoreRowsAreReachableAndOrdered(t *testing.T) {
	scoreHome(t)
	m := NewSpeakersModel(seeded(t, "Ali"))
	var kinds []spRowKind
	for _, r := range m.rows() {
		kinds = append(kinds, r.kind)
	}
	n := len(kinds)
	if kinds[n-5] != rowScore || kinds[n-4] != rowTranscribeTh || kinds[n-3] != rowMethod || kinds[n-2] != rowMerge || kinds[n-1] != rowBack {
		t.Errorf("row order %v", kinds)
	}
	// The dictate threshold row still appears under its toggle only.
	m = moveTo(t, m, rowMatch)
	m = press(m, keyEnter)
	found := false
	for _, r := range m.rows() {
		if r.kind == rowThreshold {
			found = true
		}
	}
	if !found {
		t.Error("dictate threshold row missing with matching on")
	}
}

func TestSpeakersMethodRowSwitchesAndHidesTheMergeRow(t *testing.T) {
	restarts := scoreHome(t)
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowMethod)
	if v := m.View(); !strings.Contains(v, "File labelling") || !strings.Contains(v, "Diarize the whole file") || !strings.Contains(v, "who spoke when") {
		t.Fatalf("view:\n%s", v)
	}
	hasMerge := func(m SpeakersModel) bool {
		for _, r := range m.rows() {
			if r.kind == rowMerge {
				return true
			}
		}
		return false
	}
	if !hasMerge(m) {
		t.Fatal("the merge row belongs to diarize")
	}
	m = press(m, keyEnter)
	if got := config.Load().SpeakerMethod; got != "per-stretch" {
		t.Errorf("enter stored %q, want per-stretch", got)
	}
	if hasMerge(m) || !strings.Contains(m.View(), "every stretch of speech on its own") {
		t.Errorf("per-stretch: merge row still shown or description unchanged:\n%s", m.View())
	}
	m = press(m, keyRight) // two options: wraps back to the default
	if got := config.Load().SpeakerMethod; got != "" {
		t.Errorf("diarize is the default and is stored as unset, got %q", got)
	}
	m = press(m, keyLeft)
	if got := config.Load().SpeakerMethod; got != "per-stretch" {
		t.Errorf("← stored %q", got)
	}
	if !strings.Contains(m.View(), "switch method") {
		t.Error("the method row has its own hint")
	}
	if *restarts != 0 {
		t.Errorf("dictate daemon restarted %d times", *restarts)
	}
}

func TestSpeakersMergeThresholdRow(t *testing.T) {
	scoreHome(t)
	m := moveTo(t, NewSpeakersModel(seeded(t)), rowMerge)
	if v := m.View(); !strings.Contains(rowLine(v, "Diarization merge threshold"), "0.65 ▸  (default)") || !strings.Contains(v, "change threshold") {
		t.Fatalf("view:\n%s", v)
	}
	m = press(m, keyRight)
	if got := config.Load().SpeakerMergeThreshold; got != 0.70 {
		t.Errorf("after →: %.2f, want 0.70", got)
	}
	m = press(m, keyLeft, keyLeft)
	if got := config.Load().SpeakerMergeThreshold; got != 0.60 {
		t.Errorf("after ← ←: %.2f, want 0.60", got)
	}
	if strings.Contains(rowLine(m.View(), "Diarization merge threshold"), "(default)") {
		t.Error("0.60 is not the default")
	}
	m = press(m, keyEnter) // reset
	if got := config.Load().SpeakerMergeThreshold; got != 0 {
		t.Errorf("reset stored %.2f, want unset", got)
	}
	for i := 0; i < 20; i++ {
		m = press(m, keyLeft)
	}
	if got := config.Load().SpeakerMergeThreshold; got != 0.50 {
		t.Errorf("lower bound %.2f", got)
	}
	for i := 0; i < 20; i++ {
		m = press(m, keyRight)
	}
	if got := config.Load().SpeakerMergeThreshold; got != 0.85 {
		t.Errorf("upper bound %.2f", got)
	}
}

// rowLine is the line of view that holds title ("" when there is none).
func rowLine(view, title string) string {
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, title) {
			return l
		}
	}
	return ""
}
