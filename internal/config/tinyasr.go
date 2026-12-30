package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TinyASR (https://github.com/dkaraush/tinyasr) comes as language packs of
// 30-40 MB with one to six languages each. The packs lie together in one
// directory and that directory is the model: gleann-asr-helper takes the pack
// that has the language of the recording, given or heard. So a user downloads
// the packs of the languages they need and never chooses between them.

const (
	// TinyASRName is the name of the model that all installed packs are.
	TinyASRName = "tinyasr"
	tinyASRURL  = "https://huggingface.co/TelegramMessenger/TinyASR/resolve/" + tinyASRRev + "/models/"
)

// TinyASRPath is the directory of the language packs.
func TinyASRPath() string { return ModelPath(TinyASRName) }

// IsTinyASR reports whether path is the directory of the packs or a pack.
func IsTinyASR(path string) bool {
	p := strings.ToLower(filepath.Base(strings.TrimRight(path, `/\`)))
	return p == TinyASRName || strings.HasSuffix(p, ".tzf") || strings.HasSuffix(p, ".tzf.gz")
}

// isTinyASRPack reports whether m is a language pack of the catalog.
func isTinyASRPack(m WhisperModel) bool { return strings.HasPrefix(m.Name, TinyASRName+"-") }

// AvailableTinyASRModels returns the language packs, in alphabetical order.
func AvailableTinyASRModels() []WhisperModel {
	var out []WhisperModel
	for _, p := range tinyASRPacks {
		var names []string
		for _, l := range strings.Split(p.langs, "-") {
			names = append(names, languageNames[l])
		}
		size := fmt.Sprintf("%d MB", p.mb)
		out = append(out, WhisperModel{
			Name:         TinyASRName + "-" + p.langs,
			DisplayName:  "[TinyASR] " + strings.Join(names, ", ") + " — " + size,
			FileName:     TinyASRName + "/" + TinyASRName + "-" + p.langs + ".tzf.gz",
			Size:         size,
			Multilingual: true,
			URL:          tinyASRURL + p.langs + ".tzf.gz",
			SHA256:       p.sha256,
		})
	}
	slices.SortStableFunc(out, func(a, b WhisperModel) int { return strings.Compare(a.DisplayName, b.DisplayName) })
	return out
}

// TinyASRPackFor returns the language pack for a language code. Several packs
// carry English next to their own language: en-ru-uk is the one upstream
// measured it with. Otherwise it is the pack with the fewest languages (fa
// rather than en-fa). gleann-asr-helper chooses among the installed packs in
// the same way.
func TinyASRPackFor(lang string) (WhisperModel, bool) {
	lang, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(lang)), "-")
	best, n := "", 0
	for _, p := range tinyASRPacks {
		langs := strings.Split(p.langs, "-")
		if !slices.Contains(langs, lang) {
			continue
		}
		if lang == "en" && p.langs == "en-ru-uk" {
			best = p.langs
			break
		}
		if best == "" || len(langs) < n {
			best, n = p.langs, len(langs)
		}
	}
	for _, m := range AvailableTinyASRModels() {
		if best != "" && m.Name == TinyASRName+"-"+best {
			return m, true
		}
	}
	return WhisperModel{}, false
}

// TinyASRModelsFor returns the packs worth offering where the whole list is
// too long (the Setup screen): those of the languages in langs ("tr", "tr,en")
// and English, and every installed one.
func TinyASRModelsFor(langs string) []WhisperModel {
	want := map[string]bool{}
	for _, l := range append(strings.Split(langs, ","), "en") {
		if m, ok := TinyASRPackFor(l); ok {
			want[m.Name] = true
		}
	}
	var out []WhisperModel
	for _, m := range AvailableTinyASRModels() {
		if want[m.Name] || IsModelDownloaded(m.FileName) {
			out = append(out, m)
		}
	}
	return out
}

// tinyASRForCatalog is AvailableTinyASRModels with the pack of the configured
// language first: the list is long.
func tinyASRForCatalog() []WhisperModel {
	out := AvailableTinyASRModels()
	lang := ""
	if cfg := Load(); cfg != nil {
		lang, _, _ = strings.Cut(cfg.Language, ",")
	}
	if first, ok := TinyASRPackFor(lang); ok {
		out = slices.DeleteFunc(out, func(m WhisperModel) bool { return m.Name == first.Name })
		out = slices.Insert(out, 0, first)
	}
	return out
}

// supportFiles are the files m needs besides its own.
func supportFiles(m WhisperModel) []WhisperModel {
	if !isTinyASRPack(m) {
		return nil
	}
	var out []WhisperModel
	for _, f := range tinyASRSupport {
		out = append(out, WhisperModel{Name: f.file, DisplayName: f.file, FileName: TinyASRName + "/" + f.file, URL: tinyASRURL + f.file, SHA256: f.sha256})
	}
	return out
}

// supportInstalled reports whether the files that model file filename needs
// are there.
func supportInstalled(filename string) bool {
	if filepath.ToSlash(filepath.Dir(filename)) != TinyASRName {
		return true
	}
	for _, f := range tinyASRSupport {
		if _, err := os.Stat(ModelPath(TinyASRName + "/" + f.file)); err != nil {
			return false
		}
	}
	return true
}

// Entry is how the config lists m once it is downloaded: by its own file, or
// for a language pack as the one model all packs are.
func Entry(m WhisperModel) ModelEntry {
	e := ModelEntry{Name: m.Name, Path: ModelPath(m.FileName), Size: m.Size, Language: "en"}
	if m.Multilingual {
		e.Language = "multilingual"
	}
	if isTinyASRPack(m) {
		e.Name, e.Path, e.Size = TinyASRName, TinyASRPath(), "language packs"
	}
	return e
}

// languageNames are the languages of the packs in English.
var languageNames = map[string]string{
	"af":  "Afrikaans",
	"am":  "Amharic",
	"ar":  "Arabic",
	"as":  "Assamese",
	"az":  "Azerbaijani",
	"ba":  "Bashkir",
	"be":  "Belarusian",
	"bg":  "Bulgarian",
	"bn":  "Bengali",
	"bs":  "Bosnian",
	"cs":  "Czech",
	"da":  "Danish",
	"de":  "German",
	"el":  "Greek",
	"en":  "English",
	"es":  "Spanish",
	"et":  "Estonian",
	"fa":  "Persian",
	"fi":  "Finnish",
	"fr":  "French",
	"gu":  "Gujarati",
	"he":  "Hebrew",
	"hi":  "Hindi",
	"hr":  "Croatian",
	"hu":  "Hungarian",
	"hy":  "Armenian",
	"id":  "Indonesian",
	"is":  "Icelandic",
	"it":  "Italian",
	"ja":  "Japanese",
	"ka":  "Georgian",
	"kk":  "Kazakh",
	"km":  "Khmer",
	"kn":  "Kannada",
	"ko":  "Korean",
	"ku":  "Kurdish",
	"ky":  "Kyrgyz",
	"lo":  "Lao",
	"lt":  "Lithuanian",
	"lv":  "Latvian",
	"mk":  "Macedonian",
	"ml":  "Malayalam",
	"mn":  "Mongolian",
	"mr":  "Marathi",
	"ms":  "Malay",
	"my":  "Burmese",
	"nl":  "Dutch",
	"no":  "Norwegian",
	"or":  "Odia",
	"pa":  "Punjabi",
	"pl":  "Polish",
	"pt":  "Portuguese",
	"ro":  "Romanian",
	"ru":  "Russian",
	"si":  "Sinhala",
	"sk":  "Slovak",
	"sl":  "Slovenian",
	"sq":  "Albanian",
	"sr":  "Serbian",
	"sv":  "Swedish",
	"ta":  "Tamil",
	"te":  "Telugu",
	"tg":  "Tajik",
	"th":  "Thai",
	"tk":  "Turkmen",
	"tr":  "Turkish",
	"tt":  "Tatar",
	"uk":  "Ukrainian",
	"ur":  "Urdu",
	"uz":  "Uzbek",
	"vi":  "Vietnamese",
	"yue": "Cantonese",
	"zh":  "Chinese",
}
