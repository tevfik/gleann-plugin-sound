package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/tcasr"
)

// ── Preset (first step of a fresh setup) ───────────────────────
//
// A preset only pre-fills the later steps (models, backend, language,
// refiner); every one of them is still shown and can be changed.

type setupPreset struct {
	title string
	desc  string
}

func setupPresets() []setupPreset {
	use, live := "live dictation", "types as you speak"
	if !desktopBuild { // it only transcribes for other programs
		use, live = "live text", "gives live text"
	}
	return []setupPreset{
		{
			title: "Recommended — TinyASR language packs (30-40 MB each)",
			desc: "The packs of your language and English. As accurate as Whisper turbo on long Turkish recordings " +
				"(11 % word errors) and many times faster than real time. Live text appears after each pause. Needs gleann-asr-helper.",
		},
		{
			title: "Words while you speak — " + use + " with Nemotron",
			desc: "Nemotron streaming " + live + "; Qwen3-ASR-1.7B checks each utterance. " +
				"~3 GB download, slower on recordings. Needs gleann-asr-helper.",
		},
		{
			title: "Custom — choose every setting yourself",
			desc:  "No model is preselected.",
		},
	}
}

func (m *SetupModel) selectAvailable(name string) {
	for i, a := range m.available {
		if a.Name == name {
			m.selected[i] = true
		}
	}
}

func (m *SetupModel) setBackend(name string) {
	for i, b := range m.backendOptions {
		if b == name {
			m.backendCursor = i
		}
	}
}

// setLanguage selects a language, also one that is not in the list.
func (m *SetupModel) setLanguage(code string) {
	if c, err := config.CheckLanguage(code); err == nil {
		code = c
	}
	for i, l := range m.languages {
		if l.code == code {
			m.langCursor = i
			return
		}
	}
	m.langCursor = len(m.languages)
	m.languages = append(m.languages, langOption{code: code, name: config.LanguageLabel(code)})
}

// applyPreset pre-fills the wizard for preset i. It starts from the existing
// configuration, so a preset that was looked at before leaves nothing behind.
func (m *SetupModel) applyPreset(i int) {
	m.prefillFromBase()
	if i > 1 {
		return
	}
	m.selectAvailable("silero-vad")
	m.selectAvailable("silero-vad-gguf")
	m.setBackend("tc")
	switch i {
	case 0:
		m.byLanguage = true
		m.refinePath = ""
		m.selectForLanguage()
	case 1:
		m.selectAvailable("nemotron-3.5-asr-q8-gguf")
		m.selectAvailable(config.RecommendedRefineModel)
		m.defaultPath = config.ModelPath("nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf")
		for _, r := range config.AvailableRefineModels() {
			if r.Name == config.RecommendedRefineModel {
				m.refinePath = config.ModelPath(r.FileName)
			}
		}
	}
}

// selectForLanguage selects the speech model of the recommended preset, in
// place of the one it selected for another language: the TinyASR packs of the
// chosen language and of English, or Whisper small for a language without one.
func (m *SetupModel) selectForLanguage() {
	for i, a := range m.available {
		if m.picked[a.Name] && !config.IsModelDownloaded(a.FileName) {
			delete(m.selected, i)
		}
	}
	m.picked = map[string]bool{}
	pick := func(w config.WhisperModel) {
		m.selectAvailable(w.Name)
		m.picked[w.Name] = true
		m.defaultPath = config.Entry(w).Path
	}
	for _, w := range config.DefaultModels(m.spokenLanguage()) {
		switch {
		case config.IsVADModel(w.Name):
		case w.Name == config.WhisperFallbackName: // small is far more accurate, and there is someone to wait for it
			pick(*config.FindModel("whisper-small-q8-gguf"))
		default:
			pick(w)
		}
	}
}

func (m SetupModel) updatePreset(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.presetCursor > 0 {
			m.presetCursor--
		}
	case "down", "j":
		if m.presetCursor < len(setupPresets())-1 {
			m.presetCursor++
		}
	case "enter":
		m.applyPreset(m.presetCursor)
		m.finishPhase()
	}
	return m, nil
}

func (m SetupModel) viewPreset() screen {
	scr := screen{
		head:   m.head("How will you use gleann-plugin-sound?", "A preset fills in the next steps; you can still change each one."),
		active: m.presetCursor,
		foot:   StatusBarStyle.Render("  ↑/↓ navigate • enter choose • esc quit"),
	}
	var titles []string
	for _, p := range setupPresets() {
		titles = append(titles, p.title)
	}
	for i, title := range m.list(titles, m.presetCursor) {
		scr.rows = append(scr.rows, title+"\n"+wrap(DescStyle, setupPresets()[i].desc, m.width))
	}
	if m.presetCursor < 2 {
		scr.foot = m.helperWarning() + scr.foot
	}
	return scr
}

// ── Refine model ───────────────────────────────────────────────

// refineOption is one row of the refiner step.
type refineOption struct {
	label    string
	path     string               // model to use (download target for download rows)
	download *config.WhisperModel // not downloaded yet: fetch it first
	custom   bool                 // type a path
	off      bool
}

func (m SetupModel) refineOptions() []refineOption {
	var opts []refineOption
	advice := " — recommended"
	if config.IsTinyASR(m.defaultPath) {
		advice = ""
	}
	for _, r := range config.AvailableRefineModels() {
		r := r
		path := config.ModelPath(r.FileName)
		if config.IsModelDownloaded(r.FileName) {
			opts = append(opts, refineOption{label: "Qwen3-ASR-1.7B Q8" + advice + " ✓ downloaded", path: path})
		} else {
			opts = append(opts, refineOption{label: "Download Qwen3-ASR-1.7B Q8 (" + r.Size + ") and use it" + advice, path: path, download: &r})
		}
	}
	off := "Off — faster, far less accurate"
	switch {
	case config.IsTinyASR(m.defaultPath):
		off = "Off — recommended: TinyASR alone was more accurate on Turkish"
	case desktopBuild:
		off = "Off — type live words immediately (faster, far less accurate)"
	}
	return append(opts, refineOption{label: "Use my own GGUF file…", custom: true}, refineOption{label: off, off: true})
}

// prefillRefineCursor points the cursor at the current refine_model.
func (m *SetupModel) prefillRefineCursor() {
	opts := m.refineOptions()
	for i, o := range opts {
		switch {
		case m.refinePath == "" && o.off,
			m.refinePath != "" && o.path == m.refinePath:
			m.refineCursor = i
			return
		}
	}
	if m.refinePath != "" { // a file outside the catalog
		for i, o := range opts {
			if o.custom {
				m.refineCursor, m.refineInput = i, m.refinePath
			}
		}
	}
}

func (m SetupModel) updateRefine(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.refineCustom {
		switch msg.String() {
		case "enter":
			p := config.ExpandPath(strings.TrimSpace(m.refineInput))
			if _, err := os.Stat(p); err != nil {
				m.refineErr = fmt.Sprintf("cannot read %s", p)
				return m, nil
			}
			m.refinePath, m.refineCustom, m.refineErr = p, false, ""
			m.finishPhase()
		case "backspace":
			if r := []rune(m.refineInput); len(r) > 0 {
				m.refineInput = string(r[:len(r)-1])
			}
		default:
			m.refineInput += typedText(msg)
		}
		return m, nil
	}

	opts := m.refineOptions()
	switch msg.String() {
	case "up", "k":
		if m.refineCursor > 0 {
			m.refineCursor--
		}
	case "down", "j":
		if m.refineCursor < len(opts)-1 {
			m.refineCursor++
		}
	case "enter":
		o := opts[m.refineCursor]
		m.refineErr = ""
		switch {
		case o.off:
			m.refinePath = ""
			m.finishPhase()
		case o.custom:
			m.refineCustom = true
		case o.download != nil:
			// Fetch it, then come back here with the model downloaded.
			m.refineNext = o.path
			m.afterDownload = phaseRefine
			m.downloadQ, m.downloadErr = nil, ""
			m.phase = phaseDownloading
			return m, m.startDownload(*o.download)
		default:
			m.refinePath = o.path
			m.finishPhase()
		}
	}
	return m, nil
}

func (m SetupModel) viewRefine() screen {
	var labels []string
	for _, o := range m.refineOptions() {
		labels = append(labels, o.label)
	}
	typing := ""
	if desktopBuild {
		typing = "Dictation then types the checked text after each pause instead of word by word. "
	}
	scr := screen{
		head: m.head("Accuracy — refine model:",
			"A second, more accurate model re-transcribes each utterance after a pause. "+typing+
				"Measured on conversational Turkish: the live words of Nemotron 39 % word errors, refined 17 %."),
		rows:   m.list(labels, m.refineCursor),
		active: m.refineCursor,
	}
	if m.refineCustom {
		scr.foot = "\n" + lipgloss.NewStyle().Foreground(ColorAccent).Render("  GGUF path: "+clipStart(m.refineInput, max(m.width-16, 0))+"█") + "\n" +
			lipgloss.NewStyle().Foreground(ColorDimFg).Render("  A Qwen3-ASR GGUF, e.g. from huggingface.co/handy-computer") + "\n"
	}
	scr.foot += m.notice(ErrorBadge, m.refineErr) + m.helperWarning()
	if m.refineCustom {
		scr.foot += StatusBarStyle.Render("  type the path • enter use it • esc back to the list")
	} else {
		scr.foot += selectHint
	}
	return scr
}

// refineSummary is the refiner setting for the overview and summary.
func (m SetupModel) refineSummary() string {
	if m.refinePath == "" {
		return "off"
	}
	return filepath.Base(m.refinePath)
}

// helperWarning explains how to get the sidecar the tc backend and the
// refiner run in, when it is missing.
func (m SetupModel) helperWarning() string {
	if _, err := tcasr.FindHelper(); err == nil {
		return ""
	}
	return m.notice(lipgloss.NewStyle().Foreground(ColorAccent),
		"⚠ gleann-asr-helper was not found. Local models and the refiner run in it. Get it with "+
			"'gleann-plugin-sound helper install' (Linux), or build it from the source tree with "+
			"'make asr-helper' (needs cmake and libopenblas-dev).")
}
