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
	plainNoLang   bool   // plain json answers carry no language (OpenAI, whisper.cpp)
	verboseStatus int    // HTTP status for verbose_json requests (0 = answer)

	mu   sync.Mutex
	reqs []struct {
		lang, format string
		bytes        int
	}
	srv *httptest.Server
}

func newLangServer(t *testing.T, ls *langServer) *Engine {
	t.Helper()
	ls.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(32 << 20)
		lang, format := r.FormValue("language"), r.FormValue("response_format")
		ls.mu.Lock()
		size := 0
		if fh := r.MultipartForm.File["file"]; len(fh) > 0 {
			size = int(fh[0].Size)
		}
		ls.reqs = append(ls.reqs, struct {
			lang, format string
			bytes        int
		}{lang, format, size})
		ls.mu.Unlock()
		if lang != "" && lang == ls.unsupported {
			w.WriteHeader(400)
			_, _ = fmt.Fprint(w, `{"error":{"code":"unsupported_language","message":"language not supported"}}`)
			return
		}
		if format == "verbose_json" && ls.verboseStatus != 0 {
			w.WriteHeader(ls.verboseStatus)
			_, _ = fmt.Fprint(w, `{"error":"boom"}`)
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
		if !ls.noLangField && (format == "verbose_json" || !ls.plainNoLang) && !(ls.detected == "" && lang == "") {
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

func TestAutoWithAJSONOnlyServerReportsNothing(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "fr", plainNoLang: true}
	e := newLangServer(t, ls)
	used, err := runFile(t, e, twoBursts(), "auto")
	if err != nil || used != "" {
		t.Fatalf("used %q, %v", used, err)
	}
}

// Any failure of the detection request but a busy server settles the file on the first
// candidate: one detection attempt, then the pieces.
func TestDetectionFailureSettlesOnTheFirstCandidate(t *testing.T) {
	isolate(t)
	for _, status := range []int{500, 401, 422, 400} {
		ls := &langServer{detected: "en", verboseStatus: status}
		e := newLangServer(t, ls)
		used, err := runFile(t, e, twoBursts(), "tr,en")
		if err != nil || used != "tr" {
			t.Fatalf("%d: used %q, %v", status, used, err)
		}
		if got := strings.Join(ls.calls(), " "); got != "-/verbose_json tr/json tr/json" {
			t.Errorf("%d: calls %s", status, got)
		}
	}
}

// A live utterance of at most 30 s goes whole to the detection (nothing before
// the first loud moment is cut); a longer one is sent again in full after it.
func TestLiveDecidingUtteranceKeepsItsLeadingAudio(t *testing.T) {
	isolate(t)
	ctx := context.Background()
	utter := func(sec int) []int16 { return append(make([]int16, sampleRate), loud(sec)...) }

	ls := &langServer{detected: "en"}
	st, _ := newLangServer(t, ls).NewLiveStreamLang("tr,en")
	pcm := utter(5)
	_, _ = st.Accept(ctx, pcm)
	u, err := st.Flush(ctx)
	if err != nil || u.Delta != "said in en" {
		t.Fatalf("%q %v", u.Delta, err)
	}
	if ls.reqs[0].bytes != 44+len(pcm)*2 || len(ls.reqs) != 1 {
		t.Errorf("detection sent %d bytes in %d requests, want the whole piece in 1", ls.reqs[0].bytes, len(ls.reqs))
	}

	ls = &langServer{detected: "en"}
	st, _ = newLangServer(t, ls).NewLiveStreamLang("tr,en")
	pcm = utter(40)
	_, _ = st.Accept(ctx, pcm)
	u, err = st.Flush(ctx)
	if err != nil || u.Delta != "said in en" {
		t.Fatalf("%q %v", u.Delta, err)
	}
	if got := strings.Join(ls.calls(), " "); got != "-/verbose_json en/json" || ls.reqs[1].bytes != 44+len(pcm)*2 || ls.reqs[0].bytes >= ls.reqs[1].bytes {
		t.Errorf("calls %s, sizes %d %d", got, ls.reqs[0].bytes, ls.reqs[1].bytes)
	}
}

func TestLongStreamWithAListDetects(t *testing.T) {
	isolate(t)
	ls := &langServer{detected: "en"}
	e := newLangServer(t, ls)
	e.SetLanguage("tr,en")
	pcm := append(make([]int16, sampleRate), loud(70)...)
	if _, err := e.TranscribeStreamSegments(context.Background(), pcm); err != nil {
		t.Fatal(err)
	}
	if ls.calls()[0] != "-/verbose_json" {
		t.Errorf("calls %v", ls.calls())
	}
	for _, c := range ls.calls()[1:] {
		if c != "en/json" {
			t.Errorf("calls %v", ls.calls())
		}
	}
}

func TestLanguageNamesCoverWhisper(t *testing.T) {
	for in, want := range map[string]string{"Welsh": "cy", "galician": "gl", "Afrikaans": "af", "swahili": "sw", "tagalog": "tl", "cantonese": "yue", "Burmese": "my"} {
		if got := normalizeLanguage(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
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

// The check of an engine sees the first 30 s of a file that came without a
// language, once, and its error ends the file before a piece is transcribed.
func TestRecordingCheck(t *testing.T) {
	isolate(t)
	var checked []int
	pieces := 0
	e := NewPieces(func(context.Context, []int16, string) (string, string, error) {
		pieces++
		return "text", "", nil
	}, nil)
	var refuse error
	recording := func(seconds int) []int16 { return append(make([]int16, sampleRate), loud(seconds)...) }
	e.SetRecordingCheck(func(_ context.Context, pcm []int16) error {
		checked = append(checked, len(pcm)/sampleRate)
		return refuse
	})
	for _, c := range []struct {
		seconds int
		lang    string
		want    string
	}{
		{40, "", "[30]"},
		{40, "auto", "[30]"},
		{40, "tr", "[]"},
		{2, "", "[]"}, // too short to tell
	} {
		checked = nil
		if _, err := runFile(t, e, recording(c.seconds), c.lang); err != nil || fmt.Sprint(checked) != c.want {
			t.Errorf("%d s, language %q: checked %v, %v; want %s", c.seconds, c.lang, checked, err, c.want)
		}
	}
	pieces, refuse = 0, &UnsupportedLanguageError{Language: "fr", Detail: "get the pack", Heard: true}
	if _, err := runFile(t, e, recording(40), ""); !errors.Is(err, refuse) || pieces != 0 {
		t.Errorf("a refused recording: %v after %d pieces", err, pieces)
	}
}
