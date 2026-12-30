package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func shownOptions(m InstallModel) map[string]installOpt {
	out := map[string]installOpt{}
	for _, o := range m.options {
		if !o.hidden {
			out[o.id] = o
		}
	}
	return out
}

// The models directory is shared with the docs plugin and holds files of the
// user: only what this plugin's catalog put there goes.
func TestRemoveModelsLeavesOtherPluginsAlone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GLEANN_CONFIG_DIR", "")
	put := func(name string) string {
		p := config.ModelPath(name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var ours []string
	for _, id := range []string{config.WhisperFallbackName, "silero-vad-gguf", config.RecommendedRefineModel, "tinyasr-tr-az"} {
		ours = append(ours, put(config.FindModel(id).FileName))
	}
	ours = append(ours, put("tinyasr/shared.bin"))
	others := []string{put("docparser/ppocrv5_mobile_det.onnx"), put("granite-docling/tokenizer.bin"), put("indra/rec.onnx"), put("my-own.gguf")}
	if err := config.Save(&config.Config{Completed: true, Language: "tr", Models: []config.ModelEntry{
		{Name: config.WhisperFallbackName, Path: ours[0]}, {Name: "mine", Path: others[3]}}}); err != nil {
		t.Fatal(err)
	}

	out, err := removeModels()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ours {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range others {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("a file of someone else is gone: %v", err)
		}
	}
	if text := strings.Join(out, "\n"); !strings.Contains(text, "5 speech model files") || !strings.Contains(text, "docparser, granite-docling, indra, my-own.gguf") {
		t.Errorf("result: %s", text)
	}
	if c := config.Load(); c.Language != "tr" || len(c.Models) != 1 || c.Models[0].Name != "mine" {
		t.Errorf("settings after the removal: %+v", c)
	}
}

func TestInstallScreensOfferWhatTheBuildCanUse(t *testing.T) {
	prev := onnxBuild
	t.Cleanup(func() { onnxBuild = prev })
	for _, desktop := range []bool{false, true} {
		for _, onnx := range []bool{false, true} {
			build(t, desktop)
			onnxBuild = onnx
			in, un := shownOptions(NewInstallModel()), shownOptions(NewUninstallModel())
			for _, o := range []map[string]installOpt{in, un} {
				if _, ok := o["onnx"]; ok != onnx {
					t.Errorf("desktop %v onnx %v: ONNX Runtime row shown: %v", desktop, onnx, ok)
				}
				if _, ok := o["daemon"]; ok != desktop {
					t.Errorf("desktop %v: dictate daemon row shown: %v", desktop, ok)
				}
				if _, ok := o["register"]; !ok {
					t.Error("no row for plugins.json")
				}
			}
			if _, ok := un["serve"]; !ok {
				t.Error("uninstall does not offer the background server")
			}
			if un["config"].selected || un["models"].selected {
				t.Error("settings or models are preselected for removal")
			}
		}
	}
}

// The screen only collects the choice; the steps run after it has closed.
func TestInstallStepsRunAfterTheScreen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GLEANN_CONFIG_DIR", "")
	if err := config.Save(&config.Config{Completed: true, InputGroupSetup: true, InstallPath: "/old"}); err != nil {
		t.Fatal(err)
	}
	var ran []string
	step := func(id string, err error) func() ([]string, error) {
		return func() ([]string, error) { ran = append(ran, id); return []string{id + " done"}, err }
	}
	m := InstallModel{options: []installOpt{
		{id: "binary", selected: true, run: step("binary", nil)},
		{id: "completions", run: step("completions", nil)},
		{id: "input", selected: true, hidden: true, run: step("input", nil)},
		{id: "register", selected: true, run: step("register", errors.New("no registry"))},
	}}
	next, cmd := m.Update(keyEnter)
	m = next.(InstallModel)
	if len(ran) != 0 || !m.Done() || cmd == nil {
		t.Fatalf("enter ran %v (done %v)", ran, m.Done())
	}
	var out strings.Builder
	m.runSteps(&out)
	if fmt.Sprint(ran) != "[binary register]" || !strings.Contains(out.String(), "✓ binary done") || !strings.Contains(out.String(), "✗ no registry") {
		t.Errorf("ran %v:\n%s", ran, out.String())
	}
	if c := config.Load(); !c.InputGroupSetup || c.CompletionsInstalled || c.InstallPath != installedBinary() {
		t.Errorf("settings: %+v", c)
	}
}

func TestDictateServiceKeepsTheConfigDirectory(t *testing.T) {
	t.Setenv("XAUTHORITY", "/run/user/1000/x auth")
	t.Setenv("GLEANN_CONFIG_DIR", "")
	unit := dictateUnit("/opt/my apps/sound", []string{"dictate"})
	if !strings.Contains(unit, "\nExecStart=\"/opt/my apps/sound\" dictate\n") || !strings.Contains(unit, "\nEnvironment=\"XAUTHORITY=/run/user/1000/x auth\"\n") ||
		strings.Contains(unit, "GLEANN_CONFIG_DIR") {
		t.Errorf("unit:\n%s", unit)
	}
	if p := dictatePlist("/opt/a&b", []string{"dictate"}); !strings.Contains(p, "<string>/opt/a&amp;b</string>") || strings.Contains(p, "EnvironmentVariables") {
		t.Errorf("plist:\n%s", p)
	}
	t.Setenv("GLEANN_CONFIG_DIR", "/data/gleann")
	if u := dictateUnit("/opt/sound", nil); !strings.Contains(u, "\nEnvironment=GLEANN_CONFIG_DIR=/data/gleann\n") {
		t.Errorf("unit without the config directory:\n%s", u)
	}
	if p := dictatePlist("/opt/sound", nil); !strings.Contains(p, "<key>GLEANN_CONFIG_DIR</key>\n\t\t<string>/data/gleann</string>") {
		t.Errorf("plist without the config directory:\n%s", p)
	}
}

func TestConfirmDefaultsToNo(t *testing.T) {
	for in, want := range map[string]bool{"": false, "\n": false, "n\n": false, "ok\n": false, "y\n": true, "YES\n": true} {
		if confirm(strings.NewReader(in), "?") != want {
			t.Errorf("confirm(%q) = %v", in, !want)
		}
	}
}
