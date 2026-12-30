package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
	"github.com/tevfik/gleann/modules/settings"
)

type speakersState int

const (
	spList          speakersState = iota
	spNaming                      // typing the name of a new voice
	spVoice                       // actions for one voice
	spConfirmDelete               // "forget this voice?"
)

// speakersAction is what the screen asks its caller to do after it quits.
type speakersAction int

const (
	spActionNone speakersAction = iota
	// spActionRecord: run `speakers record <name>` (the terminal goes to it).
	spActionRecord
)

// spRowKind is one kind of row in the speakers menu.
type spRowKind int

const (
	rowVoice spRowKind = iota
	rowAdd
	rowMatch
	rowThreshold
	rowScore        // show the match score next to names (speaker_score)
	rowTranscribeTh // transcription match threshold (speaker_threshold)
	rowMethod       // how files are labelled (speaker_method)
	rowMerge        // diarization merge threshold (speaker_merge_threshold)
	rowBack
)

type spRow struct {
	kind  spRowKind
	voice int // index into the registry for rowVoice
}

// SpeakersModel manages enrolled voices and the dictate voice match: a menu
// moved through with the arrow keys, like the home screen. Recording is done
// by `speakers record`.
type SpeakersModel struct {
	reg    *speaker.Registry
	path   string
	width  int
	height int
	state  speakersState
	cursor int // row in the main menu
	sub    int // row in the voice and confirm menus
	voice  int // voice the sub-menu is about
	input  string
	notice string
	err    error

	action speakersAction
	name   string // for spActionRecord
	lang   string // language of the text read aloud (tr, en)
	done   bool

	// The dictate voice-match settings, edited through config.Settings like
	// every other setting.
	prefs *settings.Registry[config.Config]
	cfg   *config.Config
}

const (
	keyMatch      = "dictate_speaker_match"
	keyThreshold  = "dictate_speaker_threshold"
	keyScore      = "speaker_score"
	keyTranscribe = "speaker_threshold"
	keyMethod     = "speaker_method"
	keyMerge      = "speaker_merge_threshold"
)

// matchOn reports whether dictation types only enrolled voices.
func (m SpeakersModel) matchOn() bool { return m.prefs.Value(m.cfg, keyMatch) == true }

// matchTh is the voice threshold dictation uses.
func (m SpeakersModel) matchTh() float64 { return m.cfg.DictateThreshold() }

// scoreOn reports whether names are shown with their match score.
func (m SpeakersModel) scoreOn() bool { return m.prefs.Value(m.cfg, keyScore) == true }

// preview shows how a name looks with the current score setting, using the
// first enrolled name.
func (m SpeakersModel) preview() string {
	name := "Alex"
	if m.reg != nil && m.reg.Len() > 0 {
		name = m.reg.Profiles[0].Name
	}
	return core.FormatSpeaker(name, core.ScorePtr(name, 0.82), "", m.scoreOn())
}

// NewSpeakersModel loads the registry at path.
func NewSpeakersModel(path string) SpeakersModel {
	prefs := config.SettingsFor(true) // the screen belongs to the desktop build
	cfg, _ := prefs.Load()
	m := SpeakersModel{path: path, lang: speaker.NormalizeLanguage(cfg.Language), prefs: prefs, cfg: cfg}
	m.reload()
	return m
}

func (m *SpeakersModel) reload() {
	reg, err := speaker.LoadRegistry(m.path)
	if err != nil {
		m.err = err
		reg = &speaker.Registry{}
	}
	m.reg = reg
	if n := len(m.rows()); m.cursor >= n {
		m.cursor = n - 1
	}
}

// rows lists the main menu: the voices, then the actions and settings.
func (m SpeakersModel) rows() []spRow {
	var rows []spRow
	for i := range m.reg.Profiles {
		rows = append(rows, spRow{kind: rowVoice, voice: i})
	}
	rows = append(rows, spRow{kind: rowAdd}, spRow{kind: rowMatch})
	if m.prefs.Visible(m.cfg, keyThreshold) {
		rows = append(rows, spRow{kind: rowThreshold})
	}
	if m.prefs.Visible(m.cfg, keyScore) {
		rows = append(rows, spRow{kind: rowScore})
	}
	if m.prefs.Visible(m.cfg, keyTranscribe) {
		rows = append(rows, spRow{kind: rowTranscribeTh})
	}
	rows = append(rows, spRow{kind: rowMethod})
	if m.prefs.Visible(m.cfg, keyMerge) {
		rows = append(rows, spRow{kind: rowMerge})
	}
	return append(rows, spRow{kind: rowBack})
}

func (m SpeakersModel) Init() tea.Cmd { return nil }

// Action reports what to do after the screen has quit.
func (m SpeakersModel) Action() (speakersAction, string) { return m.action, m.name }

// Lang is the language of the reading text the user chose.
func (m SpeakersModel) Lang() string { return m.lang }

// Done reports that the user left the screen.
func (m SpeakersModel) Done() bool { return m.done }

// voiceActions are the rows of the per-voice menu.
var voiceActions = []string{"Re-record", "Forget this voice", "Back"}

// confirmActions are the rows of the "forget?" menu.
var confirmActions = []string{"Cancel", "Yes, forget"}

func (m SpeakersModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		m.width, m.height = size.Width, size.Height
		return m, nil
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if key.String() == "ctrl+c" {
		m.done = true
		return m, tea.Quit
	}
	switch m.state {
	case spNaming:
		return m.updateNaming(key)
	case spVoice:
		return m.updateVoice(key)
	case spConfirmDelete:
		return m.updateConfirm(key)
	}

	rows := m.rows()
	switch key.String() {
	case "esc", "q":
		m.done = true
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(rows)-1 {
			m.cursor++
		}
	case "left", "right":
		dir := 1
		if key.String() == "left" {
			dir = -1
		}
		switch rows[m.cursor].kind {
		case rowThreshold:
			m.updateMatch(func(c *config.Config) error { return m.prefs.Step(c, keyThreshold, dir) })
		case rowTranscribeTh:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Step(c, keyTranscribe, dir) })
		case rowMethod:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Step(c, keyMethod, dir) })
		case rowMerge:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Step(c, keyMerge, dir) })
		}
	case "enter", " ":
		switch r := rows[m.cursor]; r.kind {
		case rowVoice:
			m.state, m.voice, m.sub, m.notice, m.err = spVoice, r.voice, 0, "", nil
		case rowAdd:
			m.state, m.input, m.notice, m.err = spNaming, "", "", nil
		case rowMatch:
			m.updateMatch(func(c *config.Config) error { return m.prefs.Step(c, keyMatch, 1) })
		case rowThreshold:
			m.updateMatch(func(c *config.Config) error { return m.prefs.Reset(c, keyThreshold) })
		case rowScore:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Step(c, keyScore, 1) })
		case rowTranscribeTh:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Reset(c, keyTranscribe) })
		case rowMethod:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Step(c, keyMethod, 1) })
		case rowMerge:
			m.updateTranscription(func(c *config.Config) error { return m.prefs.Reset(c, keyMerge) })
		case rowBack:
			m.done = true
			return m, tea.Quit
		}
	}
	return m, nil
}

// moveSub moves the cursor of a sub-menu with n rows.
func (m *SpeakersModel) moveSub(key string, n int) {
	switch key {
	case "up", "k":
		if m.sub > 0 {
			m.sub--
		}
	case "down", "j":
		if m.sub < n-1 {
			m.sub++
		}
	}
}

func (m SpeakersModel) updateVoice(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.moveSub(key.String(), len(voiceActions))
	switch key.String() {
	case "esc", "q", "left":
		m.state = spList
	case "enter", " ":
		switch m.sub {
		case 0:
			m.action, m.name = spActionRecord, m.reg.Profiles[m.voice].Name
			return m, tea.Quit
		case 1:
			m.state, m.sub = spConfirmDelete, 0
		default:
			m.state = spList
		}
	}
	return m, nil
}

func (m SpeakersModel) updateConfirm(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.moveSub(key.String(), len(confirmActions))
	switch key.String() {
	case "esc", "q", "left":
		m.state, m.sub = spVoice, 1
	case "enter", " ":
		if m.sub == 1 && m.voice < m.reg.Len() {
			name := m.reg.Profiles[m.voice].Name
			_, err := speaker.Update(m.path, func(reg *speaker.Registry) error {
				reg.Remove(name)
				return nil
			})
			if err != nil {
				m.err = err
			} else {
				m.notice = fmt.Sprintf("Forgot %s.", name)
			}
			m.reload()
			m.state = spList
			return m, nil
		}
		m.state, m.sub = spVoice, 1
	}
	return m, nil
}

// restartDictate is replaced in tests so they never touch the real daemon.
var restartDictate = RestartDaemon

// updateMatch changes the dictate voice-match settings, saves them and
// restarts a running dictate daemon so they take effect.
func (m *SpeakersModel) updateMatch(change func(*config.Config) error) {
	if !m.save(change) {
		return
	}
	switch restarted, err := restartDictate(); {
	case err != nil:
		m.notice = fmt.Sprintf("Saved, but restarting the dictate daemon failed (%v): restart it from the Daemon menu.", err)
	case restarted:
		m.notice = "Saved. The dictate daemon was restarted and uses the new setting."
	default:
		m.notice = "Saved. It applies the next time dictate starts."
	}
}

// updateTranscription changes a setting of transcripts (match score, match
// threshold). Dictation does not read them, so no daemon is restarted; 'transcribe'
// and 'listen' read sound.json when they start, plugin-serve needs a restart.
func (m *SpeakersModel) updateTranscription(change func(*config.Config) error) {
	if m.save(change) {
		m.notice = "Saved. 'transcribe' and 'listen' use it from the next run; restart plugin-serve to apply it there."
	}
}

// save applies change to sound.json and keeps the result; false on an error,
// which is shown on the screen.
func (m *SpeakersModel) save(change func(*config.Config) error) bool {
	cfg := config.Load()
	if cfg == nil {
		if _, err := m.prefs.Load(); err != nil { // there is one, but it is damaged
			m.err = err
			return false
		}
		m.err = fmt.Errorf("no configuration yet: run Setup first")
		return false
	}
	if err := change(cfg); err != nil {
		m.err = err
		return false
	}
	if err := config.Save(cfg); err != nil {
		m.err = err
		return false
	}
	m.err, m.cfg = nil, cfg
	return true
}

func (m SpeakersModel) updateNaming(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc":
		m.state = spList
	case "tab", "left", "right":
		m.lang = speaker.ReadingLanguages[(indexOf(speaker.ReadingLanguages, m.lang)+1)%len(speaker.ReadingLanguages)]
	case "enter":
		if name := strings.TrimSpace(m.input); name != "" {
			m.action, m.name = spActionRecord, name
			return m, tea.Quit
		}
	case "backspace":
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
	default:
		switch key.Type {
		case tea.KeyRunes:
			m.input += string(key.Runes)
		case tea.KeySpace: // its Runes already hold the space
			m.input += " "
		}
	}
	return m, nil
}

func (m SpeakersModel) View() string {
	scr := screen{width: m.width, height: m.height,
		head: "\n" + TitleStyle.Render("  🗣  Speakers") + "\n" +
			wrap(SubtitleStyle.PaddingLeft(2), "Voices that dictation, 'listen' and 'plugin-serve' recognise by name", m.width) + "\n"}

	switch m.state {
	case spNaming:
		scr.rows = []string{
			lipgloss.NewStyle().Foreground(ColorAccent).Render("  Name: " + clipStart(m.input, max(m.width-10, 0)) + "█"),
			"",
			DescStyle.Render("You will read this aloud (" + speaker.LanguageName(m.lang) + "):"),
			wrap(lipgloss.NewStyle().Foreground(ColorFg).PaddingLeft(4), speaker.ReadingText(m.lang), m.width),
			"",
			DescStyle.Render("Record in the room where you will use it, with no one else talking."),
		}
		scr.foot = StatusBarStyle.Render("  type the name • ←/→ or tab language • enter record 25 s • esc cancel")
		return scr.render()
	case spVoice, spConfirmDelete:
		p := m.reg.Profiles[m.voice]
		items, title := voiceActions, fmt.Sprintf("%s  (%d samples)", p.Name, p.Samples)
		if m.state == spConfirmDelete {
			items, title = confirmActions, fmt.Sprintf("Forget %s? Dictation and transcripts will no longer recognise this voice.", p.Name)
		}
		scr.head += wrap(lipgloss.NewStyle().Foreground(ColorAccent).PaddingLeft(2), title, m.width) + "\n\n"
		scr.active = m.sub
		for i, it := range items {
			if i == m.sub {
				scr.rows = append(scr.rows, ActiveItemStyle.Render("▸ "+it))
			} else {
				scr.rows = append(scr.rows, NormalItemStyle.Render(it))
			}
		}
		scr.foot = selectHint
		return scr.render()
	}

	scr.active = m.cursor
	for i, r := range m.rows() {
		icon, title, desc := m.rowText(r)
		if i == m.cursor {
			scr.rows = append(scr.rows, ActiveItemStyle.Render(clip(fmt.Sprintf("▸ %s %s", icon, title), m.width-3))+"\n"+
				wrap(ActiveDescStyle.PaddingLeft(4), desc, m.width))
		} else {
			scr.rows = append(scr.rows, NormalItemStyle.Render(clip(fmt.Sprintf("%s %s", icon, title), m.width-5))+"\n"+
				wrap(DescStyle, desc, m.width))
		}
	}
	foot := "\n"
	if m.notice != "" {
		foot += wrap(lipgloss.NewStyle().Foreground(ColorSuccess).PaddingLeft(2), m.notice, m.width) + "\n"
	}
	if m.err != nil {
		foot += wrap(ErrorBadge.PaddingLeft(2), m.err.Error(), m.width) + "\n"
	}
	hint := "  ↑/↓ navigate • enter select • esc back"
	if rows := m.rows(); m.cursor < len(rows) {
		switch rows[m.cursor].kind {
		case rowThreshold, rowTranscribeTh, rowMerge:
			hint = "  ↑/↓ navigate • ←/→ change threshold • enter reset to default • esc back"
		case rowMethod:
			hint = "  ↑/↓ navigate • ←/→ or enter switch method • esc back"
		case rowScore:
			hint = "  ↑/↓ navigate • enter show/hide the score • esc back"
		}
	}
	scr.foot = foot + StatusBarStyle.MarginTop(0).Render(hint)
	return scr.render()
}

// rowText is the icon, title and description of one menu row.
func (m SpeakersModel) rowText(r spRow) (icon, title, desc string) {
	switch r.kind {
	case rowVoice:
		p := m.reg.Profiles[r.voice]
		return "👤", p.Name, fmt.Sprintf("%d samples • re-record or forget", p.Samples)
	case rowAdd:
		desc := "Record 25 s of a new voice from the microphone"
		if m.reg.Len() == 0 {
			desc = "No voices enrolled yet: record the first one (25 s from the microphone)"
		}
		return "➕", "Add a voice", desc
	case rowMatch:
		if !m.matchOn() {
			return "🔓", settingLabel(keyMatch) + "  [off]", "Dictation types every voice it hears. Enter to type only enrolled voices."
		}
		desc := "Dictation types only enrolled voices, after each pause. Enter to turn off."
		if m.reg.Len() == 0 {
			desc = "No voice enrolled yet: nothing is filtered until you add one."
		}
		return "🔒", settingLabel(keyMatch) + "  [on]", desc
	case rowThreshold:
		val := fmt.Sprintf("◂ %.2f ▸", m.matchTh())
		if m.prefs.IsDefault(m.cfg, keyThreshold) {
			val += "  (default)"
		}
		return "🎚 ", settingLabel(keyThreshold) + "  " + val,
			"Others still typed: raise it. Your own words dropped: lower it. The dictate log shows each score."
	case rowScore:
		state := "off"
		if m.scoreOn() {
			state = "on"
		}
		return "📊", settingLabel(keyScore) + "  [" + state + "]",
			"Preview: " + m.preview() + "  • cosine similarity, not a probability; JSON always has it"
	case rowTranscribeTh:
		val := fmt.Sprintf("◂ %s ▸", m.prefs.Display(m.cfg, keyTranscribe))
		if m.prefs.IsDefault(m.cfg, keyTranscribe) {
			val += "  (default)"
		}
		return "🎚 ", settingLabel(keyTranscribe) + "  " + val,
			"Per-stretch files, the one-speaker fallback and live use: below this score a stretch is “?”. Diarized files use a fixed floor of 0.45 and have no “?”."
	case rowMethod:
		val := "◂ " + m.prefs.Display(m.cfg, keyMethod) + " ▸"
		desc := "Files: decide who spoke when over the whole recording, then name the voices (A, B, C when unknown). Best for meetings."
		if m.prefs.Value(m.cfg, keyMethod) == core.SpeakerMethodPerStretch {
			desc = "Files: match every stretch of speech on its own. Simple, but short replies are often “?”. Live use is always per utterance."
		}
		return "🧭", settingLabel(keyMethod) + "  " + val, desc
	case rowMerge:
		val := fmt.Sprintf("◂ %s ▸", m.prefs.Display(m.cfg, keyMerge))
		if m.prefs.IsDefault(m.cfg, keyMerge) {
			val += "  (default)"
		}
		return "🎚 ", settingLabel(keyMerge) + "  " + val,
			"Two voices merged into one speaker: raise it. One voice split into two: lower it."
	default:
		return "← ", "Back", "Return to the main menu"
	}
}

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}
