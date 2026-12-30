package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/systools"
)

// Screen represents the active screen.
type Screen int

const (
	ScreenHome Screen = iota
	ScreenSetup
	ScreenDictate
	ScreenListen
	ScreenServe
	ScreenDaemonToggle
	ScreenInstall
	ScreenUninstall
	ScreenTest
	ScreenSpeakers
	ScreenUpdate
	ScreenSettings
	ScreenModels
)

type menuItem struct {
	title  string
	desc   string
	icon   string
	screen Screen
}

var (
	setupMenuItem  = menuItem{title: "Setup", desc: "Guided setup of models & language", icon: "⚙ ", screen: ScreenSetup}
	updateMenuItem = menuItem{title: "Update", desc: "Update from the latest GitHub release", icon: "⬆ ", screen: ScreenUpdate}
	quitMenuItem   = menuItem{title: "Quit", desc: "Exit", icon: "👋", screen: ScreenHome}
)

// Menu items shown before onboarding is completed.
var preSetupMenuItems = []menuItem{setupMenuItem, updateMenuItem, quitMenuItem}

// buildPostSetupMenuItems builds the menu with live daemon status: first what
// only the desktop build can do (it needs a microphone, hotkeys and the
// keyboard), then what every build and the other gleann plugins have.
func buildPostSetupMenuItems() []menuItem {
	var items []menuItem
	if desktopBuild {
		daemon := menuItem{title: "Daemon (Start)", desc: "Run push-to-talk dictation in the background, starting at login", icon: "🚀", screen: ScreenDaemonToggle}
		if isDaemonRunning() {
			daemon = menuItem{title: "Daemon (Stop)", desc: "Push-to-talk dictation runs in the background: select to stop & remove", icon: "⏹ ", screen: ScreenDaemonToggle}
		}
		items = append(items,
			menuItem{title: "Dictate", desc: "Push-to-talk voice dictation", icon: "🎙 ", screen: ScreenDictate},
			menuItem{title: "Listen", desc: "Continuous real-time transcription", icon: "👂", screen: ScreenListen},
			daemon,
			menuItem{title: "Test", desc: "Diagnose mic, hotkey, speech model & keyboard", icon: "🔬", screen: ScreenTest},
			menuItem{title: "Speakers", desc: "Enrol voices (record from the mic) so meetings show names", icon: "🗣 ", screen: ScreenSpeakers},
		)
	}
	return append(items,
		serveMenuItem(),
		menuItem{title: "Models", desc: "Check the downloaded model files", icon: "🧩", screen: ScreenModels},
		setupMenuItem,
		menuItem{title: "Settings", desc: "Change one setting (the same ones as the gleann web UI)", icon: "🎛 ", screen: ScreenSettings},
		updateMenuItem,
		menuItem{title: "Install", desc: "Copy to ~/.local/bin, shell completions, register with gleann", icon: "📦", screen: ScreenInstall},
		menuItem{title: "Uninstall", desc: "Remove from gleann, the program, settings or models; asks first", icon: "🗑 ", screen: ScreenUninstall},
		quitMenuItem,
	)
}

// HomeModel is the main TUI hub.
type HomeModel struct {
	cursor   int
	width    int
	height   int
	quitting bool
	chosen   Screen
	items    []menuItem
	cfg      *config.Config
	warnings []string // why the settings cannot be used
}

// NewHomeModel creates a home screen, loading config to determine menu.
func NewHomeModel() HomeModel {
	m := newHomeModelWithConfig(config.Load())
	if err := config.Check(); err != nil {
		m.warnings = append(m.warnings, err.Error())
	}
	return m
}

// NewHomeModelWithConfig creates a home screen with the given config (for testing).
func NewHomeModelWithConfig(cfg *config.Config) HomeModel {
	return newHomeModelWithConfig(cfg)
}

func newHomeModelWithConfig(cfg *config.Config) HomeModel {
	items := preSetupMenuItems
	if cfg != nil && cfg.Completed {
		items = buildPostSetupMenuItems()
	}
	m := HomeModel{items: items, cfg: cfg}
	if cfg != nil && cfg.Completed {
		if _, err := config.Resolve(cfg.DefaultModel, cfg.Backend); err != nil {
			m.warnings = append(m.warnings, err.Error())
		}
	}
	return m
}

func (m HomeModel) Init() tea.Cmd { return nil }

func (m HomeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			m.quitting = true
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.items)-1 {
				m.cursor++
			}
		case "enter":
			if m.cursor < len(m.items) {
				item := m.items[m.cursor]
				if item.title == "Quit" {
					m.quitting = true
				} else {
					m.chosen = item.screen
				}
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m HomeModel) Chosen() Screen         { return m.chosen }
func (m HomeModel) Quitting() bool         { return m.quitting }
func (m HomeModel) Config() *config.Config { return m.cfg }

func (m HomeModel) View() string {
	if m.quitting {
		return "\n  " + lipgloss.NewStyle().Foreground(ColorMuted).Render("Bye! 👋") + "\n"
	}

	scr := screen{width: m.width, height: m.height, logo: Logo(), active: m.cursor,
		head: SubtitleStyle.Render("  Local speech-to-text companion for gleann") + "\n"}
	for i, item := range m.items {
		if i == m.cursor {
			scr.rows = append(scr.rows, ActiveItemStyle.Render(fmt.Sprintf("▸ %s %s", item.icon, item.title))+"\n"+
				wrap(ActiveDescStyle.PaddingLeft(4), item.desc, m.width))
		} else {
			scr.rows = append(scr.rows, NormalItemStyle.Render(fmt.Sprintf("%s %s", item.icon, item.title))+"\n"+
				wrap(DescStyle, item.desc, m.width))
		}
	}

	var foot strings.Builder
	warnings := m.warnings
	if t := systools.FFmpeg(); !t.OK {
		warnings = append(warnings[:len(warnings):len(warnings)], "ffmpeg is not installed: "+t.NeededFor+" needs it\n"+t.Hint())
	}
	for _, w := range warnings {
		foot.WriteString("\n" + wrap(ErrorBadge.PaddingLeft(2), "⚠ "+w, m.width) + "\n")
	}
	if m.cfg != nil && m.cfg.Completed {
		foot.WriteString("\n" + wrap(lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(2), m.status(), m.width) + "\n")
	}
	foot.WriteString(StatusBarStyle.Render("  ↑/↓ navigate • enter select • q quit"))
	scr.foot = foot.String()
	return scr.render()
}

// status is the line about the current settings.
func (m HomeModel) status() string {
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	s := fmt.Sprintf("models: %s │ lang: %s", or(strings.Join(modelNames(m.cfg.Models), ", "), "none"), or(m.cfg.Language, "auto"))
	if desktopBuild {
		s += " │ hotkey: " + or(m.cfg.Hotkey, config.DefaultHotkey)
	}
	return s + " │ backend: " + or(m.cfg.Backend, config.DefaultBackend)
}
