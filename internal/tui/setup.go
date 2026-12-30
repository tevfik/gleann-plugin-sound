package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// ── Wizard phases ──────────────────────────────────────────────
//
// Onboarding order:
//   preset → language → models → download → (backend) → model →
//   refine model → hotkey → output → audio source → summary
//
// The language comes first because it decides which language packs are offered.
// The backend step is shown only to those who have a server (openai) set up
// in Settings; everyone else has the one local backend. A server needs neither
// model step. Hotkey, output and audio source belong to the desktop build.
//
// Reconfiguration (cfg.Completed):
//   overview → (jump to any phase) → overview

type setupPhase int

const (
	phaseOverview     setupPhase = iota // settings overview (reconfigure mode)
	phaseModelSelect                    // select models to download
	phaseDownloading                    // downloading models
	phaseBackend                        // backend selection (tc / openai)
	phaseDefaultModel                   // choose default model
	phaseLanguage                       // language selection
	phaseHotkey                         // hotkey configuration
	phaseOutput                         // output directory for transcriptions
	phaseAudioSource                    // audio source selection (mic / speaker / both)
	phaseSummary                        // summary & confirm
	phasePreset                         // recommended / words while you speak / custom (fresh setup)
	phaseRefine                         // refine model (accuracy), local backend only
)

// onboardingOrder defines the sequential phase order for first-time setup.
// Used by nextPhase/prevPhase to navigate the wizard.
var onboardingOrder = []setupPhase{
	phasePreset,
	phaseLanguage,
	phaseModelSelect,
	phaseDownloading,
	phaseBackend,
	phaseDefaultModel,
	phaseRefine,
	phaseHotkey,
	phaseOutput,
	phaseAudioSource,
	phaseSummary,
}

// ── Messages ───────────────────────────────────────────────────

type downloadDoneMsg struct {
	model config.WhisperModel
	err   error
}

type downloadProgressMsg struct {
	progress config.DownloadProgress
	model    config.WhisperModel
}

// ── Overview items ─────────────────────────────────────────────

type overviewItem struct {
	label string
	phase setupPhase // which phase to jump to
}

// overviewItems are named like the settings they change.
var overviewItems = []overviewItem{
	{settingLabel("language"), phaseLanguage},
	{"Models & downloads", phaseModelSelect},
	{settingLabel("backend"), phaseBackend},
	{settingLabel("default_model"), phaseDefaultModel},
	{settingLabel("refine_model"), phaseRefine},
	{settingLabel("hotkey"), phaseHotkey},
	{settingLabel("output_dir"), phaseOutput},
	{settingLabel("audio_source"), phaseAudioSource},
	{"Save & Exit", phaseSummary},
}

// settingLabel is the name of a setting, the same in every menu and in the
// gleann web UI.
func settingLabel(key string) string {
	f, _ := config.SettingsFor(true).Field(key)
	return f.Label
}

// ── SetupModel ─────────────────────────────────────────────────

type SetupModel struct {
	phase     setupPhase
	width     int
	height    int
	cancelled bool
	done      bool

	// Overview mode (reconfiguration).
	isReconfigure  bool       // true when cfg.Completed was true on entry
	returnPhase    setupPhase // phase to return to after editing (-1 = follow wizard)
	overviewCursor int        // cursor position in overview list

	// Model selection (multi-select).
	available   []config.WhisperModel
	selected    map[int]bool // indices into available
	modelCursor int
	modelNotice string // what the last key did, e.g. on a downloaded model

	// Download progress.
	spinner     spinner.Model
	downloading string // current model name
	downloaded  []string
	downloadErr string
	downloadQ   []config.WhisperModel // queue of models to download
	stop        context.CancelFunc    // stops the running download

	progressCh      chan config.DownloadProgress
	currentFile     string
	bytesRead       int64
	totalBytes      int64
	percent         float64
	speedBPS        float64
	lastProgressMsg string

	// Default model.
	installedModels []config.ModelEntry
	defaultCursor   int    // row in the list of models that fit the backend
	defaultPath     string // the chosen default model (at first the configured one)

	// Language.
	languages  []langOption
	langCursor int

	// Hotkey (preset selection).
	hotkeyPresets []hotkeyOption // available hotkey presets
	hotkeyCursor  int            // cursor position in preset list
	hotkeyCustom  bool           // user is typing custom hotkey string
	hotkeyInput   string         // custom text input buffer
	hotkeyErr     string         // why the typed hotkey was refused

	// Backend selection.
	backendOptions []string // available backends
	backendCursor  int      // cursor position

	// Output directory.
	outputDir     string // output directory for transcription files
	outputEditing bool   // user is editing the path

	// Audio source.
	audioSourceOptions []string // available sources (mic, speaker, both)
	audioSourceCursor  int      // cursor position

	// Preset (fresh setup).
	presetCursor int
	byLanguage   bool            // the recommended preset: the language decides the speech model
	picked       map[string]bool // what it selected

	// Refine model ("" = off).
	refinePath   string
	refineCursor int
	refineCustom bool   // typing a path
	refineInput  string // custom path buffer
	refineErr    string
	refineNext   string // refine model once its download has finished

	// afterDownload, when set, is the phase to return to once a download
	// started from that phase (the refine step) has finished.
	afterDownload setupPhase

	// base is the configuration the wizard started from; settings it does not
	// edit (corrections, speaker options, install state…) are kept on save.
	base *config.Config
	// opened is what the wizard offered at the start: when it changes an
	// existing setup, only values that differ from it are written.
	opened choices
	// entered is what was chosen when the current step was opened; Esc goes
	// back to it. editFrom is the same for a text input.
	entered  chosen
	editFrom string

	// Result.
	result *config.Config
}

type langOption struct {
	code string
	name string
}

// chosen are the parts of the wizard that a step changes while the cursor
// moves.
type chosen struct {
	lang, hotkey, backend, audio int
	hotkeyInput, output          string
}

func (m SetupModel) chosen() chosen {
	return chosen{m.langCursor, m.hotkeyCursor, m.backendCursor, m.audioSourceCursor, m.hotkeyInput, m.outputDir}
}

// restore undoes what the current step changed.
func (m *SetupModel) restore() {
	c := m.entered
	m.langCursor, m.hotkeyCursor, m.backendCursor, m.audioSourceCursor = c.lang, c.hotkey, c.backend, c.audio
	m.hotkeyInput, m.outputDir = c.hotkeyInput, c.output
	m.refineErr, m.hotkeyErr = "", ""
}

type hotkeyOption struct {
	label string
	value string // empty string means "Custom…"
}

var defaultHotkeyPresets = []hotkeyOption{
	{label: "Ctrl+Shift+Space  (recommended)", value: config.DefaultHotkey},
	{label: "Ctrl+Alt+Space", value: "ctrl+alt+space"},
	{label: "Ctrl+Space", value: "ctrl+space"},
	{label: "Super+Space", value: "super+space"},
	{label: "F9", value: "f9"},
	{label: "F10", value: "f10"},
	{label: "Ctrl+F9", value: "ctrl+f9"},
	{label: "Custom…", value: ""},
}

// defaultOutputDir is what a first setup offers.
const defaultOutputDir = "~/.gleann/transcriptions"

func NewSetupModel(existingCfg *config.Config) SetupModel {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(ColorSecondary)

	m := SetupModel{
		phase:              phasePreset,
		returnPhase:        -1,
		spinner:            s,
		hotkeyPresets:      defaultHotkeyPresets,
		backendOptions:     []string{config.DefaultBackend},
		outputDir:          defaultOutputDir,
		audioSourceOptions: []string{"mic", "speaker", "both"},
		base:               existingCfg,
	}
	for _, o := range config.Languages {
		m.languages = append(m.languages, langOption{code: o.Value, name: o.Label})
	}
	if existingCfg != nil {
		m.isReconfigure = existingCfg.Completed
		if existingCfg.Backend == "openai" {
			// Its server is entered in Settings, so the wizard offers it only
			// to those who have it.
			m.backendOptions = append(m.backendOptions, "openai")
		}
		if existingCfg.OutputDir != "" || m.isReconfigure {
			m.outputDir = existingCfg.OutputDir
		}
		m.audioSourceCursor = max(0, slices.Index(m.audioSourceOptions, existingCfg.AudioSource))
		m.prefillHotkey(existingCfg.Hotkey)
	}
	m.prefillFromBase()
	if m.isReconfigure {
		m.phase = phaseOverview
		m.installedModels = slices.Clone(existingCfg.Models)
		m.prefillDefaultCursor()
	}
	m.opened = m.choices()
	m.entered = m.chosen()
	return m
}

// prefillFromBase sets language, backend and models to those of the existing
// configuration, or to nothing chosen yet.
func (m *SetupModel) prefillFromBase() {
	base := config.Config{Language: config.SystemLanguage()}
	if m.base != nil {
		base = *m.base
		if !base.Completed && base.Language == "" {
			base.Language = config.SystemLanguage()
		}
	}
	m.setLanguage(base.Language)
	m.backendCursor = 0
	m.setBackend(base.Backend)
	m.defaultPath = base.DefaultModel
	m.refinePath = config.ExpandPath(base.RefineModel)
	m.available, m.selected = nil, nil
	m.byLanguage, m.picked = false, nil
	m.offerModels()
	m.prefillRefineCursor()
}

// prefillHotkey points the hotkey step at the configured key.
func (m *SetupModel) prefillHotkey(key string) {
	if key == "" {
		return
	}
	for i, p := range m.hotkeyPresets {
		if p.value == key {
			m.hotkeyCursor = i
			return
		}
	}
	m.hotkeyCursor = len(m.hotkeyPresets) - 1 // "Custom…"
	m.hotkeyCustom, m.hotkeyInput, m.editFrom = true, key, key
}

// offerModels lists the models to download, for the chosen language: the
// TinyASR packs of the languages in use first ("models list" and the model
// catalog have all 38), then the streaming model, Whisper, the refine
// models and voice activity detection. What was selected stays selected, and
// downloaded models always are.
func (m *SetupModel) offerModels() {
	kept := map[string]bool{}
	for i, a := range m.available {
		kept[a.Name] = m.selected[i]
	}
	m.available = config.TinyASRModelsFor(m.spokenLanguage())
	m.available = append(m.available, config.AvailableNemotronModels()...)
	m.available = append(m.available, config.AvailableGGUFModels()...)
	m.available = append(m.available, config.AvailableRefineModels()...)
	if onnxBuild {
		m.available = append(m.available, config.SileroVADModel())
	}
	m.available = append(m.available, config.SileroVADGGUFModel())
	m.selected = map[int]bool{}
	for i, a := range m.available {
		if kept[a.Name] || config.IsModelDownloaded(a.FileName) {
			m.selected[i] = true
		}
	}
	m.modelCursor = min(m.modelCursor, len(m.available)-1)
}

// language is the chosen language setting ("" = auto-detect).
func (m SetupModel) language() string { return m.languages[m.langCursor].code }

// spokenLanguage is the language to have models for: the chosen one, or that of
// the system when the models are to detect it.
func (m SetupModel) spokenLanguage() string {
	if l := m.language(); l != "" {
		return l
	}
	return config.SystemLanguage()
}

// backend is the chosen backend.
func (m SetupModel) backend() string { return m.backendOptions[m.backendCursor] }

// local reports whether models run on this machine; a server has its own.
func (m SetupModel) local() bool { return m.backend() == config.DefaultBackend }

func (m SetupModel) Init() tea.Cmd {
	return m.spinner.Tick
}

func (m SetupModel) Cancelled() bool        { return m.cancelled }
func (m SetupModel) Done() bool             { return m.done }
func (m SetupModel) Result() *config.Config { return m.result }

// ── Phase navigation helpers ──────────────────────────────────

// finishPhase is called when a phase's "enter" action completes.
// In overview mode it returns to the overview; in onboarding mode it advances.
func (m *SetupModel) finishPhase() {
	if m.returnPhase == phaseOverview {
		m.phase = phaseOverview
		m.returnPhase = -1
		return
	}
	// Onboarding: advance to next phase in sequence.
	m.advanceOnboarding()
}

// phaseApplies reports whether the wizard asks for p at all: downloads happen
// inside the model step, one backend leaves nothing to choose, a server needs
// no model, and a hotkey, an output directory and an audio source only mean
// something to the desktop build.
func (m SetupModel) phaseApplies(p setupPhase) bool {
	switch p {
	case phaseDownloading:
		return false
	case phaseBackend:
		return m.backendChoice()
	case phaseDefaultModel, phaseRefine:
		return m.local()
	case phaseHotkey, phaseOutput, phaseAudioSource:
		return desktopBuild
	}
	return true
}

// advanceOnboarding moves to the next phase in onboarding order,
// skipping phases that don't apply.
func (m *SetupModel) advanceOnboarding() {
	idx := -1
	for i, p := range onboardingOrder {
		if p == m.phase {
			idx = i
			break
		}
	}
	next := phaseSummary
	if idx >= 0 {
		for _, p := range onboardingOrder[idx+1:] {
			if m.phaseApplies(p) {
				next = p
				break
			}
		}
	}
	if next == phaseRefine {
		m.prefillRefineCursor()
	}
	m.phase = next
}

// goBackOnboarding moves to the previous phase in onboarding order.
func (m *SetupModel) goBackOnboarding() bool {
	if m.returnPhase == phaseOverview {
		m.phase = phaseOverview
		m.returnPhase = -1
		return true
	}
	idx := -1
	for i, p := range onboardingOrder {
		if p == m.phase {
			idx = i
			break
		}
	}
	for i := idx - 1; i >= 0; i-- {
		if m.phaseApplies(onboardingOrder[i]) {
			m.phase = onboardingOrder[i]
			return true
		}
	}
	return false // at the start
}

// ── Update ─────────────────────────────────────────────────────

func (m SetupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.phase
	next, cmd := m.update(msg)
	sm, ok := next.(SetupModel)
	if !ok || sm.phase == before {
		return next, cmd
	}
	sm.entered, sm.modelNotice = sm.chosen(), ""
	if before == phaseModelSelect {
		sm.downloadErr = ""
	}
	if sm.phase == phaseDefaultModel {
		sm.prefillDefaultCursor() // the list depends on the backend and the downloads
	}
	return sm, cmd
}

func (m SetupModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case downloadProgressMsg:
		p := msg.progress
		if p.FileName != "" {
			m.currentFile = p.FileName
		}
		m.bytesRead = p.BytesRead
		m.totalBytes = p.TotalBytes
		m.percent = p.Percent
		m.speedBPS = p.SpeedBPS
		if p.Message != "" {
			m.lastProgressMsg = p.Message
		}
		return m, waitForDownloadProgress(msg.model, m.progressCh)

	case downloadDoneMsg:
		m.currentFile = ""
		m.bytesRead = 0
		m.totalBytes = 0
		m.percent = 0
		m.speedBPS = 0
		m.lastProgressMsg = ""

		switch {
		case errors.Is(msg.err, context.Canceled):
			m.downloadQ, m.downloadErr = nil, "Download stopped."
		case msg.err != nil:
			m.downloadErr = strings.TrimSpace(m.downloadErr + fmt.Sprintf("\nFailed to download %s: %v", msg.model.Name, msg.err))
		default:
			m.downloaded = append(m.downloaded, msg.model.Name)
			// Only add transcription models to installedModels (not VAD or other utilities).
			if !config.IsVADModel(msg.model.Name) {
				m.addInstalled(config.Entry(msg.model))
			}
		}
		// Download next in queue.
		if len(m.downloadQ) > 0 {
			next := m.downloadQ[0]
			m.downloadQ = m.downloadQ[1:]
			return m, m.startDownload(next)
		}
		m.downloading = ""
		// A download started from the refine step returns there; the refine
		// model changes only when the new one has arrived.
		if m.afterDownload != 0 {
			m.phase, m.afterDownload = m.afterDownload, 0
			m.refineErr, m.downloadErr = m.downloadErr, ""
			if m.refineErr == "" {
				m.refinePath = m.refineNext
			}
			m.prefillRefineCursor()
			return m, nil
		}
		m.modelsReady()
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			if m.stop != nil {
				m.stop()
			}
			m.cancelled = true
			return m, tea.Quit
		}
		if msg.String() == "esc" || (msg.String() == "q" && !m.typing()) {
			switch {
			case m.phase == phaseDownloading:
				// The download reports that it stopped, which leads back.
				if m.stop != nil {
					m.stop()
				}
				return m, nil
			// In a text input, esc goes back to the list with the old text.
			case m.phase == phaseHotkey && m.hotkeyCustom:
				m.hotkeyCustom, m.hotkeyInput, m.hotkeyErr = false, m.editFrom, ""
				return m, nil
			case m.phase == phaseOutput && m.outputEditing:
				m.outputEditing, m.outputDir = false, m.editFrom
				return m, nil
			case m.phase == phaseRefine && m.refineCustom:
				m.refineCustom, m.refineErr = false, ""
				return m, nil
			}
			m.restore()
			if m.phase != phaseOverview && m.goBackOnboarding() {
				return m, nil
			}
			m.cancelled = true
			return m, tea.Quit
		}
		return m.handlePhaseKey(msg)
	}
	return m, nil
}

// typing reports whether keys go into a text input.
func (m SetupModel) typing() bool {
	return m.phase == phaseHotkey && m.hotkeyCustom || m.phase == phaseOutput && m.outputEditing || m.phase == phaseRefine && m.refineCustom
}

func (m SetupModel) handlePhaseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.phase {
	case phaseOverview:
		return m.updateOverview(msg)
	case phaseModelSelect:
		return m.updateModelSelect(msg)
	case phaseDefaultModel:
		return m.updateDefaultModel(msg)
	case phaseLanguage:
		return m.updateLanguage(msg)
	case phaseHotkey:
		return m.updateHotkey(msg)
	case phaseBackend:
		return m.updateBackend(msg)
	case phaseOutput:
		return m.updateOutput(msg)
	case phaseAudioSource:
		return m.updateAudioSource(msg)
	case phaseSummary:
		return m.updateSummary(msg)
	case phasePreset:
		return m.updatePreset(msg)
	case phaseRefine:
		return m.updateRefine(msg)
	}
	return m, nil
}

// ── Overview (reconfigure mode) ────────────────────────────────

// backendChoice reports whether there is a backend to choose: only for those
// who have a server set up, next to the local backend.
func (m SetupModel) backendChoice() bool { return len(m.backendOptions) > 1 }

// overviewRowShown reports whether row i applies, like the step it opens.
func (m SetupModel) overviewRowShown(i int) bool {
	p := overviewItems[i].phase
	return p == phaseModelSelect || m.phaseApplies(p)
}

// moveOverview moves the overview cursor to the next visible row in direction d.
func (m *SetupModel) moveOverview(d int) {
	for i := m.overviewCursor + d; i >= 0 && i < len(overviewItems); i += d {
		if m.overviewRowShown(i) {
			m.overviewCursor = i
			return
		}
	}
}

func (m SetupModel) updateOverview(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.moveOverview(-1)
	case "down", "j":
		m.moveOverview(1)
	case "enter":
		item := overviewItems[m.overviewCursor]
		if item.phase == phaseSummary {
			// "Save & Exit" — go directly to save.
			m.done = true
			m.result = m.buildConfig()
			return m, tea.Quit
		}
		m.returnPhase = phaseOverview
		m.phase = item.phase
		if item.phase == phaseRefine {
			m.prefillRefineCursor()
		}
	}
	return m, nil
}

// ── Model Select ───────────────────────────────────────────────

func (m SetupModel) updateModelSelect(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.modelCursor > 0 {
			m.modelCursor--
		}
	case "down", "j":
		if m.modelCursor < len(m.available)-1 {
			m.modelCursor++
		}
	case " ":
		m.downloadErr = ""
		if a := m.available[m.modelCursor]; config.IsModelDownloaded(a.FileName) {
			m.modelNotice = "Already downloaded: " + config.ModelPath(a.FileName) + ". Uninstall → Remove speech models deletes all of them."
			break
		}
		m.modelNotice = ""
		m.selected[m.modelCursor] = !m.selected[m.modelCursor]
	case "enter":
		m.downloadErr = ""
		// Build download queue (only models not yet downloaded).
		var queue []config.WhisperModel
		for i, a := range m.available {
			if m.selected[i] && !config.IsModelDownloaded(a.FileName) {
				queue = append(queue, a)
			}
		}
		if len(queue) == 0 {
			m.modelsReady() // everything selected is there already
			return m, nil
		}
		m.downloadQ = queue[1:]
		m.phase = phaseDownloading
		return m, m.startDownload(queue[0])
	}
	return m, nil
}

// modelsReady leaves the model step once the downloads are done; it stays
// when one failed or when there is no model to transcribe with.
func (m *SetupModel) modelsReady() {
	m.addPreExistingModels()
	if m.downloadErr == "" && m.local() && m.defaultModel() == "" {
		m.downloadErr = "Select at least one speech model with space (Nemotron, TinyASR or Whisper)."
	}
	if m.downloadErr != "" {
		m.phase = phaseModelSelect
		return
	}
	m.prefillDefaultCursor()
	m.phase = phaseModelSelect // where the next step is counted from
	m.finishPhase()
}

// prefillDefaultCursor puts the cursor of the default model step on the model
// that is the default now.
func (m *SetupModel) prefillDefaultCursor() {
	m.defaultCursor = 0
	cur := m.defaultModel()
	for i, e := range m.filteredInstalledModels() {
		if e.Path == cur {
			m.defaultCursor = i
		}
	}
}

// defaultModel is the path of the default model: the chosen one, also when it
// is the user's own file, else the first that fits the backend ("" for none).
// For a file of a removed engine it is the model that replaces it, once that is
// installed.
func (m SetupModel) defaultModel() string {
	path := config.ExpandPath(m.defaultPath)
	if succ, legacy := config.Successor(path); legacy && config.IsModelDownloaded(succ.FileName) {
		return config.ModelPath(succ.FileName)
	}
	models := m.filteredInstalledModels()
	listed := slices.ContainsFunc(models, func(e config.ModelEntry) bool { return config.ExpandPath(e.Path) == path })
	if path != "" && (listed || m.base != nil && m.defaultPath == m.base.DefaultModel) {
		return path
	}
	if len(models) > 0 {
		return models[0].Path
	}
	return ""
}

// defaultModelName is the default model for the overview and the summary.
func (m SetupModel) defaultModelName() string {
	path := m.defaultModel()
	if succ, legacy := config.Successor(path); legacy {
		return filepath.Base(path) + " (no longer loaded; download " + succ.Name + ")"
	}
	for _, e := range m.installedModels {
		if config.ExpandPath(e.Path) == path {
			return e.Name
		}
	}
	if path == "" {
		return "(none)"
	}
	return path
}

// addInstalled lists a downloaded model once: every TinyASR language pack is
// the same entry.
func (m *SetupModel) addInstalled(e config.ModelEntry) {
	if !slices.ContainsFunc(m.installedModels, func(o config.ModelEntry) bool { return o.Name == e.Name }) {
		m.installedModels = append(m.installedModels, e)
	}
}

func (m *SetupModel) addPreExistingModels() {
	// Iterate in stable order (by available model index, not map order).
	for i := 0; i < len(m.available); i++ {
		if !m.selected[i] {
			continue
		}
		// Skip non-transcription models (VAD etc).
		if config.IsVADModel(m.available[i].Name) {
			continue
		}
		if config.IsModelDownloaded(m.available[i].FileName) {
			m.addInstalled(config.Entry(m.available[i]))
		}
	}
}

// ── Default Model ──────────────────────────────────────────────

func (m SetupModel) updateDefaultModel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	filtered := m.filteredInstalledModels()
	if len(filtered) == 0 {
		if msg.String() == "enter" {
			m.phase = phaseModelSelect
		}
		return m, nil
	}

	switch msg.String() {
	case "up", "k":
		if m.defaultCursor > 0 {
			m.defaultCursor--
		}
	case "down", "j":
		if m.defaultCursor < len(filtered)-1 {
			m.defaultCursor++
		}
	case "enter":
		m.defaultPath = filtered[m.defaultCursor].Path
		m.finishPhase()
	}
	return m, nil
}

// ── Language ───────────────────────────────────────────────────

func (m SetupModel) updateLanguage(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.langCursor > 0 {
			m.langCursor--
		}
	case "down", "j":
		if m.langCursor < len(m.languages)-1 {
			m.langCursor++
		}
	case "enter":
		m.offerModels()
		if m.byLanguage {
			m.selectForLanguage()
		}
		m.finishPhase()
	}
	return m, nil
}

// ── Hotkey (preset selection) ──────────────────────────────────

func (m SetupModel) updateHotkey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Custom text input mode.
	if m.hotkeyCustom {
		m.hotkeyErr = ""
		key := msg.String()
		switch key {
		case "enter":
			if m.hotkeyInput == "" {
				break
			}
			if err := config.CheckHotkey(m.hotkeyInput); err != nil {
				m.hotkeyErr = err.Error()
				break
			}
			m.finishPhase()
		case "backspace":
			if r := []rune(m.hotkeyInput); len(r) > 0 {
				m.hotkeyInput = string(r[:len(r)-1])
			} else {
				m.hotkeyCustom = false // back to preset list
			}
		default:
			m.hotkeyInput += typedText(msg)
		}
		return m, nil
	}

	// Preset list selection.
	switch msg.String() {
	case "up", "k":
		if m.hotkeyCursor > 0 {
			m.hotkeyCursor--
		}
	case "down", "j":
		if m.hotkeyCursor < len(m.hotkeyPresets)-1 {
			m.hotkeyCursor++
		}
	case "enter":
		preset := m.hotkeyPresets[m.hotkeyCursor]
		if preset.value == "" {
			// "Custom…" selected — switch to text input.
			m.hotkeyCustom, m.editFrom = true, m.hotkeyInput
		} else {
			m.finishPhase()
		}
	}
	return m, nil
}

// ── Backend ────────────────────────────────────────────────────

func (m SetupModel) updateBackend(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.backendCursor > 0 {
			m.backendCursor--
		}
	case "down", "j":
		if m.backendCursor < len(m.backendOptions)-1 {
			m.backendCursor++
		}
	case "enter":
		m.finishPhase()
	}
	return m, nil
}

// typedText is the text of a key press or a paste ("" for other keys).
func typedText(msg tea.KeyMsg) string {
	if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
		return strings.TrimRight(string(msg.Runes), "\r\n")
	}
	return ""
}

// ── Output Directory ───────────────────────────────────────────

func (m SetupModel) updateOutput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.outputEditing {
		key := msg.String()
		switch key {
		case "enter":
			if m.outputDir != "" {
				m.outputEditing = false
			}
		case "backspace":
			if r := []rune(m.outputDir); len(r) > 0 {
				m.outputDir = string(r[:len(r)-1])
			}
		default:
			m.outputDir += typedText(msg)
		}
		return m, nil
	}

	switch msg.String() {
	case "e":
		m.outputEditing, m.editFrom = true, m.outputDir
		if m.outputDir == "" {
			m.outputDir = defaultOutputDir
		}
	case "enter":
		m.finishPhase()
	}
	return m, nil
}

// ── Audio Source ───────────────────────────────────────────────

func (m SetupModel) updateAudioSource(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.audioSourceCursor > 0 {
			m.audioSourceCursor--
		}
	case "down", "j":
		if m.audioSourceCursor < len(m.audioSourceOptions)-1 {
			m.audioSourceCursor++
		}
	case "enter":
		m.finishPhase()
	}
	return m, nil
}

// filteredInstalledModels returns only models matching the current backend.
func (m SetupModel) filteredInstalledModels() []config.ModelEntry {
	backend := m.backend()
	var filtered []config.ModelEntry
	for _, e := range m.installedModels {
		if modelFitsBackend(backend, e) {
			filtered = append(filtered, e)
		}
	}
	return filtered
}

// modelFitsBackend reports whether an installed model can be loaded by the
// given backend: tc (transcribe.cpp in the helper) takes GGUF files; a file of
// an engine that no longer exists fits none.
func modelFitsBackend(backend string, e config.ModelEntry) bool {
	return backend != "" && config.BackendForModel(e) == backend
}

// selectedHotkey returns the currently selected hotkey string.
func (m SetupModel) selectedHotkey() string {
	if v := m.hotkeyPresets[m.hotkeyCursor].value; v != "" {
		return v
	}
	// "Custom…": what was typed, unless it was left unfinished.
	if m.hotkeyInput != "" && config.CheckHotkey(m.hotkeyInput) == nil {
		return m.hotkeyInput
	}
	if m.base != nil && m.base.Hotkey != "" {
		return m.base.Hotkey
	}
	return config.DefaultHotkey
}

// ── Summary ────────────────────────────────────────────────────

func (m SetupModel) updateSummary(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "y":
		m.done = true
		m.result = m.buildConfig()
		return m, tea.Quit
	case "n":
		m.cancelled = true
		return m, tea.Quit
	}
	return m, nil
}

// choices are the settings the wizard asks for, as it shows them.
type choices struct {
	model, language, refine, backend, hotkey, audio, output string
}

func (m SetupModel) choices() choices {
	return choices{
		model: m.defaultModel(), language: m.language(), refine: m.refinePath, backend: m.backend(),
		hotkey: m.selectedHotkey(), audio: m.audioSourceOptions[m.audioSourceCursor], output: m.outputDir,
	}
}

// buildConfig is the configuration to save. It starts from the file as it is
// now, so what the wizard does not ask, and what was changed elsewhere in the
// meantime, survives. A first setup writes every answer; later only what was
// changed here is written, and a setting the build does not ask never is.
func (m SetupModel) buildConfig() *config.Config {
	cfg := config.Load()
	if cfg == nil {
		cfg = &config.Config{}
		if m.base != nil {
			*cfg = *m.base
		}
	}
	was, now := m.opened, m.choices()
	set := func(dst *string, was, now, def string) {
		if m.isReconfigure && was == now {
			return
		}
		if now == def { // stored as "", like in Settings
			now = ""
		}
		*dst = now
	}
	set(&cfg.DefaultModel, was.model, now.model, "")
	set(&cfg.Language, was.language, now.language, "")
	set(&cfg.RefineModel, was.refine, now.refine, "")
	set(&cfg.Backend, was.backend, now.backend, config.DefaultBackend)
	if desktopBuild {
		set(&cfg.Hotkey, was.hotkey, now.hotkey, config.DefaultHotkey)
		set(&cfg.AudioSource, was.audio, now.audio, "mic")
		set(&cfg.OutputDir, was.output, now.output, "")
	}
	for _, e := range m.installedModels {
		if !slices.ContainsFunc(cfg.Models, func(o config.ModelEntry) bool { return o.Name == e.Name }) {
			cfg.Models = append(cfg.Models, e)
		}
	}
	cfg.Completed = true
	return cfg
}

// ── Download commands ──────────────────────────────────────────

// startDownload downloads model in the background; stop ends it.
func (m *SetupModel) startDownload(model config.WhisperModel) tea.Cmd {
	ctx, stop := context.WithCancel(context.Background())
	progressCh := make(chan config.DownloadProgress, 50)
	m.downloading, m.stop, m.progressCh = model.DisplayName, stop, progressCh
	return func() tea.Msg {
		go func() {
			defer stop()
			err := config.DownloadModelContext(ctx, model, func(p config.DownloadProgress) {
				select {
				case progressCh <- p:
				default:
				}
			})
			if err != nil {
				progressCh <- config.DownloadProgress{Error: err}
			}
			close(progressCh)
		}()
		return waitForDownloadProgress(model, progressCh)()
	}
}

func waitForDownloadProgress(model config.WhisperModel, progressCh chan config.DownloadProgress) tea.Cmd {
	return func() tea.Msg {
		p, ok := <-progressCh
		if !ok {
			return downloadDoneMsg{model: model, err: nil}
		}
		if p.Error != nil {
			return downloadDoneMsg{model: model, err: p.Error}
		}
		return downloadProgressMsg{progress: p, model: model}
	}
}

// ── View ───────────────────────────────────────────────────────

func (m SetupModel) View() string {
	var scr screen
	switch m.phase {
	case phaseOverview:
		scr = m.viewOverview()
	case phaseModelSelect:
		scr = m.viewModelSelect()
	case phaseDownloading:
		scr = m.viewDownloading()
	case phaseBackend:
		scr = m.viewBackend()
	case phaseDefaultModel:
		scr = m.viewDefaultModel()
	case phaseLanguage:
		scr = m.viewLanguage()
	case phaseHotkey:
		scr = m.viewHotkey()
	case phaseOutput:
		scr = m.viewOutput()
	case phaseAudioSource:
		scr = m.viewAudioSource()
	case phaseSummary:
		scr = m.viewSummary()
	case phasePreset:
		scr = m.viewPreset()
	case phaseRefine:
		scr = m.viewRefine()
	}
	scr.width, scr.height = m.width, m.height
	scr.head = TitleStyle.Render(" gleann-plugin-sound Setup ") + "\n\n" + scr.head
	return scr.render()
}

// head is the title of a step and a line about it.
func (m SetupModel) head(title, about string) string {
	h := "  " + title + "\n"
	if about != "" {
		h += wrap(lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(2), about, m.width) + "\n"
	}
	return h + "\n"
}

// list renders labels as the rows of a menu.
func (m SetupModel) list(labels []string, cursor int) []string {
	var rows []string
	for i, l := range labels {
		if i == cursor {
			rows = append(rows, ActiveItemStyle.Render(clip("▸ "+l, m.width-3)))
		} else {
			rows = append(rows, NormalItemStyle.Render(clip(l, m.width-5)))
		}
	}
	return rows
}

// notice renders a message above the key hints ("" for none).
func (m SetupModel) notice(st lipgloss.Style, text string) string {
	if text == "" {
		return ""
	}
	return "\n" + wrap(st.PaddingLeft(2), text, m.width) + "\n"
}

// inputBox renders a text input; a long text shows its end, where one types.
func (m SetupModel) inputBox(text string) string {
	return "\n" + lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary).
		Padding(0, 2).
		MarginLeft(2).
		Render(clipStart(text, max(m.width-10, 0))+"█") + "\n"
}

// ── Overview view ─────────────────────────────────────────────

func (m SetupModel) viewOverview() screen {
	scr := screen{head: m.head("Settings:", "Select a setting to change, or Save & Exit")}
	values := m.overviewValues()
	for i, item := range overviewItems {
		if !m.overviewRowShown(i) {
			continue
		}
		on := i == m.overviewCursor
		if on {
			scr.active = len(scr.rows)
		}
		switch {
		case item.phase == phaseSummary && on:
			scr.rows = append(scr.rows, SuccessBadge.Render("  ▸ "+item.label))
		case item.phase == phaseSummary:
			scr.rows = append(scr.rows, NormalItemStyle.Render(item.label))
		default:
			val := lipgloss.NewStyle().Foreground(ColorSecondary).Render(clip(values[item.phase], m.width-26))
			line := fmt.Sprintf("%-20s %s", item.label, val)
			if on {
				scr.rows = append(scr.rows, ActiveItemStyle.Render("▸ "+line))
			} else {
				scr.rows = append(scr.rows, NormalItemStyle.Render(line))
			}
		}
	}
	scr.foot = StatusBarStyle.Render("  ↑/↓ navigate • enter edit • esc back without saving")
	return scr
}

func (m SetupModel) overviewValues() map[setupPhase]string {
	vals := map[setupPhase]string{
		phaseBackend:      m.backend(),
		phaseDefaultModel: m.defaultModelName(),
		phaseLanguage:     m.languageName(),
		phaseRefine:       m.refineSummary(),
		phaseHotkey:       m.selectedHotkey(),
		phaseOutput:       m.outputDir,
		phaseAudioSource:  m.audioSourceOptions[m.audioSourceCursor],
	}
	if m.outputDir == "" {
		vals[phaseOutput] = "(not set)"
	}
	names := modelNames(m.installedModels)
	switch {
	case len(names) == 0:
		vals[phaseModelSelect] = "(none)"
	case len(names) > 3:
		vals[phaseModelSelect] = fmt.Sprintf("%s +%d more", strings.Join(names[:3], ", "), len(names)-3)
	default:
		vals[phaseModelSelect] = strings.Join(names, ", ")
	}
	return vals
}

// modelNames are the names of the models this version can load.
func modelNames(entries []config.ModelEntry) []string {
	var names []string
	for _, e := range entries {
		if _, gone := config.Successor(e.Path); !gone {
			names = append(names, e.Name)
		}
	}
	return names
}

// languageName is the chosen language in words.
func (m SetupModel) languageName() string { return m.languages[m.langCursor].name }

func (m SetupModel) viewModelSelect() screen {
	scr := screen{active: m.modelCursor, head: m.head("Select models to download:", "")}
	for i, model := range m.available {
		check := CheckboxUnchecked.Render("○")
		if m.selected[i] {
			check = CheckboxChecked.Render("●")
		}
		badge := ""
		if config.IsModelDownloaded(model.FileName) {
			badge = SuccessBadge.Render(" ✓ downloaded")
		}
		line := check + " " + clip(model.DisplayName, m.width-7-lipgloss.Width(badge)) + badge
		if i == m.modelCursor {
			scr.rows = append(scr.rows, ActiveItemStyle.Render("▸ "+line))
		} else {
			scr.rows = append(scr.rows, NormalItemStyle.Render(line))
		}
	}
	scr.foot = m.notice(lipgloss.NewStyle().Foreground(ColorAccent), m.modelNotice)
	hint := "  ↑/↓ navigate • space toggle • enter continue • esc back"
	if m.downloadErr != "" {
		scr.foot = m.notice(ErrorBadge, "✗ "+m.downloadErr)
		hint = "  ↑/↓ navigate • space toggle • enter download the selected ones • esc back"
	}
	scr.foot += StatusBarStyle.Render(hint)
	return scr
}

func (m SetupModel) viewDownloading() screen {
	scr := screen{head: fmt.Sprintf("  %s Downloading: %s\n\n", m.spinner.View(), clip(m.downloading, m.width-20))}
	add := func(format string, args ...any) {
		scr.rows = append(scr.rows, clip(fmt.Sprintf(format, args...), m.width-1))
	}
	if m.currentFile != "" {
		add("  File: %s", m.currentFile)
	}
	const mb = 1024 * 1024
	switch {
	case m.totalBytes > 0:
		const barWidth = 28
		done := max(0, min(int(m.percent/100*barWidth), barWidth))
		add("  [%s] %.1f%% (%.1f MB / %.1f MB)  %.1f MB/s", strings.Repeat("█", done)+strings.Repeat("░", barWidth-done),
			m.percent, float64(m.bytesRead)/mb, float64(m.totalBytes)/mb, m.speedBPS/mb)
	case m.bytesRead > 0:
		add("  Downloaded: %.1f MB  (%.1f MB/s)", float64(m.bytesRead)/mb, m.speedBPS/mb)
	case m.lastProgressMsg != "":
		add("  %s", m.lastProgressMsg)
	}
	for i, name := range m.downloaded {
		if i == 0 {
			scr.rows = append(scr.rows, "", "  Completed:")
		}
		scr.rows = append(scr.rows, SuccessBadge.Render("  ✓ "+name))
	}
	scr.active = len(scr.rows) - 1
	if m.downloadErr != "" {
		scr.foot = m.notice(ErrorBadge, "✗ "+m.downloadErr)
	}
	scr.foot += StatusBarStyle.Render("  Please wait • esc stop the download")
	return scr
}

func (m SetupModel) viewBackend() screen {
	descriptions := map[string]string{
		"openai": "OpenAI-compatible server — the one entered in Settings",
		"tc":     "On this machine — a GGUF model or TinyASR in gleann-asr-helper",
	}
	var labels []string
	for _, opt := range m.backendOptions {
		labels = append(labels, descriptions[opt])
	}
	return screen{
		head:   m.head("Select transcription backend:", "A model on this machine, or the server entered in Settings"),
		rows:   m.list(labels, m.backendCursor),
		active: m.backendCursor,
		foot:   selectHint,
	}
}

var selectHint = StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back")

func (m SetupModel) viewDefaultModel() screen {
	filtered := m.filteredInstalledModels()
	if len(filtered) == 0 {
		return screen{
			head: m.head("Select the model:", ""),
			rows: []string{wrap(ErrorBadge.PaddingLeft(2), "No model installed that this version loads. Download one first, e.g. "+
				"nemotron-3.5-asr-q8-gguf or whisper-small-q8-gguf. GGML and ONNX models of older versions are no longer loaded.", m.width)},
			foot: StatusBarStyle.Render("  enter go to the model list • esc back"),
		}
	}
	var labels []string
	for _, model := range filtered {
		labels = append(labels, fmt.Sprintf("%s (%s, %s)", model.Name, model.Size, model.Language))
	}
	about := "Transcribes files and live speech."
	if cur := m.defaultModel(); !slices.ContainsFunc(filtered, func(e config.ModelEntry) bool { return config.ExpandPath(e.Path) == cur }) {
		about = "Now: " + m.defaultModelName()
	}
	return screen{head: m.head("Select the model:", about), rows: m.list(labels, m.defaultCursor), active: m.defaultCursor, foot: selectHint}
}

func (m SetupModel) viewLanguage() screen {
	var labels []string
	for _, lang := range m.languages {
		label := lang.name
		if lang.code != "" {
			label = fmt.Sprintf("%s (%s)", lang.name, lang.code)
		}
		labels = append(labels, label)
	}
	return screen{
		head:   m.head("Select the language of the speech:", "Settings takes any other language code, and several (tr,en)."),
		rows:   m.list(labels, m.langCursor),
		active: m.langCursor,
		foot:   selectHint,
	}
}

func (m SetupModel) viewHotkey() screen {
	var labels []string
	for _, preset := range m.hotkeyPresets {
		labels = append(labels, preset.label)
	}
	scr := screen{
		head:   m.head("Set dictation hotkey:", "Select a hotkey for push-to-talk dictation"),
		rows:   m.list(labels, m.hotkeyCursor),
		active: m.hotkeyCursor,
		foot:   selectHint,
	}
	if m.hotkeyCustom {
		scr.foot = m.inputBox(m.hotkeyInput) + m.notice(ErrorBadge, m.hotkeyErr) +
			StatusBarStyle.Render("  type keys joined by +, e.g. ctrl+alt+d • enter confirm • esc back")
	}
	return scr
}

func (m SetupModel) viewOutput() screen {
	scr := screen{head: m.head("Output directory:", "Where Listen of the menu saves its transcripts, one .txt per run")}
	if m.outputEditing {
		scr.foot = m.inputBox(m.outputDir) + StatusBarStyle.Render("  type the path • enter confirm • esc cancel")
		return scr
	}
	path := m.outputDir
	if path == "" {
		path = "(not set: nothing is saved)"
	}
	scr.rows = []string{wrap(NormalItemStyle, "Path: "+path, m.width)}
	scr.foot = StatusBarStyle.Render("  e edit path • enter continue • esc back")
	return scr
}

func (m SetupModel) viewAudioSource() screen {
	return screen{
		head: m.head("Select audio source for listen mode:", "Choose what audio to capture for live transcription"),
		rows: m.list([]string{ // in the order of audioSourceOptions
			"Microphone — default input device (voice)",
			"Speaker — what this machine plays (PulseAudio monitor, WASAPI loopback)",
			"Both — microphone and speaker mixed into one stream",
		}, m.audioSourceCursor),
		active: m.audioSourceCursor,
		foot:   selectHint,
	}
}

func (m SetupModel) viewSummary() screen {
	scr := screen{head: m.head("Configuration Summary:", "")}
	vals := m.overviewValues()
	add := func(k, v string) {
		scr.rows = append(scr.rows, "  "+lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Width(20).Render(k)+"  "+
			lipgloss.NewStyle().Foreground(ColorFg).Render(clip(v, m.width-25)))
	}
	for i, item := range overviewItems {
		if item.phase != phaseSummary && m.overviewRowShown(i) {
			add(strings.TrimSuffix(item.label, " & downloads"), vals[item.phase])
		}
	}
	scr.foot = m.notice(SuccessBadge, "Press enter or y to save to "+config.ConfigPath()) +
		StatusBarStyle.Render("  enter save • n leave without saving • esc back")
	return scr
}
