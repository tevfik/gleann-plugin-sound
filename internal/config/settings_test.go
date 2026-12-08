package config_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
)

// A value added to Config must be given a settings field (so the web form and
// the TUI can edit it) or be listed as internal on purpose.
func TestEveryConfigValueIsASettingOrInternal(t *testing.T) {
	if missing := config.Settings().Uncovered(); len(missing) > 0 {
		t.Errorf("config keys without a settings field: %v (add a field to Settings or list them in Internal)", missing)
	}
}

func TestSpeakerThresholdDefaultMatchesLabeler(t *testing.T) {
	if config.DefaultSpeakerThreshold != speaker.DefaultThreshold {
		t.Errorf("config says %v, the labeler uses %v", config.DefaultSpeakerThreshold, speaker.DefaultThreshold)
	}
}

func TestDictateThresholdStepsThroughTheRegistry(t *testing.T) {
	r, c := config.Settings(), &config.Config{}
	if r.Visible(c, "dictate_speaker_threshold") {
		t.Error("threshold shown while only-my-voice is off")
	}
	_ = r.Step(c, "dictate_speaker_match", 1)
	if !c.DictateSpeakerMatch || !r.Visible(c, "dictate_speaker_threshold") {
		t.Fatal("toggle")
	}
	_ = r.Step(c, "dictate_speaker_threshold", 1)
	if c.DictateThreshold() != 0.5 {
		t.Errorf("step up: %v", c.DictateThreshold())
	}
	_ = r.Step(c, "dictate_speaker_threshold", -1)
	if c.DictateSpeakerThreshold != 0 {
		t.Errorf("back on the default must store 0, got %v", c.DictateSpeakerThreshold)
	}
}

func TestModelFieldsOfferDownloadedModels(t *testing.T) {
	dir := t.TempDir()
	small, qwen := filepath.Join(dir, "ggml-small.bin"), filepath.Join(dir, "qwen.gguf")
	for _, p := range []string{small, qwen} {
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	c := &config.Config{DefaultModel: small, Models: []config.ModelEntry{
		{Name: "small", Path: small, Size: "466 MB"},
		{Name: config.RecommendedRefineModel, Path: qwen, Size: "2.2 GB"},
	}}
	form := config.Settings().Describe(c)
	opts := map[string][]string{}
	for _, f := range form.Fields {
		for _, o := range f.Options {
			opts[f.Key] = append(opts[f.Key], o.Value)
		}
	}
	if !reflect.DeepEqual(opts["default_model"], []string{small}) {
		t.Errorf("model choices: %v", opts["default_model"])
	}
	if !reflect.DeepEqual(opts["refine_model"], []string{"", qwen}) {
		t.Errorf("refine choices: %v", opts["refine_model"])
	}
	r := config.Settings()
	if err := r.Step(c, "refine_model", 1); err != nil || c.RefineModel != qwen {
		t.Errorf("→ on refine model: %v %q", err, c.RefineModel)
	}
	if err := r.Set(c, "default_model", "/no/such/model"); err == nil {
		t.Error("a custom model path that does not exist was accepted")
	}
}

func TestRemoteAPIKeyNeverLeavesTheSettingsForm(t *testing.T) {
	c := &config.Config{Backend: "openai", RemoteURL: "http://h:8000", RemoteModel: "m", RemoteAPIKey: "sekret-key"}
	r := config.Settings()
	body, _ := json.Marshal(r.Describe(c))
	if strings.Contains(string(body), "sekret-key") {
		t.Errorf("form shows the key: %s", body)
	}
	if got := r.Display(c, "remote_api_key"); strings.Contains(got, "sekret") {
		t.Errorf("display shows the key: %q", got)
	}
	// The web handler (GET) must not carry it either.
	rec := httptest.NewRecorder()
	r.Handler(func(*http.Request) bool { return true }).ServeHTTP(rec, httptest.NewRequest("GET", "/settings", nil))
	if strings.Contains(rec.Body.String(), "sekret-key") {
		t.Errorf("GET /settings shows the key: %s", rec.Body)
	}
	if r.Visible(&config.Config{Backend: "whisper"}, "remote_url") || !r.Visible(c, "remote_url") {
		t.Error("remote fields must show only for the openai backend")
	}
	if err := r.Set(c, "remote_url", "http://user:pw@h"); err == nil {
		t.Error("URL with credentials accepted")
	}
	if err := r.Set(c, "remote_url", "localhost:8000"); err == nil {
		t.Error("URL without scheme accepted")
	}
}

func TestSaveWritesPrivateFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	if err := config.Save(&config.Config{RemoteAPIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(config.ConfigPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
}

func homeWithConfig(t *testing.T, c *config.Config) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	if err := config.Save(c); err != nil {
		t.Fatal(err)
	}
}

func TestChangingTheServerDropsTheStoredKey(t *testing.T) {
	cases := []struct {
		name, url, key string
		keep           bool
	}{
		{"other host", "http://evil.example:9", "old", false},
		{"other port", "http://h:8001", "old", false},
		{"other scheme", "https://h:8000", "old", false},
		{"cosmetic: case, slash", "HTTP://H:8000/", "old", true},
		{"cosmetic: /v1", "http://h:8000/v1", "old", true},
		{"cosmetic: full endpoint", "http://h:8000/v1/audio/transcriptions", "old", true},
		{"new key given with new url", "http://other:1", "new", true},
	}
	for _, c := range cases {
		homeWithConfig(t, &config.Config{RemoteURL: "http://h:8000", RemoteModel: "m", RemoteAPIKey: "old"})
		cfg := config.Load()
		cfg.RemoteURL, cfg.RemoteAPIKey = c.url, c.key
		if err := config.Save(cfg); err != nil {
			t.Fatal(err)
		}
		if got := config.Load().RemoteAPIKey != ""; got != c.keep {
			t.Errorf("%s: key kept = %v, want %v", c.name, got, c.keep)
		}
	}
	// A key stored before any URL belongs to no server yet.
	homeWithConfig(t, &config.Config{RemoteAPIKey: "k"})
	cfg := config.Load()
	cfg.RemoteURL = "http://h:8000"
	_ = config.Save(cfg)
	if config.Load().RemoteAPIKey != "k" {
		t.Error("key dropped when the URL was first set")
	}
}

func TestSaveTightensAnExistingWorldReadableFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	homeWithConfig(t, &config.Config{})
	if err := os.Chmod(config.ConfigPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(&config.Config{RemoteAPIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(config.ConfigPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(config.ConfigPath()), "sound.json.tmp-*")); len(m) != 0 {
		t.Errorf("temp files left: %v", m)
	}
}

func TestLoadTightensAHandEditedFileHoldingAKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	homeWithConfig(t, &config.Config{})
	_ = os.WriteFile(config.ConfigPath(), []byte(`{"remote_api_key":"k"}`), 0o644)
	_ = os.Chmod(config.ConfigPath(), 0o644)
	config.Load()
	if fi, _ := os.Stat(config.ConfigPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestSpeakerScoreIsASpeakersSetting(t *testing.T) {
	r, c := config.Settings(), &config.Config{}
	var group string
	for i, f := range r.Fields {
		if f.Key == "speaker_score" {
			group = f.Group
			if r.Fields[i-1].Key != "speaker_threshold" {
				t.Errorf("speaker_score sits after %q, want speaker_threshold", r.Fields[i-1].Key)
			}
		}
	}
	if group != "Speakers" {
		t.Fatalf("speaker_score group = %q", group)
	}
	if r.Value(c, "speaker_score") != false {
		t.Errorf("default must be off, got %v", r.Value(c, "speaker_score"))
	}
	_ = r.Step(c, "speaker_score", 1)
	if !c.SpeakerScore {
		t.Error("toggle did not set SpeakerScore")
	}
	_ = r.Step(c, "speaker_score", 1)
	if c.SpeakerScore {
		t.Error("second toggle did not clear it")
	}
}
