package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseIdleExitFloor(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want time.Duration
		bad  bool
	}{
		{"", 0, false},
		{"0", 0, false},
		{"0s", 0, false},
		{"10m", 10 * time.Minute, false},
		{"1m", time.Minute, false},
		{"90s", 90 * time.Second, false},
		{"59s", 0, true}, // below the floor: refused, like any invalid value
		{"1ms", 0, true},
		{"-1m", 0, true},
		{"ten", 0, true},
	} {
		got, err := ParseIdleExit(tc.in)
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("ParseIdleExit(%q) = %v, %v; want %v, error %v", tc.in, got, err, tc.want, tc.bad)
		}
	}
}

// A numeric refine_idle_exit is seconds, and a mistyped value does not take
// the rest of sound.json down with it.
func TestRefineIdleExitAcceptsSeconds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		json string
		want string
		ok   bool
	}{
		{`"refine_idle_exit": 600`, "600s", true},
		{`"refine_idle_exit": 90.5`, "90.5s", true},
		{`"refine_idle_exit": "10m"`, "10m", true},
		{`"refine_idle_exit": 0`, "0s", true},
		{`"refine_idle_exit": null`, "", true},
		{`"refine_idle_exit": true`, "", false},
	} {
		body := `{"language":"tr","refine_model":"/m.gguf",` + tc.json + `}`
		if err := os.WriteFile(ConfigPath(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := loadFile()
		if !tc.ok {
			if cfg != nil {
				t.Errorf("%s: loaded, want an error", tc.json)
			}
			continue
		}
		if cfg == nil {
			t.Errorf("%s: sound.json was dropped", tc.json)
			continue
		}
		if cfg.RefineIdleExit != tc.want || cfg.Language != "tr" || cfg.RefineModel != "/m.gguf" {
			t.Errorf("%s: idle=%q language=%q model=%q; want %q and the other settings kept", tc.json, cfg.RefineIdleExit, cfg.Language, cfg.RefineModel, tc.want)
		}
		if _, err := ParseIdleExit(cfg.RefineIdleExit); tc.json == `"refine_idle_exit": 600` && err != nil {
			t.Errorf("600 seconds does not parse: %v", err)
		}
	}
}
