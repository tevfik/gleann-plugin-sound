package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// ── Wizard phases ──────────────────────────────────────────────
//
// Onboarding order:
//   preset → models → download → (backend) → default model → language →
//   refine model → hotkey → output → audio source → summary
//
// The backend step is shown only to those who have a server (openai) set up
// in Settings; everyone else has the one local backend.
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
	phasePreset                         // recommended / lightweight / custom (fresh setup)
	phaseRefine                         // refine model (accuracy), local backend only
)

// onboardingOrder defines the sequential phase order for first-time setup.
// Used by nextPhase/prevPhase to navigate the wizard.
var onboardingOrder = []setupPhase{
	phasePreset,
	phaseModelSelect,
	phaseDownloading,
	phaseBackend,
	phaseDefaultModel,
	phaseLanguage,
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

var overviewItems = []overviewItem{
	{"Models & Downloads", phaseModelSelect},
	{"Backend", phaseBackend},
	{"Default Model", phaseDefaultModel},
	{"Language", phaseLanguage},
	{"Refine Model", phaseRefine},
	{"Dictation Hotkey", phaseHotkey},
	{"Output Directory", phaseOutput},
	{"Audio Source", phaseAudioSource},
	{"Save & Exit", phaseSummary},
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

	// Download progress.
	spinner     spinner.Model
	downloading string // current model name
	downloaded  []string
	downloadErr string
	downloadQ   []config.WhisperModel // queue of models to download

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

	// Refine model ("" = off).
	refinePath   string
	refineCursor int
	refineCustom bool   // typing a path
	refineInput  string // custom path buffer
	refineErr    string

	// afterDownload, when set, is the phase to return to once a download
	// started from that phase (the refine step) has finished.
	afterDownload setupPhase

	// base is the configuration the wizard started from; settings it does not
	// edit (corrections, speaker options, install state…) are kept on save.
	base *config.Config

	// Result.
	result *config.Config
}

type langOption struct {
	code string
	name string
}

var defaultLanguages = []langOption{
	{code: "", name: "Auto-detect"},
	{code: "en", name: "English"},
	{code: "tr", name: "Türkçe"},
	{code: "de", name: "Deutsch"},
	{code: "fr", name: "Français"},
	{code: "es", name: "Español"},
	{code: "it", name: "Italiano"},
	{code: "pt", name: "Português"},
	{code: "ru", name: "Русский"},
	{code: "ja", name: "日本語"},
	{code: "zh", name: "中文"},
	{code: "ko", name: "한국어"},
	{code: "ar", name: "العربية"},
}

type hotkeyOption struct {
	label string
	value string // empty string means "Custom…"
}

var defaultHotkeyPresets = []hotkeyOption{
	{label: "Ctrl+Shift+Space  (recommended)", value: "ctrl+shift+space"},
	{label: "Ctrl+Alt+Space", value: "ctrl+alt+space"},
	{label: "Ctrl+Space", value: "ctrl+space"},
	{label: "Super+Space", value: "super+space"},
	{label: "F9", value: "f9"},
	{label: "F10", value: "f10"},
	{label: "Ctrl+F9", value: "ctrl+f9"},
	{label: "Custom…", value: ""},
}

func NewSetupModel(existingCfg *config.Config) SetupModel {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(ColorSecondary)

	// The streaming model first, then Whisper.
	available := config.AvailableNemotronModels()
	available = append(available, config.AvailableGGUFModels()...)
	// Append the refine models (accuracy pass).
	available = append(available, config.AvailableRefineModels()...)
	// Append Silero VAD as a downloadable model option.
	available = append(available, config.SileroVADModel(), config.SileroVADGGUFModel())

	selected := make(map[int]bool)

	// Pre-select already downloaded models.
	for i, m := range available {
		if config.IsModelDownloaded(m.FileName) {
			selected[i] = true
		}
	}

	// Pre-fill from existing config.
	langIdx := 0
	hotkeyCursor := 0
	hotkeyCustom := false
	hotkeyInput := ""
	existingDefault := ""
	backends := []string{config.DefaultBackend}
	languages := defaultLanguages
	backendCursor := 0
	outputDir := "~/.gleann/transcriptions"
	audioSourceCursor := 0 // 0 = mic
	isReconfigure := false
	if existingCfg != nil {
		existingDefault = existingCfg.DefaultModel
		if existingCfg.Backend == "openai" {
			// Its server is entered in Settings, so the wizard offers it only
			// to those who have it.
			backends = append(backends, "openai")
			backendCursor = 1
		}
		if existingCfg.OutputDir != "" {
			outputDir = existingCfg.OutputDir
		}
		switch existingCfg.AudioSource {
		case "speaker":
			audioSourceCursor = 1
		case "both":
			audioSourceCursor = 2
		}
		langIdx = -1
		for i, l := range languages {
			if l.code == existingCfg.Language {
				langIdx = i
				break
			}
		}
		if langIdx < 0 { // set in Settings or by hand: keep it
			langIdx = len(languages)
			languages = append(languages[:langIdx:langIdx], langOption{code: existingCfg.Language, name: existingCfg.Language})
		}
		// Match existing hotkey to a preset.
		if existingCfg.Hotkey != "" {
			matched := false
			for i, p := range defaultHotkeyPresets {
				if p.value == existingCfg.Hotkey {
					hotkeyCursor = i
					matched = true
					break
				}
			}
			if !matched {
				hotkeyCursor = len(defaultHotkeyPresets) - 1
				hotkeyCustom = true
				hotkeyInput = existingCfg.Hotkey
			}
		}
		isReconfigure = existingCfg.Completed

	}

	startPhase := setupPhase(phasePreset)
	if isReconfigure {
		startPhase = phaseOverview
	}

	m := SetupModel{
		phase:              startPhase,
		isReconfigure:      isReconfigure,
		returnPhase:        -1,
		available:          available,
		selected:           selected,
		spinner:            s,
		languages:          languages,
		langCursor:         langIdx,
		hotkeyPresets:      defaultHotkeyPresets,
		hotkeyCursor:       hotkeyCursor,
		hotkeyCustom:       hotkeyCustom,
		hotkeyInput:        hotkeyInput,
		defaultPath:        existingDefault,
		backendOptions:     backends,
		backendCursor:      backendCursor,
		outputDir:          outputDir,
		audioSourceOptions: []string{"mic", "speaker", "both"},
		audioSourceCursor:  audioSourceCursor,
		base:               existingCfg,
	}
	if existingCfg != nil && existingCfg.RefineModel != "" {
		m.refinePath = config.ExpandPath(existingCfg.RefineModel)
	}
	if existingCfg == nil {
		m.setLanguage(systemLanguage())
	}
	m.prefillRefineCursor()

	// In reconfigure mode, pre-populate installed models from config.
	if isReconfigure && existingCfg != nil && len(existingCfg.Models) > 0 {
		m.installedModels = existingCfg.Models
		m.prefillDefaultCursor()
	}

	return m
}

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
// inside the model step, one backend leaves nothing to choose, the refiner
// only serves the local backend, and a hotkey and an audio source only mean
// something to the desktop build.
func (m SetupModel) phaseApplies(p setupPhase) bool {
	switch p {
	case phaseDownloading:
		return false
	case phaseBackend:
		return m.backendChoice()
	case phaseRefine:
		return m.refineApplies()
	case phaseHotkey, phaseAudioSource:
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
	if sm, ok := next.(SetupModel); ok && sm.phase == phaseDefaultModel && before != phaseDefaultModel {
		sm.prefillDefaultCursor() // the list depends on the backend and the downloads
		return sm, cmd
	}
	return next, cmd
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

		if msg.err != nil {
			m.downloadErr = fmt.Sprintf("Failed to download %s: %v", msg.model.Name, msg.err)
		} else {
			m.downloaded = append(m.downloaded, msg.model.Name)
			// Only add transcription models to installedModels (not VAD or other utilities).
			if !config.IsVADModel(msg.model.Name) {
				entry := config.ModelEntry{
					Name: msg.model.Name,
					Path: config.ModelPath(msg.model.FileName),
					Size: msg.model.Size,
				}
				if msg.model.Multilingual {
					entry.Language = "multilingual"
				} else {
					entry.Language = "en"
				}
				m.installedModels = append(m.installedModels, entry)
			}
		}
		// A download started from the refine step returns there.
		if m.afterDownload != 0 && len(m.downloadQ) == 0 {
			back := m.afterDownload
			m.afterDownload = 0
			if msg.err != nil {
				m.refinePath = ""
			}
			m.downloading = ""
			m.phase = back
			m.prefillRefineCursor()
			return m, nil
		}
		// Download next in queue.
		if len(m.downloadQ) > 0 {
			next := m.downloadQ[0]
			m.downloadQ = m.downloadQ[1:]
			m.downloading = next.DisplayName
			m.progressCh = make(chan config.DownloadProgress, 50)
			return m, startDownloadModel(next, m.progressCh)
		}
		// All done — also add pre-existing models.
		m.addPreExistingModels()
		if len(m.installedModels) == 0 {
			m.downloadErr = "No models downloaded. At least one model is required."
			m.phase = phaseModelSelect
			return m, nil
		}
		m.prefillDefaultCursor()
		// After download: the next step (onboarding) or the overview (reconfig).
		m.finishPhase()
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			m.cancelled = true
			return m, tea.Quit
		}
		if msg.String() == "esc" {
			// In hotkey custom input mode, esc returns to preset list.
			if m.phase == phaseHotkey && m.hotkeyCustom {
				m.hotkeyCustom = false
				return m, nil
			}
			// In text editing modes, esc exits editing.
			if m.phase == phaseOutput && m.outputEditing {
				m.outputEditing = false
				return m, nil
			}
			if m.phase == phaseRefine && m.refineCustom {
				m.refineCustom = false
				return m, nil
			}
			// Overview: esc quits.
			if m.phase == phaseOverview {
				m.cancelled = true
				return m, tea.Quit
			}
			// Go back.
			if m.goBackOnboarding() {
				return m, nil
			}
			m.cancelled = true
			return m, tea.Quit
		}
		return m.handlePhaseKey(msg)
	}
	return m, nil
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

// overviewRowShown reports whether row i applies: the backend row needs a
// choice, the hotkey and the audio source the desktop build.
func (m SetupModel) overviewRowShown(i int) bool {
	switch overviewItems[i].phase {
	case phaseBackend:
		return m.backendChoice()
	case phaseHotkey, phaseAudioSource:
		return desktopBuild
	}
	return true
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
		m.selected[m.modelCursor] = !m.selected[m.modelCursor]
	case "enter":
		// Build download queue (only models not yet downloaded).
		var queue []config.WhisperModel
		for i, sel := range m.selected {
			if sel && !config.IsModelDownloaded(m.available[i].FileName) {
				queue = append(queue, m.available[i])
			}
		}
		if len(queue) == 0 {
			// All selected models already downloaded, skip to next.
			m.addPreExistingModels()
			if len(m.installedModels) == 0 {
				// Nothing selected at all.
				return m, nil
			}
			m.prefillDefaultCursor()
			m.finishPhase()
			return m, nil
		}
		m.downloadQ = queue[1:]
		m.downloading = queue[0].DisplayName
		m.phase = phaseDownloading
		m.progressCh = make(chan config.DownloadProgress, 50)
		return m, startDownloadModel(queue[0], m.progressCh)
	}
	return m, nil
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

// defaultModel is the path of the default model: the chosen one when it fits
// the backend, a configured one the wizard does not list (the user's own file)
// as long as the backend stays, else the first that fits ("" for none).
func (m SetupModel) defaultModel() string {
	models := m.filteredInstalledModels()
	for _, e := range models {
		if config.ExpandPath(e.Path) == config.ExpandPath(m.defaultPath) {
			return e.Path
		}
	}
	backend := m.backendOptions[m.backendCursor]
	if m.base != nil && m.defaultPath == m.base.DefaultModel {
		had := m.base.Backend
		if had == "" {
			had = config.DefaultBackend
		}
		listed := false
		for _, e := range m.installedModels {
			listed = listed || config.ExpandPath(e.Path) == config.ExpandPath(m.defaultPath)
		}
		if m.defaultPath != "" && backend == had && (!listed || backend == "openai") {
			return m.defaultPath
		}
	}
	if len(models) > 0 {
		return models[0].Path
	}
	return ""
}

// defaultModelName is the default model for the overview and the summary.
func (m SetupModel) defaultModelName() string {
	path := m.defaultModel()
	for _, e := range m.installedModels {
		if e.Path == path {
			return e.Name
		}
	}
	return path
}

func (m *SetupModel) addPreExistingModels() {
	existing := make(map[string]bool)
	for _, e := range m.installedModels {
		existing[e.Name] = true
	}
	// Iterate in stable order (by available model index, not map order).
	for i := 0; i < len(m.available); i++ {
		if !m.selected[i] {
			continue
		}
		// Skip non-transcription models (VAD etc).
		if config.IsVADModel(m.available[i].Name) {
			continue
		}
		if existing[m.available[i].Name] {
			continue
		}
		if config.IsModelDownloaded(m.available[i].FileName) {
			entry := config.ModelEntry{
				Name: m.available[i].Name,
				Path: config.ModelPath(m.available[i].FileName),
				Size: m.available[i].Size,
			}
			if m.available[i].Multilingual {
				entry.Language = "multilingual"
			} else {
				entry.Language = "en"
			}
			m.installedModels = append(m.installedModels, entry)
		}
	}
}

// ── Default Model ──────────────────────────────────────────────

func (m SetupModel) updateDefaultModel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	filtered := m.filteredInstalledModels()

	// No matching models — redirect to model download on any key.
	if len(filtered) == 0 {
		if msg.String() == "enter" || msg.String() == "esc" {
			m.returnPhase = phaseDefaultModel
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
			if len(m.hotkeyInput) > 0 {
				m.hotkeyInput = m.hotkeyInput[:len(m.hotkeyInput)-1]
			} else {
				m.hotkeyCustom = false // back to preset list
			}
		default:
			// Accept printable ASCII for building the hotkey string.
			if len(key) == 1 && key[0] >= 32 && key[0] <= 126 {
				m.hotkeyInput += key
			}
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
			m.hotkeyCustom = true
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
		m.outputEditing = true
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
	backend := m.backendOptions[m.backendCursor]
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
	return "ctrl+shift+space"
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

func (m SetupModel) buildConfig() *config.Config {
	lang := ""
	if m.langCursor < len(m.languages) {
		lang = m.languages[m.langCursor].code
	}

	hotkey := m.selectedHotkey()

	backend := m.backendOptions[m.backendCursor]

	// Start from the existing configuration so settings this wizard does not
	// edit (corrections, speaker options, install state…) survive a save.
	cfg := &config.Config{}
	if m.base != nil {
		*cfg = *m.base
	}
	cfg.DefaultModel = m.defaultModel()
	cfg.Language = lang
	cfg.Hotkey = hotkey
	cfg.Models = m.installedModels
	cfg.Backend = backend
	cfg.AudioSource = m.audioSourceOptions[m.audioSourceCursor]
	cfg.OutputDir = m.outputDir
	cfg.RefineModel = m.refinePath
	cfg.Completed = true
	return cfg
}

// ── Download commands ──────────────────────────────────────────

func startDownloadModel(model config.WhisperModel, progressCh chan config.DownloadProgress) tea.Cmd {
	return func() tea.Msg {
		go func() {
			err := config.DownloadModelWithProgress(model, func(p config.DownloadProgress) {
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
	var b strings.Builder
	b.WriteString(TitleStyle.Render(" gleann-plugin-sound Setup "))
	b.WriteString("\n\n")

	switch m.phase {
	case phaseOverview:
		b.WriteString(m.viewOverview())
	case phaseModelSelect:
		b.WriteString(m.viewModelSelect())
	case phaseDownloading:
		b.WriteString(m.viewDownloading())
	case phaseBackend:
		b.WriteString(m.viewBackend())
	case phaseDefaultModel:
		b.WriteString(m.viewDefaultModel())
	case phaseLanguage:
		b.WriteString(m.viewLanguage())
	case phaseHotkey:
		b.WriteString(m.viewHotkey())
	case phaseOutput:
		b.WriteString(m.viewOutput())
	case phaseAudioSource:
		b.WriteString(m.viewAudioSource())
	case phaseSummary:
		b.WriteString(m.viewSummary())
	case phasePreset:
		b.WriteString(m.viewPreset())
	case phaseRefine:
		b.WriteString(m.viewRefine())
	}

	return b.String()
}

// ── Overview view ─────────────────────────────────────────────

func (m SetupModel) viewOverview() string {
	var b strings.Builder
	b.WriteString("  Settings:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("Select a setting to change, or Save & Exit") + "\n\n")

	// Current values for display.
	values := m.overviewValues()

	for i, item := range overviewItems {
		cursor := "  "
		if i == m.overviewCursor {
			cursor = "▸ "
		}

		// The backend row needs something to choose.
		if !m.overviewRowShown(i) {
			continue
		}

		if item.phase == phaseSummary {
			// Save & Exit gets special styling.
			label := cursor + item.label
			if i == m.overviewCursor {
				b.WriteString(SuccessBadge.Render("  " + label))
			} else {
				b.WriteString(NormalItemStyle.Render(label))
			}
			b.WriteString("\n")
			continue
		}

		val := values[item.phase]
		label := fmt.Sprintf("%s%-20s %s", cursor, item.label, lipgloss.NewStyle().Foreground(ColorSecondary).Render(val))
		if i == m.overviewCursor {
			b.WriteString(ActiveItemStyle.Render(label))
		} else {
			b.WriteString(NormalItemStyle.Render(label))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter edit • esc quit"))
	return b.String()
}

func (m SetupModel) overviewValues() map[setupPhase]string {
	vals := make(map[setupPhase]string)

	// Models
	modelNames := make([]string, 0, len(m.installedModels))
	for _, e := range m.installedModels {
		modelNames = append(modelNames, e.Name)
	}
	if len(modelNames) == 0 {
		vals[phaseModelSelect] = "(none)"
	} else if len(modelNames) > 3 {
		vals[phaseModelSelect] = fmt.Sprintf("%s +%d more", strings.Join(modelNames[:3], ", "), len(modelNames)-3)
	} else {
		vals[phaseModelSelect] = strings.Join(modelNames, ", ")
	}

	// Backend
	vals[phaseBackend] = m.backendOptions[m.backendCursor]

	// Default model (show from filtered list matching backend)
	if name := m.defaultModelName(); name != "" {
		vals[phaseDefaultModel] = name
	} else {
		vals[phaseDefaultModel] = "(no matching models)"
	}

	// Language
	if m.langCursor < len(m.languages) && m.languages[m.langCursor].code != "" {
		vals[phaseLanguage] = m.languages[m.langCursor].name
	} else {
		vals[phaseLanguage] = "auto-detect"
	}

	// Refine model
	vals[phaseRefine] = m.refineSummary()

	// Hotkey
	vals[phaseHotkey] = m.selectedHotkey()

	// Output
	if m.outputDir != "" {
		vals[phaseOutput] = m.outputDir
	} else {
		vals[phaseOutput] = "(not set)"
	}

	// Audio source
	vals[phaseAudioSource] = m.audioSourceOptions[m.audioSourceCursor]

	return vals
}

func (m SetupModel) viewModelSelect() string {
	var b strings.Builder
	b.WriteString("  Select models to download:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("(space to toggle, enter to continue)") + "\n\n")

	for i, model := range m.available {
		cursor := "  "
		if i == m.modelCursor {
			cursor = "▸ "
		}

		check := "○"
		checkStyle := CheckboxUnchecked
		if m.selected[i] {
			check = "●"
			checkStyle = CheckboxChecked
		}

		downloaded := ""
		if config.IsModelDownloaded(model.FileName) {
			downloaded = SuccessBadge.Render(" ✓ downloaded")
		}

		label := model.DisplayName
		if !model.Multilingual {
			label += " 🇬🇧"
		} else {
			label += " 🌍"
		}

		if i == m.modelCursor {
			b.WriteString(ActiveItemStyle.Render(fmt.Sprintf("%s%s %s%s", cursor, checkStyle.Render(check), label, downloaded)))
		} else {
			b.WriteString(NormalItemStyle.Render(fmt.Sprintf("%s%s %s%s", cursor, checkStyle.Render(check), label, downloaded)))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • space toggle • enter continue • esc back"))
	return b.String()
}

func (m SetupModel) viewDownloading() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("  %s Downloading: %s\n\n", m.spinner.View(), m.downloading))

	if m.currentFile != "" {
		b.WriteString(fmt.Sprintf("  File: %s\n", m.currentFile))
	}

	if m.totalBytes > 0 {
		barWidth := 28
		completed := int((m.percent / 100.0) * float64(barWidth))
		if completed > barWidth {
			completed = barWidth
		}
		if completed < 0 {
			completed = 0
		}
		bar := strings.Repeat("█", completed) + strings.Repeat("░", barWidth-completed)
		readMB := float64(m.bytesRead) / (1024 * 1024)
		totalMB := float64(m.totalBytes) / (1024 * 1024)
		speedMB := m.speedBPS / (1024 * 1024)

		b.WriteString(fmt.Sprintf("  [%s] %.1f%% (%.1f MB / %.1f MB)  %.1f MB/s\n\n",
			bar, m.percent, readMB, totalMB, speedMB))
	} else if m.bytesRead > 0 {
		readMB := float64(m.bytesRead) / (1024 * 1024)
		speedMB := m.speedBPS / (1024 * 1024)
		b.WriteString(fmt.Sprintf("  Downloaded: %.1f MB  (%.1f MB/s)\n\n", readMB, speedMB))
	} else if m.lastProgressMsg != "" {
		b.WriteString(fmt.Sprintf("  %s\n\n", m.lastProgressMsg))
	}

	if len(m.downloaded) > 0 {
		b.WriteString("  Completed:\n")
		for _, name := range m.downloaded {
			b.WriteString(SuccessBadge.Render(fmt.Sprintf("  ✓ %s\n", name)))
		}
		b.WriteString("\n")
	}

	if m.downloadErr != "" {
		b.WriteString(ErrorBadge.Render(fmt.Sprintf("  ✗ %s\n", m.downloadErr)))
	}

	b.WriteString(StatusBarStyle.Render("  Please wait while files are being downloaded..."))
	return b.String()
}

func (m SetupModel) viewBackend() string {
	var b strings.Builder
	b.WriteString("  Select transcription backend:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("A model on this machine, or the server entered in Settings") + "\n\n")

	descriptions := map[string]string{
		"openai": "OpenAI-compatible server — the one entered in Settings",
		"tc":     "On this machine — a GGUF model (Nemotron streaming, Whisper, ...) in the gleann-asr-helper sidecar",
	}

	for i, opt := range m.backendOptions {
		cursor := "  "
		if i == m.backendCursor {
			cursor = "▸ "
		}
		label := descriptions[opt]
		if label == "" {
			label = opt
		}
		if i == m.backendCursor {
			b.WriteString(ActiveItemStyle.Render(cursor + label))
		} else {
			b.WriteString(NormalItemStyle.Render(cursor + label))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back"))
	return b.String()
}

func (m SetupModel) viewDefaultModel() string {
	var b strings.Builder
	backend := m.backendOptions[m.backendCursor]
	b.WriteString(fmt.Sprintf("  Select default model (%s):\n\n", backend))

	filtered := m.filteredInstalledModels()

	if len(filtered) == 0 {
		hint := "Tip: models are GGUF files (e.g. nemotron-3.5-asr-q8-gguf, whisper-small-q8-gguf). " +
			"GGML and ONNX models of older versions are no longer loaded."
		b.WriteString(ErrorBadge.Render(fmt.Sprintf("  No model installed that this version loads. Download one first.\n  %s", hint)))
		b.WriteString("\n\n")
		b.WriteString(StatusBarStyle.Render("  esc go back to download models"))
		return b.String()
	}

	for i, model := range filtered {
		cursor := "  "
		if i == m.defaultCursor {
			cursor = "▸ "
		}

		label := fmt.Sprintf("%s (%s, %s)", model.Name, model.Size, model.Language)
		if i == m.defaultCursor {
			b.WriteString(ActiveItemStyle.Render(cursor + label))
		} else {
			b.WriteString(NormalItemStyle.Render(cursor + label))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back"))
	return b.String()
}

func (m SetupModel) viewLanguage() string {
	var b strings.Builder
	b.WriteString("  Select default language:\n\n")

	for i, lang := range m.languages {
		cursor := "  "
		if i == m.langCursor {
			cursor = "▸ "
		}
		label := lang.name
		if lang.code != "" {
			label = fmt.Sprintf("%s (%s)", lang.name, lang.code)
		}
		if i == m.langCursor {
			b.WriteString(ActiveItemStyle.Render(cursor + label))
		} else {
			b.WriteString(NormalItemStyle.Render(cursor + label))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back"))
	return b.String()
}

func (m SetupModel) viewHotkey() string {
	var b strings.Builder
	b.WriteString("  Set dictation hotkey:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("Select a hotkey for push-to-talk dictation") + "\n\n")

	for i, preset := range m.hotkeyPresets {
		cursor := "  "
		if i == m.hotkeyCursor {
			cursor = "▸ "
		}
		label := preset.label
		if i == m.hotkeyCursor {
			b.WriteString(ActiveItemStyle.Render(cursor + label))
		} else {
			b.WriteString(NormalItemStyle.Render(cursor + label))
		}
		b.WriteString("\n")
	}

	if m.hotkeyCustom {
		b.WriteString("\n")
		input := m.hotkeyInput
		if input == "" {
			input = "type hotkey combo…"
		}
		b.WriteString(lipgloss.NewStyle().
			Foreground(ColorPrimary).
			Bold(true).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorPrimary).
			Padding(0, 2).
			MarginLeft(2).
			Render("▎ " + input))
	}

	if m.hotkeyErr != "" {
		b.WriteString("\n" + ErrorBadge.Render("  "+m.hotkeyErr))
	}

	b.WriteString("\n\n")
	if m.hotkeyCustom {
		b.WriteString(StatusBarStyle.Render("  Type hotkey string • backspace to delete • enter to confirm • esc back"))
	} else {
		b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back"))
	}
	return b.String()
}

func (m SetupModel) viewOutput() string {
	var b strings.Builder
	b.WriteString("  Output Directory:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("Where transcription files (JSONL) are saved") + "\n\n")

	if m.outputEditing {
		b.WriteString(lipgloss.NewStyle().
			Foreground(ColorPrimary).
			Bold(true).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorPrimary).
			Padding(0, 2).
			MarginLeft(2).
			Render("▎ " + m.outputDir))
	} else {
		b.WriteString(NormalItemStyle.Render(fmt.Sprintf("    Path: %s", m.outputDir)))
	}
	b.WriteString("\n")

	b.WriteString("\n")
	if m.outputEditing {
		b.WriteString(StatusBarStyle.Render("  Type path • backspace to delete • enter to confirm • esc back"))
	} else {
		b.WriteString(StatusBarStyle.Render("  e edit path • enter continue • esc back"))
	}
	return b.String()
}

func (m SetupModel) viewAudioSource() string {
	var b strings.Builder
	b.WriteString("  Select audio source for listen mode:\n")
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorDimFg).Render("Choose what audio to capture for live transcription") + "\n\n")

	descriptions := map[string]string{
		"mic":     "Microphone — Default input device (voice)",
		"speaker": "Speaker — System audio / loopback (desktop audio)",
		"both":    "Both — Microphone + Speaker simultaneously",
	}

	hints := map[string]string{
		"mic":     "",
		"speaker": " (Linux: PulseAudio monitor, Windows: WASAPI loopback)",
		"both":    " (mixes mic + system audio into one stream)",
	}

	for i, opt := range m.audioSourceOptions {
		cursor := "  "
		if i == m.audioSourceCursor {
			cursor = "▸ "
		}
		label := descriptions[opt]
		if label == "" {
			label = opt
		}
		line := cursor + label
		if i == m.audioSourceCursor && hints[opt] != "" {
			line += lipgloss.NewStyle().Foreground(ColorDimFg).Render(hints[opt])
		}
		if i == m.audioSourceCursor {
			b.WriteString(ActiveItemStyle.Render(line))
		} else {
			b.WriteString(NormalItemStyle.Render(line))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • esc back"))
	return b.String()
}

func (m SetupModel) viewSummary() string {
	var b strings.Builder
	b.WriteString("  Configuration Summary:\n\n")

	defaultModel := "(none)"
	if name := m.defaultModelName(); name != "" {
		defaultModel = name
	}

	lang := "auto-detect"
	if m.langCursor < len(m.languages) && m.languages[m.langCursor].code != "" {
		lang = m.languages[m.langCursor].name
	}

	hotkey := m.selectedHotkey()

	backend := m.backendOptions[m.backendCursor]
	audioSource := m.audioSourceOptions[m.audioSourceCursor]
	outputDir := m.outputDir
	if outputDir == "" {
		outputDir = "(not set)"
	}

	items := []struct{ k, v string }{
		{"Default Model", defaultModel},
		{"Language", lang},
		{"Refine Model", m.refineSummary()},
		{"Backend", backend},
	}
	if desktopBuild {
		items = append(items,
			struct{ k, v string }{"Dictation Hotkey", hotkey},
			struct{ k, v string }{"Audio Source", audioSource})
	}
	items = append(items,
		struct{ k, v string }{"Output Directory", outputDir},
		struct{ k, v string }{"Models Installed", fmt.Sprintf("%d", len(m.installedModels))},
		struct{ k, v string }{"Config Path", config.ConfigPath()},
	)

	for _, item := range items {
		b.WriteString(fmt.Sprintf("  %s  %s\n",
			lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Width(20).Render(item.k),
			lipgloss.NewStyle().Foreground(ColorFg).Render(item.v),
		))
	}

	b.WriteString("\n")
	b.WriteString(SuccessBadge.Render("  Press enter/y to save, n to cancel"))
	b.WriteString("\n")
	b.WriteString(StatusBarStyle.Render("  Config will be saved to " + config.ConfigPath()))
	return b.String()
}
