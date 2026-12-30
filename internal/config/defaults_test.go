package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func emptyHome(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		t.Setenv(k, "")
	}
	return d
}

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultModelsFollowTheLanguages(t *testing.T) {
	for langs, want := range map[string]string{
		"":      "tinyasr-en-ru-uk",
		"en":    "tinyasr-en-ru-uk",
		"tr":    "tinyasr-tr-az,tinyasr-en-ru-uk",
		"ru,uk": "tinyasr-en-ru-uk",
		"cy":    WhisperFallbackName, // no pack for Welsh
		"tr,cy": WhisperFallbackName, // one model for all of them
	} {
		var got []string
		for _, m := range DefaultModels(langs) {
			got = append(got, m.Name)
		}
		if s := strings.Join(got, ","); s != want+",silero-vad,silero-vad-gguf" {
			t.Errorf("%q: %s, want %s and the VAD models", langs, s, want)
		}
	}
}

func TestSpokenLanguages(t *testing.T) {
	d := emptyHome(t)
	check := func(want string) {
		t.Helper()
		if got := SpokenLanguages(); got != want {
			t.Errorf("SpokenLanguages = %q, want %q", got, want)
		}
	}
	check("")
	t.Setenv("LANG", "de_DE.UTF-8")
	check("de")
	putFile(t, filepath.Join(d, ".gleann", "config.json"), `{"audio_language":"tr"}`)
	check("tr")
	putFile(t, filepath.Join(d, ".gleann", "sound.json"), `{"language":"fr,en"}`)
	check("fr,en")
}

// An installation that has only Whisper base goes on using it; the packs are
// used as soon as one is there.
func TestFallbackModelPath(t *testing.T) {
	emptyHome(t)
	if got := FallbackModelPath(); got != TinyASRPath() {
		t.Errorf("nothing installed: %s, want the TinyASR packs", got)
	}
	whisper := ModelPath(FindModel(WhisperFallbackName).FileName)
	putFile(t, whisper, "x")
	if got := FallbackModelPath(); got != whisper {
		t.Errorf("Whisper base installed: %s, want it", got)
	}
	pack, _ := TinyASRPackFor("tr")
	putFile(t, ModelPath(pack.FileName), "x")
	if got := FallbackModelPath(); got != whisper {
		t.Errorf("a pack without the files it needs: %s, want Whisper base", got)
	}
	for _, f := range tinyASRSupport {
		putFile(t, ModelPath(TinyASRName+"/"+f.file), "x")
	}
	if got := FallbackModelPath(); got != TinyASRPath() {
		t.Errorf("a pack installed: %s, want the packs", got)
	}
}
