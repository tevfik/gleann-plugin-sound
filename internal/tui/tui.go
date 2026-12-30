// Package tui provides the interactive terminal user interface for gleann-plugin-sound.
package tui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
)

// desktopBuild reports whether this binary has the commands that use a
// microphone, hotkeys and the keyboard. A variable so tests cover both builds.
var desktopBuild = buildinfo.Desktop

// Run starts the interactive TUI application loop.
// It shows the home screen and routes to sub-screens.
// If onboarding (setup) is not completed, only Setup + Quit are shown.
// After setup is done, the full menu (Dictate, Listen, Serve, Test, ...) appears.
func Run() error {
	for {
		// ── Home screen ──
		home := NewHomeModel()
		p := tea.NewProgram(home, tea.WithAltScreen())
		result, err := p.Run()
		if err != nil {
			return fmt.Errorf("home screen: %w", err)
		}
		h := result.(HomeModel)
		if h.Quitting() {
			return nil
		}

		switch h.Chosen() {
		case ScreenSetup:
			if err := runSetup(); err != nil {
				return err
			}
		case ScreenDictate:
			runCLIMode(h.Config(), "dictate")
		case ScreenListen:
			runCLIMode(h.Config(), "listen")
		case ScreenServe:
			runServeToggle()
		case ScreenDaemonToggle:
			runDaemonToggle()
		case ScreenInstall:
			if err := runInstall(NewInstallModel()); err != nil {
				return err
			}
		case ScreenUninstall:
			if err := runInstall(NewUninstallModel()); err != nil {
				return err
			}
		case ScreenTest:
			runCLIMode(h.Config(), "test")
		case ScreenSpeakers:
			runSpeakers()
		case ScreenModels:
			runSubcommand("models", "verify")
		case ScreenUpdate:
			runSubcommand("update")
		case ScreenSettings:
			if _, err := tea.NewProgram(NewSettingsModel(), tea.WithAltScreen()).Run(); err != nil {
				return fmt.Errorf("settings: %w", err)
			}
		}
	}
}

// ── Internal screen runners ────────────────────────────────────

func runSetup() error {
	if err := config.Check(); err != nil {
		fmt.Fprintf(os.Stderr, "\n✗ %v\n  Setup would replace it: correct or remove it first.\n", err)
		waitForEnter()
		return nil
	}
	m := NewSetupModel(config.Load())
	p := tea.NewProgram(m, tea.WithAltScreen())
	result, err := p.Run()
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	sm := result.(SetupModel)
	if sm.Cancelled() {
		return nil // go back to home
	}

	if r := sm.Result(); r != nil {
		if err := config.Save(r); err != nil {
			fmt.Fprintf(os.Stderr, "\n✗ The settings were not saved: %v\n", err)
			waitForEnter()
		}
	}
	return nil
}

// runInstall shows the Install or Uninstall screen and does what was selected
// there in the plain terminal, where sudo can ask for a password.
func runInstall(m InstallModel) error {
	result, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}
	if m = result.(InstallModel); !m.Done() || len(m.chosen()) == 0 {
		return nil
	}
	if m.uninstall {
		fmt.Println()
		for _, o := range m.chosen() {
			fmt.Println("  • " + o.label)
		}
		if !confirm(os.Stdin, "Do this now?") {
			return nil
		}
	}
	m.runSteps(os.Stdout)
	waitForEnter()
	return nil
}

// confirm asks a yes/no question; anything but yes is no.
func confirm(in io.Reader, question string) bool {
	fmt.Print(question + " [y/N] ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func waitForEnter() {
	fmt.Println("\nPress enter to return to menu...")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

// runSpeakers shows the voice manager; adding or re-recording a voice hands the
// terminal to `speakers record <name>` and comes back to the list.
func runSpeakers() {
	for {
		p := tea.NewProgram(NewSpeakersModel(speaker.DefaultPath()), tea.WithAltScreen())
		result, err := p.Run()
		if err != nil {
			fmt.Fprintf(os.Stderr, "speakers: %v\n", err)
			return
		}
		m := result.(SpeakersModel)
		if action, name := m.Action(); action == spActionRecord {
			runSubcommand("speakers", "record", name, "--lang", m.Lang())
			continue
		}
		return
	}
}

// runSubcommand runs another gleann-plugin-sound command in this terminal and
// waits for enter before the TUI redraws.
func runSubcommand(args ...string) {
	if err := runSelf(args...); err != nil {
		fmt.Fprintf(os.Stderr, "\n%v\n", err)
	}
	waitForEnter()
}

// runSelf runs another gleann-plugin-sound command in this terminal.
func runSelf(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return runProgram(exe, args...)
}

func runProgram(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return runForeground(cmd)
}

// runCLIMode launches a gleann-plugin-sound subcommand (dictate, listen, plugin-serve, test)
// in the current terminal with config-derived flags, then returns to the TUI.
func runCLIMode(cfg *config.Config, mode string) {
	args := []string{mode}
	if cfg != nil {
		if cfg.DefaultModel != "" {
			args = append(args, "--model", cfg.DefaultModel)
		}
		if cfg.Language != "" {
			args = append(args, "--language", cfg.Language)
		}
		if cfg.Backend != "" {
			args = append(args, "--backend", cfg.Backend)
		}
		if mode == "dictate" && cfg.Hotkey != "" {
			args = append(args, "--key", cfg.Hotkey)
		}
		if (mode == "listen" || mode == "transcribe") && cfg.OutputDir != "" {
			args = append(args, "--output", cfg.OutputDir)
		}
		if mode == "listen" && cfg.AudioSource != "" && cfg.AudioSource != "mic" {
			args = append(args, "--source", cfg.AudioSource)
		}
		if mode == "test" && cfg.Hotkey != "" {
			args = append(args, "--key", cfg.Hotkey)
		}
	}

	runSubcommand(args...)
}

func runDaemonToggle() {
	fmt.Println()
	if isDaemonRunning() {
		fmt.Println("⏹  Stopping and removing dictate background daemon...")
		if err := removeDaemon(); err != nil {
			fmt.Printf("✗ Error: %v\n", err)
		} else {
			fmt.Println("✓ Dictate background daemon stopped and disabled.")
		}
	} else {
		fmt.Println("🚀 Installing and starting dictate background daemon...")
		if err := installDaemon(); err != nil {
			fmt.Printf("✗ Error: %v\n", err)
		} else {
			fmt.Println("✓ Dictate background daemon installed and started.")
			fmt.Println("  Push-to-talk hotkey is now active system-wide at login.")
			fmt.Println("  Logs: journalctl --user -u gleann-plugin-sound-dictate -f")
		}
	}
	waitForEnter()
}

// runForeground runs cmd in this terminal. Ctrl+C reaches the whole
// foreground process group, so while cmd runs this process ignores it: the
// key stops the command and the menu comes back instead of closing.
func runForeground(cmd *exec.Cmd) error {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	return cmd.Run()
}
