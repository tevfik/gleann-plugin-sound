package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeModel(t *testing.T, file string) {
	t.Helper()
	p := ModelPath(file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTinyASRPackFor(t *testing.T) {
	for lang, want := range map[string]string{"tr": "tinyasr-tr-az", "TR-tr": "tinyasr-tr-az", "en": "tinyasr-en-ru-uk", "fa": "tinyasr-fa",
		"bn": "tinyasr-bn", "km": "tinyasr-en-km", "es": "tinyasr-en-es-it-pt", "xx": "", "": ""} {
		m, ok := TinyASRPackFor(lang)
		if m.Name != want || ok != (want != "") {
			t.Errorf("%q: %q, %v; want %q", lang, m.Name, ok, want)
		}
	}
	for _, m := range AvailableTinyASRModels() {
		if strings.Contains(m.DisplayName, "] ,") || strings.Contains(m.DisplayName, ", ,") || strings.Contains(m.DisplayName, ",  —") {
			t.Errorf("%s: a language without a name: %q", m.Name, m.DisplayName)
		}
	}
}

// All installed packs are one model in the settings: its directory.
func TestTinyASRPacksAreOneModel(t *testing.T) {
	tmpHome(t)
	tr, _ := TinyASRPackFor("tr")
	en, _ := TinyASRPackFor("en")
	writeModel(t, tr.FileName)
	if IsModelDownloaded(tr.FileName) {
		t.Error("a pack without the files it needs counts as downloaded")
	}
	for _, f := range supportFiles(tr) {
		writeModel(t, f.FileName)
	}
	if !IsModelDownloaded(tr.FileName) || IsModelDownloaded(en.FileName) {
		t.Error("installed: want the Turkish pack and not the English one")
	}
	for _, m := range []WhisperModel{tr, en} {
		if err := RegisterModel(m); err != nil {
			t.Fatal(err)
		}
	}
	c := Load()
	if len(c.Models) != 1 || c.Models[0].Path != TinyASRPath() || c.Models[0].Name != "tinyasr" {
		t.Fatalf("models after two packs: %+v", c.Models)
	}
	if got := BackendForModel(c.Models[0]); got != "tc" {
		t.Errorf("backend %q, want tc", got)
	}
	if e, err := Resolve(TinyASRPath(), "tc"); err != nil || e.Model != TinyASRPath() {
		t.Errorf("Resolve: %+v, %v", e, err)
	}
}

func TestTinyASRModelsFor(t *testing.T) {
	tmpHome(t)
	names := func(langs string) string {
		var out []string
		for _, m := range TinyASRModelsFor(langs) {
			out = append(out, strings.TrimPrefix(m.Name, "tinyasr-"))
		}
		return strings.Join(out, " ")
	}
	if got := names("tr,de"); got != "en-ru-uk fr-de tr-az" {
		t.Errorf("packs for tr,de: %q", got)
	}
	ja, _ := TinyASRPackFor("ja")
	writeModel(t, ja.FileName)
	for _, f := range supportFiles(ja) {
		writeModel(t, f.FileName)
	}
	if got := names(""); got != "en-ru-uk ja" {
		t.Errorf("packs without a language: %q; want English and the installed one", got)
	}
}

func TestCatalogStartsWithTheConfiguredLanguage(t *testing.T) {
	tmpHome(t)
	if err := Save(&Config{Language: "tr"}); err != nil {
		t.Fatal(err)
	}
	if m := Catalog().List()[0]; m.ID != "tinyasr-tr-az" || m.Value != TinyASRPath() {
		t.Errorf("first model %+v, want the Turkish pack with the directory as its value", m)
	}
}

// The files a pack needs come with it, once, and need nothing themselves.
func TestTinyASRDownloadBringsItsFiles(t *testing.T) {
	tmpHome(t)
	tr, _ := TinyASRPackFor("tr")
	support := supportFiles(tr)
	if len(support) != 2 {
		t.Fatalf("support files: %+v", support)
	}
	for _, f := range support {
		if more := supportFiles(f); more != nil {
			t.Errorf("%s needs %+v itself", f.FileName, more)
		}
		writeModel(t, f.FileName)
	}
	writeModel(t, tr.FileName)
	var seen []string
	if err := DownloadModelContext(t.Context(), tr, func(p DownloadProgress) { seen = append(seen, p.FileName) }); err != nil {
		t.Fatal(err)
	}
	if want := support[0].FileName + " " + support[1].FileName + " " + tr.FileName; strings.Join(seen, " ") != want {
		t.Errorf("reported %q, want %q", strings.Join(seen, " "), want)
	}
}
