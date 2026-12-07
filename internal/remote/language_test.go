package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
)

func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_SILERO_VAD", "")
}

// langServer is a fake OpenAI-compatible server that records the language and
// response_format of every request.
type langServer struct {
	detected      string // language it reports when asked to detect ("" = none)
	noLangField   bool   // never put "language" in an answer
	rejectVerbose bool   // 400 for response_format=verbose_json
	unsupported   string // forced code that gets 400 unsupported_language

	mu   sync.Mutex
	reqs []struct{ lang, format string }
	srv  *httptest.Server
}

func newLangServer(t *testing.T, ls *langServer) *Engine {
	t.Helper()
	ls.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(32 << 20)
		lang, format := r.FormValue("language"), r.FormValue("response_format")
		ls.mu.Lock()
		ls.reqs = append(ls.reqs, struct{ lang, format string }{lang, format})
		ls.mu.Unlock()
		if lang != "" && lang == ls.unsupported {
			w.WriteHeader(400)
			_, _ = fmt.Fprint(w, `{"error":{"code":"unsupported_language","message":"language not supported"}}`)
			return
		}
		if format == "verbose_json" && ls.rejectVerbose {
			w.WriteHeader(400)
			_, _ = fmt.Fprint(w, `{"error":"response_format not supported"}`)
			return
		}
		used := lang
		if used == "" {
			used = ls.detected
			if used == "" {
				used = "xx"
			}
		}
		out := fmt.Sprintf(`{"text":"said in %s"`, used)
		if !ls.noLangField && (format == "verbose_json" || ls.detected != "") && !(ls.detected == "" && lang == "") {
			out += fmt.Sprintf(`,"language":%q`, used)
		}
		_, _ = fmt.Fprint(w, out+"}")
	}))
	t.Cleanup(ls.srv.Close)
	e, err := New(Options{URL: ls.srv.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (ls *langServer) calls() []string {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	var out []string
	for _, r := range ls.reqs {
		l := r.lang
		if l == "" {
			l = "-"
		}
		out = append(out, l+"/"+r.format)
	}
	return out
}

// loud is seconds of a loud alternating signal: speech for the energy VAD.
func loud(seconds int) []int16 {
	pcm := make([]int16, seconds*sampleRate)
	for i := range pcm {
		pcm[i] = 8000
		if i%2 == 0 {
			pcm[i] = -8000
		}
	}
	return pcm
}

// twoBursts is two 4 s stretches of sound with 3 s of silence between: two pieces.
func twoBursts() []int16 {
	a, b := loud(4), loud(4)
	pcm := append(append(make([]int16, sampleRate), a...), make([]int16, 3*sampleRate)...) // a second of calm first: the energy VAD calibrates on it
	return append(pcm, b...)
}

func runFile(t *testing.T, e *Engine, pcm []int16, lang string) (string, error) {
	t.Helper()
	segs, used, err := e.TranscribePCMLang(context.Background(), pcm, pipeline.FileConfig{}, lang)
	if err == nil && len(segs) == 0 {
		t.Fatal("no segments")
	}
	return used, err
}

func TestSingleLanguageIsForwarded(t *testing.T) {
	isolate(t)
	for _, in := range []string{"tr", "Turkish", "TR-tr"} {
		ls := &langServer{}
		e := newLangServer(t, ls)
		used, err := runFile(t, e, twoBursts(), in)
		if err != nil || used != "tr" {
			t.Fatalf("%q: used %q, %v", in, used, err)
		}
		if got := strings.Join(ls.calls(), " "); got != "tr/json tr/json" {
			t.Errorf("%q: calls %s", in, got)
		}
	}
}

func TestCandidateDetectedInListIsStickyForTheFile(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "Turkish"} // OpenAI names it in full
	e := newLangServer(t, ls)
	used, err := runFile(t, e, twoBursts(), "tr,en")
	if err != nil || used != "tr" {
		t.Fatalf("used %q, %v", used, err)
	}
	if got := strings.Join(ls.calls(), " "); got != "-/verbose_json tr/json tr/json" {
		t.Errorf("calls %s", got)
	}
}

func TestCandidateDetectedOutsideListForcesFirst(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "de"}
	e := newLangServer(t, ls)
	used, err := runFile(t, e, twoBursts(), "tr,en")
	if err != nil || used != "tr" {
		t.Fatalf("used %q, %v", used, err)
	}
	if got := strings.Join(ls.calls(), " "); got != "-/verbose_json tr/json tr/json" {
		t.Errorf("calls %s", got)
	}
}

func TestShortClipDoesNotDecide(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "en"}
	e := newLangServer(t, ls)
	used, err := runFile(t, e, append(make([]int16, sampleRate), loud(2)...), "tr,en")
	if err != nil || used != "tr" {
		t.Fatalf("used %q, %v", used, err)
	}
	if got := strings.Join(ls.calls(), " "); got != "tr/json" {
		t.Errorf("calls %s", got)
	}
}

func TestServerWithoutLanguageFallsBackToFirst(t *testing.T) {
	isolate(t)
	for name, ls := range map[string]*langServer{
		"no language field": {noLangField: true, detected: "en"},
		"verbose rejected":  {rejectVerbose: true, detected: "en"},
	} {
		e := newLangServer(t, ls)
		used, err := runFile(t, e, twoBursts(), "tr,en")
		if err != nil || used != "tr" {
			t.Fatalf("%s: used %q, %v", name, used, err)
		}
		if got := strings.Join(ls.calls(), " "); got != "-/verbose_json tr/json tr/json" {
			t.Errorf("%s: calls %s", name, got)
		}
	}
}

func TestUnsupportedLanguageIsNamed(t *testing.T) {
	isolate(t)
	ls := &langServer{unsupported: "xq"}
	e := newLangServer(t, ls)
	_, err := runFile(t, e, twoBursts(), "xq")
	var ule *UnsupportedLanguageError
	if !errors.As(err, &ule) || ule.Language != "xq" || !strings.Contains(err.Error(), `"xq"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestAutoLeavesItToTheServerAndReportsItsLanguage(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "fr"}
	e := newLangServer(t, ls)
	used, err := runFile(t, e, twoBursts(), "auto")
	if err != nil || used != "fr" {
		t.Fatalf("used %q, %v", used, err)
	}
	if got := strings.Join(ls.calls(), " "); got != "-/json -/json" {
		t.Errorf("calls %s", got)
	}
}

func TestEngineLanguageListIsUsedByTranscribePCMWith(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "en"}
	e := newLangServer(t, ls)
	e.SetLanguage("tr,en")
	if _, err := e.TranscribePCMWith(context.Background(), twoBursts(), pipeline.FileConfig{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ls.calls(), " "); got != "-/verbose_json en/json en/json" {
		t.Errorf("calls %s", got)
	}
}

// A live session decides on the first utterance with enough speech; short ones
// before it use the first candidate and the answer to the deciding one is kept.
func TestLiveSessionDecidesOnceOnEnoughSpeech(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "en"}
	e := newLangServer(t, ls)
	st, err := e.NewLiveStreamLang("tr,en")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	say := func(pcm []int16) string {
		if _, err := st.Accept(ctx, pcm); err != nil {
			t.Fatal(err)
		}
		u, err := st.Flush(ctx)
		if err != nil || u.Err != nil {
			t.Fatal(err, u.Err)
		}
		return u.Delta
	}
	if got := say(loud(1)); got != "said in tr" {
		t.Errorf("short: %q", got)
	}
	if got := say(loud(4)); got != "said in en" {
		t.Errorf("deciding: %q", got)
	}
	if got := say(loud(1)); got != "said in en" {
		t.Errorf("after: %q", got)
	}
	if got := strings.Join(ls.calls(), " "); got != "tr/json -/verbose_json en/json" {
		t.Errorf("calls %s", got)
	}
}

func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{"Turkish": "tr", "pt-BR": "pt", "EN": "en", "auto": "", " ": "", "yue": "yue"} {
		if got := normalizeLanguage(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	if got := parseLanguages("tr, English,tr"); strings.Join(got, ",") != "tr,en" {
		t.Errorf("list = %v", got)
	}
	if parseLanguages("tr,auto") != nil {
		t.Error("auto in a list means auto")
	}
}
