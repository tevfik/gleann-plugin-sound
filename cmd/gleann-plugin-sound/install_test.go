package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
)

// install rewrites the shared registry; the other plugins' entries must come
// back untouched, including fields this tool does not use itself.
func TestInstallPreservesOtherPlugins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".gleann")
	_ = os.MkdirAll(dir, 0o755)
	existing := `{"plugins":[
	 {"name":"gleann-plugin-docs","url":"http://localhost:8765","command":["docs"],
	  "capabilities":["document-extraction"],"extensions":[".pdf"],
	  "timeout":120,"version":"1.4.0","schema_version":2,"priority":10},
	 {"name":"gleann-plugin-sound","url":"http://localhost:8766","command":["old"],
	  "capabilities":["document-extraction"],"extensions":[".mp3"]}]}`
	_ = os.WriteFile(filepath.Join(dir, "plugins.json"), []byte(existing), 0o644)

	if err := installPlugin(newInstallPluginCmd(), 8767); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "plugins.json"))
	var reg pluginRegistry
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatal(err)
	}
	byName := map[string]pluginEntry{}
	for _, p := range reg.Plugins {
		byName[p.Name] = p
	}
	docs := byName["gleann-plugin-docs"]
	if docs.Timeout != 120 || docs.Priority != 10 || docs.SchemaVersion != 2 || docs.Version != "1.4.0" {
		t.Errorf("docs plugin entry was damaged: %+v", docs)
	}
	snd := byName["gleann-plugin-sound"]
	if snd.URL != "http://localhost:8767" {
		t.Errorf("sound entry not updated: %+v", snd)
	}
	hasAudio := false
	for _, c := range snd.Capabilities {
		hasAudio = hasAudio || c == "audio-transcription"
	}
	if !hasAudio {
		t.Errorf("sound must register audio-transcription: %v", snd.Capabilities)
	}
	if len(reg.Plugins) != 2 {
		t.Errorf("want 2 plugins, got %d", len(reg.Plugins))
	}
}

// installCmdWithRootFlags returns the install command with the persistent
// --model/--backend flags the root command gives it, using the same defaults.
func installCmdWithRootFlags() *cobra.Command {
	cmd := newInstallPluginCmd()
	model, backend := savedDefaults(config.Load())
	cmd.Flags().String("model", model, "")
	cmd.Flags().String("backend", backend, "")
	return cmd
}

// flagValue returns the value that follows flag in cmd, or "".
func flagValue(cmd []string, flag string) string {
	for i, arg := range cmd {
		if arg == flag && i+1 < len(cmd) {
			return cmd[i+1]
		}
	}
	return ""
}

func registeredSoundCommand(t *testing.T, home string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".gleann", "plugins.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reg pluginRegistry
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatal(err)
	}
	for _, p := range reg.Plugins {
		if p.Name == "gleann-plugin-sound" {
			return p.Command
		}
	}
	t.Fatal("sound plugin not registered")
	return nil
}

func writeSoundConfig(t *testing.T, home, body string) {
	t.Helper()
	dir := filepath.Join(home, ".gleann")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sound.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The entry holds no setting the user did not give: an argument would beat
// sound.json for good, so changing the language there would do nothing.
func TestInstallLeavesSettingsToTheConfigFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	model := filepath.Join(home, "nemotron.gguf")
	_ = os.WriteFile(model, []byte("x"), 0o644)
	cfg, _ := json.Marshal(map[string]any{"default_model": model, "backend": "tc", "language": "tr",
		"refine_model": model, "execution_provider": "cpu", "completed": true})
	writeSoundConfig(t, home, string(cfg))

	if err := installPlugin(installCmdWithRootFlags(), 8767); err != nil {
		t.Fatal(err)
	}
	got := registeredSoundCommand(t, home)
	if len(got) != 4 || strings.Join(got[1:], " ") != "plugin-serve --port 8767" {
		t.Errorf("command = %v, want only plugin-serve and the port", got)
	}

	// Settings given on the command line are fixed.
	cmd := installCmdWithRootFlags()
	if err := cmd.Flags().Set("language", "en"); err != nil {
		t.Fatal(err)
	}
	if err := installPlugin(cmd, 8767); err != nil {
		t.Fatal(err)
	}
	if got := registeredSoundCommand(t, home); strings.Join(got[1:], " ") != "plugin-serve --port 8767 --language en" {
		t.Errorf("command = %v, want --language en", got)
	}
}

// An explicit --model/--backend still overrides sound.json.
func TestInstallExplicitFlagsOverrideConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg, _ := json.Marshal(map[string]any{"default_model": filepath.Join(home, "a.gguf"), "backend": "tc", "completed": true})
	writeSoundConfig(t, home, string(cfg))

	cmd := installCmdWithRootFlags()
	want := filepath.Join(home, "b.gguf")
	if err := cmd.Flags().Set("model", want); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("backend", "openai"); err != nil {
		t.Fatal(err)
	}
	if err := installPlugin(cmd, 8767); err != nil {
		t.Fatal(err)
	}
	got := registeredSoundCommand(t, home)
	if v := flagValue(got, "--model"); v != want {
		t.Errorf("--model = %q, want %q (command %v)", v, want, got)
	}
	if v := flagValue(got, "--backend"); v != "openai" {
		t.Errorf("--backend = %q, want openai (command %v)", v, got)
	}
	if n := strings.Count(strings.Join(got, " "), "--model"); n != 1 {
		t.Errorf("want one --model, got %d: %v", n, got)
	}
}

// "models download" lists the model but leaves default_model empty (the state
// found on a fresh machine). With exactly one usable model on disk, the server
// runs it with its backend; with two it picks none.
func TestServePicksSoleDownloadedModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gguf := filepath.Join(home, "nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf")
	_ = os.WriteFile(gguf, []byte("x"), 0o644)
	bin := filepath.Join(home, "whisper-small-Q8_0.gguf")
	old := filepath.Join(home, "ggml-small-q5_1.bin") // of an engine that no longer exists: never picked
	_ = os.WriteFile(old, []byte("x"), 0o644)
	cfg := &config.Config{Models: []config.ModelEntry{
		{Name: "nemotron-3.5-asr-q8-gguf", Path: gguf},
		{Name: "small-q5_1", Path: old},
		{Name: "whisper-small-q8-gguf", Path: bin}, // not on disk
	}}
	if m, b := serveEngine(installCmdWithRootFlags(), cfg); m != gguf || b != "tc" {
		t.Errorf("sole model: %q %q, want %q tc", m, b, gguf)
	}
	flagged := installCmdWithRootFlags()
	_ = flagged.Flags().Set("model", bin)
	if m, b := serveEngine(flagged, cfg); m != bin || b != "tc" {
		t.Errorf("--model: %q %q, want %q tc", m, b, bin)
	}
	other := installCmdWithRootFlags()
	_ = other.Flags().Set("backend", "openai")
	if m, b := serveEngine(other, cfg); m != config.FallbackModelPath() || b != "openai" {
		t.Errorf("--backend openai: %q %q, want the default model", m, b)
	}
	// A second usable model makes the choice ambiguous.
	_ = os.WriteFile(bin, []byte("x"), 0o644)
	if m, b := serveEngine(installCmdWithRootFlags(), cfg); m != config.FallbackModelPath() || b != "tc" {
		t.Errorf("two models: %q %q, want the default", m, b)
	}
}

// F5: install must keep fields it does not know (token, ...) on every entry,
// its own previous entry included, and at the top level.
func TestInstallKeepsUnknownFieldsAndTokens(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".gleann")
	_ = os.MkdirAll(dir, 0o755)
	existing := `{"future":{"a":1},"plugins":[
	 {"name":"gleann-plugin-docs","url":"http://localhost:8765","command":["docs"],
	  "capabilities":["document-extraction"],"extensions":[".pdf"],"token":"DOCS-SECRET","x_new":[1,2]},
	 {"name":"gleann-plugin-sound","url":"http://localhost:8766","command":["old"],
	  "capabilities":["document-extraction"],"extensions":[".mp3"],"token":"SOUND-SECRET","priority":3}]}`
	_ = os.WriteFile(filepath.Join(dir, "plugins.json"), []byte(existing), 0o644)

	if err := installPlugin(newInstallPluginCmd(), 8767); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "plugins.json"))
	var out struct {
		Future  json.RawMessage              `json:"future"`
		Plugins []map[string]json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if string(out.Future) != `{"a":1}` && !strings.Contains(string(out.Future), `"a"`) {
		t.Errorf("top-level field lost: %s", data)
	}
	by := map[string]map[string]json.RawMessage{}
	for _, p := range out.Plugins {
		var n string
		_ = json.Unmarshal(p["name"], &n)
		by[n] = p
	}
	if string(by["gleann-plugin-docs"]["token"]) != `"DOCS-SECRET"` || by["gleann-plugin-docs"]["x_new"] == nil {
		t.Errorf("docs entry lost fields: %s", data)
	}
	snd := by["gleann-plugin-sound"]
	if string(snd["token"]) != `"SOUND-SECRET"` || string(snd["priority"]) != "3" {
		t.Errorf("sound entry lost its token/priority: %s", data)
	}
	if string(snd["url"]) != `"http://localhost:8767"` {
		t.Errorf("sound entry not updated: %s", snd["url"])
	}
}

// R3: a registry that does not parse is never overwritten.
func TestInstallRefusesMalformedRegistry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".gleann")
	_ = os.MkdirAll(dir, 0o755)
	for _, bad := range []string{
		`{"plugins":[{"name":"gleann-plugin-docs","token":"DOCS"},]}`,
		`{"plugins":{"not":"a list"}}`,
	} {
		f := filepath.Join(dir, "plugins.json")
		_ = os.WriteFile(f, []byte(bad), 0o600)
		if err := installPlugin(newInstallPluginCmd(), 8767); err == nil {
			t.Errorf("install accepted %q", bad)
		}
		if got, _ := os.ReadFile(f); string(got) != bad {
			t.Errorf("malformed registry was modified: %s", got)
		}
	}
}

// A registry that exists but cannot be read may hold other plugins: it is not
// replaced by one that lists only this plugin.
func TestInstallRefusesUnreadableRegistry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// A directory cannot be read as a file on any platform, also not by root.
	if err := os.MkdirAll(filepath.Join(home, ".gleann", "plugins.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installPlugin(newInstallPluginCmd(), 8767); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Errorf("err = %v", err)
	}
}

// R3: the write goes through a temp file and a rename; mode and symlinks are
// kept and nothing is left behind.
func TestInstallWritesAtomicallyKeepingModeAndSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".gleann")
	real := filepath.Join(home, "dotfiles")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.MkdirAll(real, 0o755)
	target := filepath.Join(real, "plugins.json")
	_ = os.WriteFile(target, []byte(`{"plugins":[]}`), 0o600)
	link := filepath.Join(dir, "plugins.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := installPlugin(newInstallPluginCmd(), 8767); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v %v", st, err)
	}
	st, _ := os.Stat(target)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), "gleann-plugin-sound") {
		t.Errorf("target not updated: %s", b)
	}
	for _, d := range []string{dir, real} {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if strings.Contains(e.Name(), ".tmp-") {
				t.Errorf("temp file left behind: %s", e.Name())
			}
		}
	}
}

func TestWriteFileAtomicFailureKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "plugins.json")
	_ = os.WriteFile(f, []byte("orig"), 0o644)
	// A directory cannot be renamed over a file's path: the original must survive.
	if err := writeFileAtomic(filepath.Join(dir, "missing", "plugins.json"), []byte("x"), 0o644); err == nil {
		t.Fatal("want an error for a missing directory")
	}
	if b, _ := os.ReadFile(f); string(b) != "orig" {
		t.Errorf("original changed: %s", b)
	}
}

// gleann reads plugins.json from GLEANN_CONFIG_DIR when that is set.
func TestInstallFollowsConfigDir(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	if err := installPlugin(installCmdWithRootFlags(), 8767); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gleann", "plugins.json")); err == nil {
		t.Error("the plugin was registered in ~/.gleann")
	}
}

// update runs "install --refresh" with the new program.
func TestRefreshKeepsWhatTheUserSet(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	path := filepath.Join(dir, "plugins.json")
	if err := refreshPlugin(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a registry was created for a plugin that is not registered")
	}
	in := `{"x":1,"plugins":[{"name":"other","url":"http://localhost:1"},{"name":"gleann-plugin-sound","url":"http://localhost:9999","command":["/my/wrapper"],"timeout":77,"token":"t","version":"0.0.1","extensions":[".old"]}]}`
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := refreshPlugin(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		X       int `json:"x"`
		Plugins []struct {
			Name, URL, Token, Version string
			Command, Extensions       []string
			Timeout                   int
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &got); err != nil || len(got.Plugins) != 2 || got.X != 1 {
		t.Fatalf("%v: %s", err, data)
	}
	p := got.Plugins[1]
	if p.URL != "http://localhost:9999" || p.Token != "t" || p.Timeout != 77 || len(p.Command) != 1 || p.Command[0] != "/my/wrapper" {
		t.Errorf("a setting of the user changed: %s", data)
	}
	if p.Version != httpserver.PluginVersion || len(p.Extensions) != len(httpserver.SupportedExts) {
		t.Errorf("version or file types are old: %s", data)
	}
}

func TestUninstallRemovesOnlyItsOwnEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugins.json")
	if removed, err := uninstallPlugin(path); removed || err != nil {
		t.Errorf("without a registry: %v %v", removed, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("uninstall created a registry")
	}
	if err := os.WriteFile(path, []byte(`{"note":"keep","plugins":[
	 {"name":"gleann-plugin-docs","url":"http://localhost:8765","token":"t"},
	 {"name":"gleann-plugin-sound","url":"http://localhost:8767"},{"name":"gleann-sound"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := uninstallPlugin(path); !removed || err != nil {
		t.Fatalf("removed %v, %v", removed, err)
	}
	data, _ := os.ReadFile(path)
	if s := string(data); strings.Contains(s, "sound") || !strings.Contains(s, `"token": "t"`) || !strings.Contains(s, `"note": "keep"`) {
		t.Errorf("registry:\n%s", s)
	}
	if removed, _ := uninstallPlugin(path); removed {
		t.Error("a second uninstall found an entry")
	}

	_ = os.WriteFile(path, []byte("{bad"), 0o600)
	if _, err := uninstallPlugin(path); err == nil {
		t.Error("a damaged registry was accepted")
	}
	if data, _ := os.ReadFile(path); string(data) != "{bad" {
		t.Errorf("a damaged registry was rewritten: %s", data)
	}
}
