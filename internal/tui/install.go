package tui

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
)

// ── Install Model ──────────────────────────────────────────────

// InstallModel is the list of what to install or remove. It only collects the
// choice: the steps run in the plain terminal after the screen has closed
// (runSteps), as some ask for a password or take a while.
type InstallModel struct {
	width     int
	height    int
	cancelled bool
	done      bool // enter was pressed: run the selected steps
	uninstall bool

	// Options (toggleable).
	options []installOpt
	cursor  int
}

type installOpt struct {
	id       string
	label    string
	desc     string
	selected bool
	// hidden options are neither shown nor run: what this build has no use for.
	hidden bool
	// run does the step and says what it did, one line per result.
	run func() ([]string, error)
}

// onnxBuild reports whether this binary uses ONNX Runtime at all. A variable
// so tests cover both.
var onnxBuild = buildinfo.SpeakerNames

// did turns a step that only fails or not into one with a result line.
func did(text string, step func() error) func() ([]string, error) {
	return func() ([]string, error) {
		if err := step(); err != nil {
			return nil, err
		}
		return []string{text}, nil
	}
}

func NewInstallModel() InstallModel {
	// Pre-select daemon option if it's already installed/running.
	daemonPreSelected := desktopBuild && isDaemonRunning()

	// The entry in plugins.json names the program that wrote it: the copy, once
	// it has been made.
	copied := false
	return InstallModel{options: []installOpt{
		{id: "binary", label: "Copy binary to ~/.local/bin", desc: "Puts gleann-plugin-sound on the PATH", selected: true,
			run: did("Binary installed to "+installedBinary(), func() error {
				err := installBinary()
				copied = err == nil
				return err
			})},
		{id: "register", label: "Register with gleann", desc: "Adds the plugin to plugins.json, so gleann transcribes audio files", selected: true,
			run: func() ([]string, error) { // install says itself what it did
				if copied {
					return nil, runProgram(installedBinary(), "install")
				}
				return nil, runSelf("install")
			}},
		{id: "completions", label: "Shell completions", desc: "bash, zsh, fish", selected: true,
			run: func() ([]string, error) {
				done := installCompletions()
				if len(done) == 0 {
					return nil, fmt.Errorf("no shell completions installed")
				}
				return done, nil
			}},
		{id: "input", label: "Setup input group", desc: "udev rules for evdev keyboard access (requires sudo)", selected: desktopBuild, hidden: !desktopBuild,
			run: did("Input group configured (re-login to activate)", setupInputGroup)},
		{id: "onnx", label: "Install ONNX Runtime system-wide", desc: "Copies libonnxruntime to /usr/local/lib (requires sudo)", selected: onnxBuild, hidden: !onnxBuild,
			run: did("ONNX Runtime installed system-wide", installONNXRuntimeSystemWide)},
		{id: "daemon", label: "Start dictate daemon at login", desc: "Push-to-talk in the background (systemd/launchd/schtasks)", selected: daemonPreSelected, hidden: !desktopBuild,
			run: did("Dictate daemon installed & started", installDaemon)},
	}}
}

func NewUninstallModel() InstallModel {
	return InstallModel{uninstall: true, options: []installOpt{
		// The first step needs the binary, so it is removed later.
		{id: "register", label: "Remove from gleann", desc: "Takes the plugin out of plugins.json", selected: true,
			run: func() ([]string, error) { return nil, runSelf("uninstall") }}, // it says itself what it did
		{id: "serve", label: "Stop & remove the background plugin server", desc: "What Serve (Enable) started; it starts at login", selected: ServeEnabled(),
			run: did("Stopped & removed the background plugin server", DisableServe)},
		{id: "daemon", label: "Stop & remove dictate daemon", desc: "Push-to-talk in the background", selected: desktopBuild, hidden: !desktopBuild,
			run: did("Stopped & removed dictate daemon", removeDaemon)},
		{id: "completions", label: "Remove shell completions", desc: "bash, zsh, fish", selected: true,
			run: func() ([]string, error) { return removeCompletions(), nil }},
		{id: "binary", label: "Remove binary from ~/.local/bin", desc: "Deletes " + installedBinary(), selected: true,
			run: did("Removed binary", func() error { return removeFile(installedBinary()) })},
		{id: "onnx", label: "Remove system-wide ONNX Runtime", desc: "Removes libonnxruntime from /usr/local/lib (requires sudo)", hidden: !onnxBuild,
			run: did("Removed system-wide ONNX Runtime library", removeONNXRuntimeSystemWide)},
		{id: "config", label: "Remove config", desc: "Deletes " + config.ConfigPath(),
			run: did("Removed config", func() error { return removeFile(config.ConfigPath()) })},
		{id: "models", label: "Remove speech models", desc: "Deletes the models of this plugin's catalog; those of other plugins and your own files stay",
			run: removeModels},
	}}
}

// installedBinary is where the Install screen puts the program.
func installedBinary() string {
	p := filepath.Join(expandPath("~/.local/bin"), "gleann-plugin-sound")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	return p
}

// removeFile deletes path; one that is not there is no error.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// removeModels deletes the downloaded speech models. The directory is shared
// with other gleann plugins, so what is not in the catalog stays.
func removeModels() ([]string, error) {
	n, err := config.RemoveDownloadedModels()
	if err != nil {
		return nil, err
	}
	out := []string{fmt.Sprintf("Removed %d speech model files", n)}
	var left []string
	if ents, err := os.ReadDir(config.ModelsDir()); err == nil {
		for _, e := range ents {
			left = append(left, e.Name())
		}
	}
	if len(left) > 0 {
		out = append(out, "Left in "+config.ModelsDir()+": "+strings.Join(left, ", "))
	}
	return out, nil
}

func (m InstallModel) Init() tea.Cmd {
	return nil
}

func (m InstallModel) Done() bool      { return m.done }
func (m InstallModel) Cancelled() bool { return m.cancelled }

// ── Update ─────────────────────────────────────────────────────

func (m InstallModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "esc", "q":
			m.cancelled = true
			return m, tea.Quit
		case "up", "k":
			m.moveCursor(-1)
		case "down", "j":
			m.moveCursor(1)
		case " ":
			m.options[m.cursor].selected = !m.options[m.cursor].selected
		case "enter":
			m.done = true
			return m, tea.Quit
		}
	}
	return m, nil
}

// moveCursor moves to the next shown option in direction dir and stays where
// it is when there is none.
func (m *InstallModel) moveCursor(dir int) {
	for i := m.cursor + dir; i >= 0 && i < len(m.options); i += dir {
		if !m.options[i].hidden {
			m.cursor = i
			return
		}
	}
}

// chosen are the options to run.
func (m InstallModel) chosen() []installOpt {
	var out []installOpt
	for _, o := range m.options {
		if o.selected && !o.hidden {
			out = append(out, o)
		}
	}
	return out
}

// ── Steps ──────────────────────────────────────────────────────

// runSteps does what was selected and prints the result of each step.
func (m InstallModel) runSteps(out io.Writer) {
	for _, o := range m.chosen() {
		fmt.Fprintf(out, "\n%s\n", o.label)
		lines, err := o.run()
		for _, l := range lines {
			fmt.Fprintln(out, "  ✓ "+l)
		}
		if err != nil {
			fmt.Fprintf(out, "  ✗ %v\n", err)
		}
	}
	if m.uninstall {
		return
	}
	cfg := config.Load()
	if cfg == nil {
		cfg = &config.Config{}
	}
	for _, o := range m.options {
		if o.hidden { // what this build does not offer keeps the value another build wrote
			continue
		}
		switch o.id {
		case "binary":
			if o.selected {
				cfg.InstallPath = installedBinary()
			}
		case "completions":
			cfg.CompletionsInstalled = o.selected
		case "input":
			cfg.InputGroupSetup = o.selected
		case "onnx":
			cfg.ONNXRuntimeSystemWide = o.selected
		case "daemon":
			cfg.DaemonEnabled = o.selected
		}
	}
	if err := config.Save(cfg); err != nil {
		fmt.Fprintf(out, "  ✗ Settings: %v\n", err)
	}
}

// ── Binary install ─────────────────────────────────────────────

func installBinary() error {
	targetDir := expandPath("~/.local/bin")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create target dir: %w", err)
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Errorf("resolve symlinks: %w", err)
	}

	dst := installedBinary()

	// Don't copy onto itself.
	if abs, _ := filepath.Abs(dst); abs == exe {
		return nil
	}

	src, err := os.Open(exe)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("create destination: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, src); err != nil {
		return fmt.Errorf("copy binary: %w", err)
	}
	return nil
}

// ── Shell completions ──────────────────────────────────────────

func installCompletions() []string {
	var installed []string
	home, _ := os.UserHomeDir()

	// Bash
	bashDir := filepath.Join(home, ".local", "share", "bash-completion", "completions")
	if script := completionFor("bash"); script != "" && os.MkdirAll(bashDir, 0o755) == nil {
		path := filepath.Join(bashDir, "gleann-plugin-sound")
		if err := os.WriteFile(path, []byte(script), 0o644); err == nil {
			installed = append(installed, "bash → "+path)
		}
	}

	// Zsh
	zshDir := filepath.Join(home, ".local", "share", "zsh", "site-functions")
	if script := completionFor("zsh"); script != "" && os.MkdirAll(zshDir, 0o755) == nil {
		path := filepath.Join(zshDir, "_gleann-plugin-sound")
		if err := os.WriteFile(path, []byte(script), 0o644); err == nil {
			installed = append(installed, "zsh  → "+path)
		}
	}

	// Fish
	fishDir := filepath.Join(home, ".config", "fish", "completions")
	if script := completionFor("fish"); script != "" && os.MkdirAll(fishDir, 0o755) == nil {
		path := filepath.Join(fishDir, "gleann-plugin-sound.fish")
		if err := os.WriteFile(path, []byte(script), 0o644); err == nil {
			installed = append(installed, "fish → "+path)
		}
	}

	return installed
}

func removeCompletions() []string {
	var removed []string
	home, _ := os.UserHomeDir()

	paths := []struct{ shell, path string }{
		{"bash", filepath.Join(home, ".local", "share", "bash-completion", "completions", "gleann-plugin-sound")},
		{"zsh", filepath.Join(home, ".local", "share", "zsh", "site-functions", "_gleann-plugin-sound")},
		{"fish", filepath.Join(home, ".config", "fish", "completions", "gleann-plugin-sound.fish")},
	}

	for _, p := range paths {
		if err := os.Remove(p.path); err == nil {
			removed = append(removed, fmt.Sprintf("Removed %s completion", p.shell))
		}
	}
	return removed
}

// ── Input group setup ──────────────────────────────────────────

// sudo runs a command as root in this terminal, where it can ask for the
// password.
func sudo(args ...string) error {
	cmd := exec.Command("sudo", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := runForeground(cmd); err != nil {
		return fmt.Errorf("sudo %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func setupInputGroup() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("input group setup is only supported on Linux")
	}

	// Create udev rule.
	rule := `KERNEL=="event*", SUBSYSTEM=="input", MODE="0660", GROUP="input", TAG+="uaccess"`
	cmd := exec.Command("sudo", "tee", "/etc/udev/rules.d/99-gleann-plugin-sound-input.rules")
	cmd.Stdin, cmd.Stderr = strings.NewReader(rule), os.Stderr // sudo asks on the terminal itself
	if err := runForeground(cmd); err != nil {
		return fmt.Errorf("create udev rule: %w", err)
	}

	// Reload udev.
	_ = sudo("udevadm", "control", "--reload-rules")
	_ = sudo("udevadm", "trigger", "--subsystem-match=input")

	// Add user to input group.
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	if user != "" {
		return sudo("usermod", "-aG", "input", user)
	}
	return nil
}

// ── Daemon management ──────────────────────────────────────────

func installDaemon() error {
	cfg := config.Load()
	if cfg == nil {
		return fmt.Errorf("config not found — run setup first")
	}

	// Prefer the binary that is running now: a saved install path goes stale
	// when the project moves, and the service would then fail to start forever.
	binPath := ""
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			binPath = resolved
		}
	}
	if binPath == "" && cfg.InstallPath != "" {
		binPath = cfg.InstallPath
	}
	if binPath == "" {
		return fmt.Errorf("cannot determine the gleann-plugin-sound binary path")
	}
	if _, err := os.Stat(binPath); err != nil {
		return fmt.Errorf("binary %s not found: %w", binPath, err)
	}

	// The dictate command reads from config automatically. No --verbose: it
	// logs the keys held at every hotkey press into the journal.
	args := []string{"dictate"}

	switch runtime.GOOS {
	case "linux":
		return installSystemdService(binPath, args)
	case "darwin":
		return installLaunchdPlist(binPath, args)
	case "windows":
		return installWindowsTask(binPath, args)
	default:
		return fmt.Errorf("daemon not supported on %s", runtime.GOOS)
	}
}

// InstallDaemon installs and starts the dictate daemon (systemd/launchd/schtasks).
func InstallDaemon() error { return installDaemon() }

// RemoveDaemon stops and removes the dictate daemon.
func RemoveDaemon() error { return removeDaemon() }

// DaemonRunning reports whether the dictate daemon is active.
func DaemonRunning() bool { return isDaemonRunning() }

// RestartDaemon restarts a running dictate daemon so it rereads sound.json.
// It does nothing (and returns false) when the daemon is not running.
func RestartDaemon() (bool, error) {
	if !isDaemonRunning() {
		return false, nil
	}
	var err error
	switch runtime.GOOS {
	case "linux":
		err = exec.Command("systemctl", "--user", "restart", "gleann-plugin-sound-dictate.service").Run()
	case "darwin":
		err = exec.Command("launchctl", "kickstart", "-k",
			fmt.Sprintf("gui/%d/com.gleann.sound.dictate", os.Getuid())).Run()
	case "windows":
		_ = exec.Command("schtasks", "/End", "/TN", "gleann-plugin-sound-dictate").Run()
		err = exec.Command("schtasks", "/Run", "/TN", "gleann-plugin-sound-dictate").Run()
	}
	return err == nil, err
}

func removeDaemon() error {
	switch runtime.GOOS {
	case "linux":
		return removeSystemdService()
	case "darwin":
		return removeLaunchdPlist()
	case "windows":
		return removeWindowsTask()
	default:
		return fmt.Errorf("daemon not supported on %s", runtime.GOOS)
	}
}

// isDaemonRunning checks if the dictate daemon is currently active.
func isDaemonRunning() bool {
	switch runtime.GOOS {
	case "linux":
		out, err := exec.Command("systemctl", "--user", "is-active", "gleann-plugin-sound-dictate.service").Output()
		return err == nil && strings.TrimSpace(string(out)) == "active"
	case "darwin":
		err := exec.Command("launchctl", "list", "com.gleann.sound.dictate").Run()
		return err == nil
	case "windows":
		err := exec.Command("schtasks", "/Query", "/TN", "gleann-plugin-sound-dictate").Run()
		return err == nil
	}
	return false
}

// ── Linux: systemd user service ────────────────────────────────

func installSystemdService(binPath string, args []string) error {
	serviceDir := expandPath("~/.config/systemd/user")
	if err := os.MkdirAll(serviceDir, 0o755); err != nil {
		return fmt.Errorf("create systemd dir: %w", err)
	}

	// Units from the project's earlier name run the same daemon (usually from
	// a path that no longer exists); remove them so two never fight over the hotkey.
	for _, legacy := range []string{"gleann-sound-dictate.service"} {
		_ = exec.Command("systemctl", "--user", "disable", "--now", legacy).Run()
		_ = os.Remove(filepath.Join(serviceDir, legacy))
	}

	servicePath := filepath.Join(serviceDir, "gleann-plugin-sound-dictate.service")
	if err := os.WriteFile(servicePath, []byte(dictateUnit(binPath, args)), 0o644); err != nil {
		return fmt.Errorf("write service file: %w", err)
	}

	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	if err := exec.Command("systemctl", "--user", "enable", "gleann-plugin-sound-dictate.service").Run(); err != nil {
		return fmt.Errorf("enable service: %w", err)
	}
	// Stop first so that "start" actually launches the new binary.
	// Without this, "start" is a no-op on an already-active service.
	_ = exec.Command("systemctl", "--user", "stop", "gleann-plugin-sound-dictate.service").Run()
	if err := exec.Command("systemctl", "--user", "start", "gleann-plugin-sound-dictate.service").Run(); err != nil {
		return fmt.Errorf("start service: %w", err)
	}

	return nil
}

// dictateUnit is the text of the user unit that runs binPath with args.
func dictateUnit(binPath string, args []string) string {
	execStart := quoteSystemd(binPath)
	for _, a := range args {
		execStart += " " + quoteSystemd(a)
	}

	// Capture current session environment for X11 display access.
	// Without these, robotgo (which uses X11/XTest) will SIGSEGV.
	var env string
	add := func(name, value string) {
		if value != "" {
			// %% is a literal percent sign in a unit file.
			env += "Environment=" + quoteSystemd(name+"="+strings.ReplaceAll(value, "%", "%%")) + "\n"
		}
	}
	add("DISPLAY", cmp.Or(os.Getenv("DISPLAY"), ":0"))
	add("XAUTHORITY", os.Getenv("XAUTHORITY"))
	add("XDG_RUNTIME_DIR", os.Getenv("XDG_RUNTIME_DIR"))
	add(datadir.Env, configDir())

	return fmt.Sprintf(`[Unit]
Description=gleann-plugin-sound dictation daemon
After=graphical-session.target
PartOf=graphical-session.target
StartLimitIntervalSec=120
StartLimitBurst=5

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=5
%s
[Install]
WantedBy=default.target
`, execStart, env)
}

func removeSystemdService() error {
	_ = exec.Command("systemctl", "--user", "stop", "gleann-plugin-sound-dictate.service").Run()
	_ = exec.Command("systemctl", "--user", "disable", "gleann-plugin-sound-dictate.service").Run()

	servicePath := expandPath("~/.config/systemd/user/gleann-plugin-sound-dictate.service")
	if err := os.Remove(servicePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove service file: %w", err)
	}

	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	return nil
}

// ── macOS: launchd ─────────────────────────────────────────────

func installLaunchdPlist(binPath string, args []string) error {
	agentsDir := expandPath("~/Library/LaunchAgents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents dir: %w", err)
	}

	plistPath := filepath.Join(agentsDir, "com.gleann.sound.dictate.plist")
	if err := os.WriteFile(plistPath, []byte(dictatePlist(binPath, args)), 0o644); err != nil {
		return fmt.Errorf("write plist: %w", err)
	}

	if err := exec.Command("launchctl", "load", plistPath).Run(); err != nil {
		return fmt.Errorf("load plist: %w", err)
	}

	return nil
}

// dictatePlist is the text of the LaunchAgent that runs binPath with args.
func dictatePlist(binPath string, args []string) string {
	var progArgs string
	for _, a := range append([]string{binPath}, args...) {
		progArgs += fmt.Sprintf("\t\t<string>%s</string>\n", xmlEscape(a))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.gleann.sound.dictate</string>
	<key>ProgramArguments</key>
	<array>
%s	</array>
%s	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	<string>/tmp/gleann-plugin-sound-dictate.log</string>
	<key>StandardErrorPath</key>
	<string>/tmp/gleann-plugin-sound-dictate.err</string>
</dict>
</plist>`, progArgs, launchdEnv())
}

func removeLaunchdPlist() error {
	plistPath := expandPath("~/Library/LaunchAgents/com.gleann.sound.dictate.plist")
	_ = exec.Command("launchctl", "unload", plistPath).Run()

	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove plist: %w", err)
	}
	return nil
}

// ── Windows: Task Scheduler ────────────────────────────────────

func installWindowsTask(binPath string, args []string) error {
	fullCmd := binPath
	for _, a := range args {
		fullCmd += " " + a
	}

	cmd := exec.Command("schtasks", "/Create",
		"/TN", "gleann-plugin-sound-dictate",
		"/TR", fullCmd,
		"/SC", "ONLOGON",
		"/RL", "LIMITED",
		"/F")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create scheduled task: %w", err)
	}

	_ = exec.Command("schtasks", "/Run", "/TN", "gleann-plugin-sound-dictate").Run()
	return nil
}

func removeWindowsTask() error {
	_ = exec.Command("schtasks", "/End", "/TN", "gleann-plugin-sound-dictate").Run()
	cmd := exec.Command("schtasks", "/Delete", "/TN", "gleann-plugin-sound-dictate", "/F")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete scheduled task: %w", err)
	}
	return nil
}

// ── Completion scripts ─────────────────────────────────────────

// CompletionScript renders the shell completion script for "bash", "zsh" or
// "fish". The command line sets it to cobra's generator so the scripts always
// match the real command tree.
var CompletionScript func(shell string) (string, error)

// completionFor returns the completion script for shell, or "" when no
// generator is registered or it fails.
func completionFor(shell string) string {
	if CompletionScript == nil {
		return ""
	}
	script, err := CompletionScript(shell)
	if err != nil {
		return ""
	}
	return script
}

// ── Helpers ────────────────────────────────────────────────────

func expandPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

// ── View ───────────────────────────────────────────────────────

func (m InstallModel) View() string {
	title, verb := "Install", "install"
	if m.uninstall {
		title, verb = "Uninstall", "uninstall"
	}
	scr := screen{width: m.width, height: m.height,
		head: TitleStyle.Render(fmt.Sprintf(" gleann-plugin-sound %s ", title)) + "\n\n" +
			fmt.Sprintf("  Select components to %s:\n\n", verb),
		foot: StatusBarStyle.Render("  ↑/↓ navigate • space toggle • enter proceed • esc cancel")}
	for i, opt := range m.options {
		if opt.hidden {
			continue
		}
		check := CheckboxUnchecked.Render("○")
		if opt.selected {
			check = CheckboxChecked.Render("●")
		}
		row := NormalItemStyle.Render(check + " " + opt.label)
		if i == m.cursor {
			scr.active = len(scr.rows)
			row = ActiveItemStyle.Render("▸ " + check + " " + opt.label)
		}
		scr.rows = append(scr.rows, row+"\n"+wrap(DescStyle.PaddingLeft(6), opt.desc, m.width))
	}
	return scr.render()
}

// ── System-wide ONNX Runtime Installation Helpers ──────────────

func installONNXRuntimeSystemWide() error {
	libPath := config.ONNXRuntimePath()
	if libPath == "" {
		return fmt.Errorf("unsupported platform for ONNX Runtime download")
	}

	if _, err := os.Stat(libPath); os.IsNotExist(err) {
		var dlErr error
		libPath, dlErr = config.DownloadONNXRuntime()
		if dlErr != nil {
			return fmt.Errorf("failed to download ONNX Runtime: %w", dlErr)
		}
	}

	switch runtime.GOOS {
	case "linux", "darwin":
		if err := sudo("mkdir", "-p", "/usr/local/lib"); err != nil {
			return err
		}
		if runtime.GOOS == "darwin" {
			return sudo("cp", libPath, "/usr/local/lib/libonnxruntime.dylib")
		}
		if err := sudo("cp", libPath, "/usr/local/lib/libonnxruntime.so"); err != nil {
			return err
		}
		return sudo("ldconfig")

	case "windows":
		targetDir := expandPath("~/.local/bin")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return fmt.Errorf("create target dir: %w", err)
		}
		dstPath := filepath.Join(targetDir, "onnxruntime.dll")
		src, err := os.Open(libPath)
		if err != nil {
			return fmt.Errorf("open source dll: %w", err)
		}
		defer src.Close()
		out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
		if err != nil {
			return fmt.Errorf("create destination dll: %w", err)
		}
		defer out.Close()
		if _, err := io.Copy(out, src); err != nil {
			return fmt.Errorf("copy dll: %w", err)
		}
		return nil

	default:
		return fmt.Errorf("unsupported platform for system-wide library copy")
	}
}

func removeONNXRuntimeSystemWide() error {
	switch runtime.GOOS {
	case "linux":
		if err := sudo("rm", "-f", "/usr/local/lib/libonnxruntime.so"); err != nil {
			return err
		}
		return sudo("ldconfig")
	case "darwin":
		return sudo("rm", "-f", "/usr/local/lib/libonnxruntime.dylib")
	case "windows":
		return removeFile(filepath.Join(expandPath("~/.local/bin"), "onnxruntime.dll"))
	}
	return nil
}
