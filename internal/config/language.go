package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/tevfik/gleann/modules/settings"
)

// Languages are the languages offered in Settings and Setup; any other code
// can be typed in Settings, also several ("tr,en").
var Languages = settings.Opts("", "Auto-detect", "tr", "Türkçe", "en", "English", "de", "Deutsch", "fr", "Français",
	"es", "Español", "it", "Italiano", "pt", "Português", "nl", "Nederlands", "ru", "Русский",
	"ar", "العربية", "ja", "日本語", "ko", "한국어", "zh", "中文")

var langRe = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)

// CheckLanguage reads a language setting: a code ("tr", "pt-BR"), several
// ("tr,en": the language is heard among them), or auto, which is stored as "".
func CheckLanguage(s string) (string, error) {
	s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "-")
	if s == "" {
		return "", nil
	}
	var codes []string
	for _, c := range strings.Split(s, ",") {
		c = strings.TrimSpace(c)
		if c == "auto" {
			return "", nil
		}
		if !langRe.MatchString(c) {
			return "", fmt.Errorf("%q is not a language code; use a code like tr, several like tr,en, or auto", c)
		}
		if !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	return strings.Join(codes, ","), nil
}

// LanguageLabel names a language setting: "Türkçe", "Finnish", "Türkçe,
// English"; an unknown code is its own name.
func LanguageLabel(s string) string {
	for _, o := range Languages {
		if o.Value == s {
			return o.Label
		}
	}
	if strings.Contains(s, ",") {
		var names []string
		for _, c := range strings.Split(s, ",") {
			names = append(names, LanguageLabel(strings.TrimSpace(c)))
		}
		return strings.Join(names, ", ")
	}
	if n := languageNames[s]; n != "" {
		return n
	}
	return s
}
