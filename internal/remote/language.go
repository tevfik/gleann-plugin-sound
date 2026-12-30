package remote

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// detectWindow is the audio, counted from the first sound, a file's language is
// detected on (the whisper backend uses the same 30 s).
const detectWindow = 30 * core.SampleRate

// verboseRejectedError reports a 400 or 422 to the detection request (several
// servers only offer json); the language cannot be detected through it.
type verboseRejectedError struct{ detail string }

func (e *verboseRejectedError) Error() string {
	return "openai backend: the server refused response_format=verbose_json: " + e.detail
}

// UnsupportedLanguageError is the server's 400 "unsupported_language": the
// model does not know the language the request forced.
type UnsupportedLanguageError struct {
	Language string // the code that was sent
	Detail   string // the server's message, shortened
	Local    bool   // a model on this machine said so, not a server
	Heard    bool   // nobody asked for the language: it is what the recording is in
}

func (e *UnsupportedLanguageError) Error() string {
	if e.Heard {
		return fmt.Sprintf("the recording is in %q: %s", e.Language, e.Detail)
	}
	if e.Local {
		return fmt.Sprintf("the model does not support language %q: %s", e.Language, e.Detail)
	}
	return fmt.Sprintf("openai backend: the server does not support language %q (unsupported_language; use another code, a list such as tr,en, or auto): %s", e.Language, e.Detail)
}

// unsupportedLanguage reports whether an error body names unsupported_language.
func unsupportedLanguage(body []byte) bool {
	return strings.Contains(strings.ToLower(string(body)), "unsupported_language")
}

// languageNames maps the English names servers such as OpenAI report in
// verbose_json ("turkish") to the codes used everywhere else: whisper's whole
// language list and its aliases.
var languageNames = map[string]string{
	"afrikaans": "af", "albanian": "sq", "amharic": "am", "arabic": "ar", "armenian": "hy",
	"assamese": "as", "azerbaijani": "az", "bashkir": "ba", "basque": "eu", "belarusian": "be",
	"bengali": "bn", "bosnian": "bs", "breton": "br", "bulgarian": "bg", "cantonese": "yue",
	"catalan": "ca", "chinese": "zh", "croatian": "hr", "czech": "cs", "danish": "da", "dutch": "nl",
	"english": "en", "estonian": "et", "faroese": "fo", "finnish": "fi", "french": "fr",
	"galician": "gl", "georgian": "ka", "german": "de", "greek": "el", "gujarati": "gu",
	"haitian": "ht", "hausa": "ha", "hawaiian": "haw", "hebrew": "he", "hindi": "hi",
	"hungarian": "hu", "icelandic": "is", "indonesian": "id", "italian": "it", "japanese": "ja",
	"javanese": "jw", "kannada": "kn", "kazakh": "kk", "khmer": "km", "korean": "ko", "lao": "lo",
	"latin": "la", "latvian": "lv", "lingala": "ln", "lithuanian": "lt", "luxembourgish": "lb",
	"macedonian": "mk", "malagasy": "mg", "malay": "ms", "malayalam": "ml", "maltese": "mt",
	"maori": "mi", "marathi": "mr", "mongolian": "mn", "myanmar": "my", "nepali": "ne",
	"norwegian": "no", "nynorsk": "nn", "occitan": "oc", "pashto": "ps", "persian": "fa",
	"polish": "pl", "portuguese": "pt", "punjabi": "pa", "romanian": "ro", "russian": "ru",
	"sanskrit": "sa", "serbian": "sr", "shona": "sn", "sindhi": "sd", "sinhala": "si", "slovak": "sk",
	"slovenian": "sl", "somali": "so", "spanish": "es", "sundanese": "su", "swahili": "sw",
	"swedish": "sv", "tagalog": "tl", "tajik": "tg", "tamil": "ta", "tatar": "tt", "telugu": "te",
	"thai": "th", "tibetan": "bo", "turkish": "tr", "turkmen": "tk", "ukrainian": "uk", "urdu": "ur",
	"uzbek": "uz", "vietnamese": "vi", "welsh": "cy", "yiddish": "yi", "yoruba": "yo",
	"burmese": "my", "flemish": "nl", "valencian": "ca", "moldavian": "ro", "moldovan": "ro",
	"castilian": "es", "letzeburgesch": "lb", "pushto": "ps", "panjabi": "pa", "sinhalese": "si",
}

// normalizeLanguage reduces a language as a server or user writes it to its
// short code: "Turkish" gives "tr", "pt-BR" gives "pt". Anything else is
// returned lower-cased; "auto" and "" give "".
func normalizeLanguage(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	if l == "" || l == "auto" {
		return ""
	}
	if c, ok := languageNames[l]; ok {
		return c
	}
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	return l
}

// parseLanguages splits a language setting ("tr", "tr,en", "auto", "") into
// normalised, de-duplicated codes. "auto" anywhere (or nothing) gives nil.
func parseLanguages(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range strings.Split(s, ",") {
		if strings.TrimSpace(c) == "" {
			continue
		}
		n := normalizeLanguage(c)
		if n == "" { // auto
			return nil
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

func first(c []string) string {
	if len(c) == 0 {
		return ""
	}
	return c[0]
}

// langSession carries the language decision of one file, one /convert request
// or one live session. A single code is forwarded as is; "auto" leaves the
// choice to the server. With several candidates the language is detected once,
// through the server (a request without language and response_format=
// verbose_json, whose "language" is read), and then forced for every following
// piece, so short pieces cannot flip it back and forth:
//   - a detected language in the list is used;
//   - another language, a reply without a language, or a server that refuses
//     verbose_json makes the first candidate the language (the piece is sent
//     again with it forced);
//   - speech under core.MinDetectSpeech does not decide: such a piece is sent
//     with the first candidate and the decision waits for a longer one.
//
// The server reports no probabilities, so the whisper backend's probability
// guards cannot apply; the candidate list itself is the guard. It implements
// core.Refiner.
type langSession struct {
	e *Engine
	// request transcribes a piece: Engine.request, or requestRetry for a file.
	// The detection is not repeated after a failure (it only waits for a busy
	// server), as some servers answer verbose_json with a 500.
	request  func(ctx context.Context, pcm []int16, lang string, verbose bool, busyWait time.Duration) (reply, error)
	busyWait time.Duration // how long a request (the detection too) waits for a busy server
	codes    []string      // candidates; one entry is a forced language, none is auto

	mu     sync.Mutex
	chosen string // the language in force once known
	seen   string // the language the server reported while it chose (auto)
	warned bool
}

func (e *Engine) newSession(spec string) *langSession {
	s := &langSession{e: e, request: e.request, busyWait: e.busyWait, codes: parseLanguages(spec)}
	if len(s.codes) == 1 {
		s.chosen = s.codes[0]
	}
	return s
}

var _ core.Refiner = (*langSession)(nil)

func (s *langSession) Close() error { return nil }

// Language is the language in use: the forced or decided one, the first
// candidate while a list is undecided, or what the server reported in auto
// mode ("" when it named none).
func (s *langSession) Language() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chosen != "" {
		return s.chosen
	}
	if len(s.codes) > 1 {
		return s.codes[0]
	}
	return s.seen
}

// undecided reports whether a candidate list still waits for a decision.
func (s *langSession) undecided() bool { return len(s.codes) > 1 && s.chosen == "" }

// detectFile decides a candidate list from the start of the whole file before
// any piece is sent, like the whisper backend: one request on the first 30 s of
// sound (leading silence skipped). Under core.MinDetectSpeech of sound it does
// nothing and every piece then uses the first candidate. A server that is still
// busy after the wait is an error: guessing the language would settle it for
// the whole file. In auto mode it only asks the engine's check, when there is
// one, whether the model has the language of the recording.
func (s *langSession) detectFile(ctx context.Context, pcm []int16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.codes) == 0 && s.e.check != nil {
		if start, end, ok := core.SpeechSpan(pcm); ok && end-start >= core.MinDetectSpeech {
			return s.e.check(ctx, pcm[start:min(len(pcm), start+detectWindow)])
		}
		return nil
	}
	if !s.undecided() {
		return nil
	}
	start, end, ok := core.SpeechSpan(pcm)
	if !ok || end-start < core.MinDetectSpeech {
		log.Printf("[openai] under %ds of sound: no language detection for %v; using %s", core.MinDetectSpeech/core.SampleRate, s.codes, s.codes[0])
		s.chosen = s.codes[0]
		return nil
	}
	_, _, err := s.decide(ctx, pcm[start:min(len(pcm), start+detectWindow)])
	var busy *BusyError
	if errors.As(err, &busy) {
		return err
	}
	return nil
}

// decide runs the detection request on pcm and fixes s.chosen: the detected
// language when it is in the list, the first candidate on any other outcome
// (a failed or refused request included), so one attempt settles the session
// and a flaky detection cannot mix languages within a file. Only a cancelled
// context leaves it open. It returns the text of the request when it was made
// in the chosen language, and the request's error. s.mu is held.
func (s *langSession) decide(ctx context.Context, pcm []int16) (string, bool, error) {
	r, err := s.e.request(ctx, pcm, "", true, s.busyWait)
	switch {
	case ctx.Err() != nil:
		return "", false, err
	case err != nil:
		s.fallback(err.Error())
	case slices.Contains(s.codes, r.language):
		s.chosen = r.language
		return r.text, true, nil
	case r.language == "":
		s.fallback("the server reported no language")
	default:
		s.fallback(fmt.Sprintf("detected %q is not in the list", r.language))
	}
	return "", false, err
}

func (s *langSession) fallback(why string) {
	s.chosen = s.codes[0]
	if !s.warned {
		s.warned = true
		log.Printf("[openai] language detection: %s; using %s of %v", why, s.chosen, s.codes)
	}
}

// Refine transcribes one piece in the session's language.
func (s *langSession) Refine(ctx context.Context, pcm []int16) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.undecided() {
		if start, end, ok := core.SpeechSpan(pcm); ok && end-start >= core.MinDetectSpeech {
			// Up to the window the whole piece is sent, so no first word is
			// lost; longer audio is cut at the first sound.
			window := pcm
			if len(pcm) > detectWindow {
				window = pcm[start:min(len(pcm), start+detectWindow)]
			}
			// The detection reply already is the transcript when it was made
			// in the language that won and covered the whole piece.
			if text, ok, _ := s.decide(ctx, window); ok && len(window) == len(pcm) {
				return text, nil
			}
		}
		if s.undecided() { // too short to decide (or cancelled)
			r, err := s.request(ctx, pcm, s.codes[0], false, s.busyWait)
			return r.text, err
		}
	}
	r, err := s.request(ctx, pcm, s.chosen, false, s.busyWait)
	if err == nil && s.chosen == "" && r.language != "" && s.seen == "" {
		s.seen = r.language
	}
	return r.text, err
}
