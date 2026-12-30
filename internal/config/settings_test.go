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
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
)

// A value added to Config must be given a settings field (so the web form and
// the TUI can edit it) or be listed as internal on purpose.
func TestEveryConfigValueIsASettingOrInternal(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		if missing := config.SettingsFor(desktop).Uncovered(); len(missing) > 0 {
			t.Errorf("config keys without a settings field: %v (add a field to Settings or list them in Internal)", missing)
		}
	}
}

// The server build has no microphone, hotkey or keyboard, so it offers no
// setting for them, but keeps the values another build stored.
func TestServerBuildLeavesOutDesktopSettings(t *testing.T) {
	server, desktop := config.SettingsFor(false), config.SettingsFor(true)
	for _, k := range []string{"audio_source", "hotkey", "output_dir", "dictate_speaker_match", "dictate_speaker_threshold"} {
		if _, ok := server.Field(k); ok {
			t.Errorf("the server build offers %s", k)
		}
		if _, ok := desktop.Field(k); !ok {
			t.Errorf("the desktop build lacks %s", k)
		}
	}
	if strings.Contains(server.Note, "dictate") {
		t.Errorf("note: %s", server.Note)
	}
	stored := config.Config{Hotkey: "f9", AudioSource: "both", OutputDir: "/out", DictateSpeakerMatch: true}
	homeWithConfig(t, &stored)
	c, err := server.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Set(c, "language", "tr"); err != nil {
		t.Fatal(err)
	}
	if err := server.Save(c); err != nil {
		t.Fatal(err)
	}
	if c = config.Load(); c.Language != "tr" || c.Hotkey != "f9" || c.AudioSource != "both" || c.OutputDir != "/out" || !c.DictateSpeakerMatch {
		t.Errorf("saving lost a value: %+v", c)
	}
}

func TestLanguageSetting(t *testing.T) {
	r, c := config.Settings(), &config.Config{}
	for in, want := range map[string]string{"TR": "tr", "tr, en,tr": "tr,en", "yue": "yue", "pt_BR": "pt-br", "auto": "", "": "", "tr,auto": ""} {
		if err := r.Set(c, "language", in); err != nil || c.Language != want {
			t.Errorf("language %q: stored %q (%v), want %q", in, c.Language, err, want)
		}
	}
	for _, in := range []string{"turkish", "t", "tr;en", "tr,", "tr-"} {
		if err := r.Set(c, "language", in); err == nil {
			t.Errorf("language %q was accepted as %q", in, c.Language)
		}
	}
	for in, want := range map[string]string{"": "Auto-detect", "ko": "한국어", "fi": "Finnish", "tr,fi": "Türkçe, Finnish", "xx": "xx"} {
		if got := config.LanguageLabel(in); got != want {
			t.Errorf("LanguageLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// One hotkey is the default everywhere, and it is shown as such.
func TestDefaultHotkey(t *testing.T) {
	r, c := config.SettingsFor(true), &config.Config{}
	if err := config.CheckHotkey(config.DefaultHotkey); err != nil {
		t.Error(err)
	}
	if got := r.Display(c, "hotkey"); got != config.DefaultHotkey || !r.IsDefault(c, "hotkey") {
		t.Errorf("without a hotkey the menu shows %q", got)
	}
}

func TestSpeakerThresholdDefaultMatchesLabeler(t *testing.T) {
	if config.DefaultSpeakerThreshold != speaker.DefaultThreshold {
		t.Errorf("config says %v, the labeler uses %v", config.DefaultSpeakerThreshold, speaker.DefaultThreshold)
	}
}

func TestDiarizationDefaultsMatchTheSpeakerPackage(t *testing.T) {
	if config.DefaultSpeakerMergeThreshold != speaker.DefaultMerge || config.DefaultSpeakerMinClusterS != speaker.DefaultMinClusterSec {
		t.Errorf("config says merge %v / min cluster %v, the diarizer uses %v / %v",
			config.DefaultSpeakerMergeThreshold, config.DefaultSpeakerMinClusterS, speaker.DefaultMerge, speaker.DefaultMinClusterSec)
	}
	if config.DefaultSpeakerMethod != core.SpeakerMethodDiarize {
		t.Errorf("default method %q", config.DefaultSpeakerMethod)
	}
}

func TestSpeakerMethodSettings(t *testing.T) {
	r, c := config.Settings(), &config.Config{}
	for _, k := range []string{"speaker_method", "speaker_merge_threshold", "speaker_min_cluster_s"} {
		f, ok := r.Field(k)
		if !ok || f.Group != "Speakers" {
			t.Fatalf("%s: field %+v ok=%v, want one in the Speakers group", k, f, ok)
		}
	}
	if r.Value(c, "speaker_method") != "diarize" || r.Value(c, "speaker_merge_threshold") != 0.65 || r.Value(c, "speaker_min_cluster_s") != 60.0 {
		t.Errorf("defaults: %v %v %v", r.Value(c, "speaker_method"), r.Value(c, "speaker_merge_threshold"), r.Value(c, "speaker_min_cluster_s"))
	}
	// Stepping: the merge threshold moves by 0.05 within 0.50-0.85, the
	// smallest speaker by 10 s within 10-300 s; the default is stored as 0.
	_ = r.Step(c, "speaker_merge_threshold", 1)
	_ = r.Step(c, "speaker_min_cluster_s", -1)
	if c.SpeakerMergeThreshold != 0.7 || c.SpeakerMinClusterS != 50 {
		t.Errorf("after one step: merge %v, min cluster %v", c.SpeakerMergeThreshold, c.SpeakerMinClusterS)
	}
	_ = r.Step(c, "speaker_merge_threshold", -1)
	if c.SpeakerMergeThreshold != 0 {
		t.Errorf("back on the default must store 0, got %v", c.SpeakerMergeThreshold)
	}
	for i := 0; i < 10; i++ {
		_ = r.Step(c, "speaker_merge_threshold", 1)
	}
	if c.SpeakerMergeThreshold != 0.85 {
		t.Errorf("merge threshold must stop at 0.85, got %v", c.SpeakerMergeThreshold)
	}
	if err := r.Set(c, "speaker_merge_threshold", 0.4); err == nil {
		t.Error("0.40 is below the range")
	}
	if err := r.Set(c, "speaker_method", "magic"); err == nil {
		t.Error("an unknown method must be refused")
	}
	// Per-stretch has no diarization knobs.
	if err := r.Set(c, "speaker_method", "per-stretch"); err != nil || c.SpeakerMethod != "per-stretch" {
		t.Fatalf("set per-stretch: %v %q", err, c.SpeakerMethod)
	}
	if r.Visible(c, "speaker_merge_threshold") || r.Visible(c, "speaker_min_cluster_s") {
		t.Error("the diarization knobs must hide under per-stretch")
	}
	_ = r.Set(c, "speaker_method", "diarize")
	if c.SpeakerMethod != "" || !r.Visible(c, "speaker_merge_threshold") {
		t.Errorf("diarize is the default: stored %q", c.SpeakerMethod)
	}
}

func TestDictateThresholdStepsThroughTheRegistry(t *testing.T) {
	r, c := config.SettingsFor(true), &config.Config{}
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
	small, qwen, old := filepath.Join(dir, "whisper-small-Q8_0.gguf"), filepath.Join(dir, "qwen.gguf"), filepath.Join(dir, "ggml-small.bin")
	for _, p := range []string{small, qwen, old} {
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	c := &config.Config{DefaultModel: small, Models: []config.ModelEntry{
		{Name: "small", Path: old, Size: "466 MB"}, // of an engine that no longer exists: not offered
		{Name: "whisper-small-q8-gguf", Path: small, Size: "270 MB"},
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
	if r.Visible(&config.Config{Backend: "tc"}, "remote_url") || !r.Visible(c, "remote_url") {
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

func TestSpeakerMethodFromSoundJSONIsCaseInsensitive(t *testing.T) {
	homeWithConfig(t, &config.Config{})
	_ = os.WriteFile(config.ConfigPath(), []byte(`{"speaker_method":" Per-Stretch "}`), 0o600)
	c := config.Load()
	if c.FileSpeakerMethod() != "per-stretch" || config.Settings().Visible(c, "speaker_merge_threshold") {
		t.Errorf("method %q, merge visible %v", c.FileSpeakerMethod(), config.Settings().Visible(c, "speaker_merge_threshold"))
	}
}
