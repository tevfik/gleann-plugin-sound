package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// fixedEngine fixes its language when it starts (a streaming model):
// it has no per-call language. lang is deliberately unsynchronised, like the
// real backends' field, so -race catches any /convert that writes it while a
// /live-like reader runs.
type fixedEngine struct {
	lang     string
	setCalls int
	failNext bool
}

func (e *fixedEngine) TranscribeStream(context.Context, []int16) (string, error) { return "", nil }
func (e *fixedEngine) TranscribeStreamSegments(context.Context, []int16) ([]core.Segment, error) {
	return nil, nil
}
func (e *fixedEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	if e.failNext {
		e.failNext = false
		return nil, errors.New("backend failed")
	}
	return []core.Segment{{Start: 0, End: time.Second, Text: "merhaba"}}, nil
}
func (e *fixedEngine) SetLanguage(l string) { e.lang = l; e.setCalls++ }
func (e *fixedEngine) Close() error         { return nil }

// perCallEngine takes the language per call, like a Whisper model. It records the
// language of each call; "<default>" is a call through TranscribeFile.
type perCallEngine struct {
	fixedEngine
	mu     sync.Mutex
	seen   []string
	heard  string // language the detector hears; "" = no candidate clear
	probed []string
	gotPCM []int // length of the PCM each detection call received
	segPCM []int // length of the PCM each transcription call received
}

func (e *perCallEngine) record(l string) { e.mu.Lock(); e.seen = append(e.seen, l); e.mu.Unlock() }
func (e *perCallEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	e.record("<default>")
	return []core.Segment{{Start: 0, End: time.Second, Text: "x"}}, nil
}
func (e *perCallEngine) PerRequestLanguage() bool { return true }
func (e *perCallEngine) ResolveLanguage(c string) (string, bool) {
	if i := strings.IndexByte(c, '-'); i > 0 {
		c = c[:i]
	}
	switch c {
	case "tr", "en", "de", "hu", "pt":
		return c, true
	}
	return "", false
}
func (e *perCallEngine) TranscribeSegmentsLang(_ context.Context, pcm []int16, lang string) ([]core.Segment, error) {
	e.mu.Lock()
	e.segPCM = append(e.segPCM, len(pcm))
	e.mu.Unlock()
	e.record(lang)
	return []core.Segment{{Start: 0, End: time.Second, Text: "x"}}, nil
}
func (e *perCallEngine) DetectLanguage(_ context.Context, pcm []int16, cands []string) (string, error) {
	e.mu.Lock()
	e.probed = cands
	e.gotPCM = append(e.gotPCM, len(pcm))
	e.mu.Unlock()
	return e.heard, nil
}

func convertWithLanguage(t *testing.T, url, lang string, set bool) (*http.Response, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "meeting.mp3")
	_, _ = fw.Write(tinyWAV())
	if set {
		_ = mw.WriteField("language", lang)
	}
	mw.Close()
	resp, err := http.Post(url+"/convert", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 500 {
		t.Logf("language %q: status %d, body %s", lang, resp.StatusCode, raw)
	}
	return resp, out
}

func serve(t *testing.T, eng core.Transcriber, serverLang string) *httptest.Server {
	t.Helper()
	// Hermetic: the per-call path decodes the upload itself; use a stub so the
	// tests need no ffmpeg (CI runners may not have it).
	return serveWithPCM(t, eng, serverLang, speechPCM(0, 5))
}

// speechPCM is lead seconds of silence followed by secs of a tone loud enough
// to count as speech, then 1 s of silence.
func speechPCM(lead, secs float64) []int16 {
	out := make([]int16, int(lead*core.SampleRate))
	out = append(out, toneSamples(secs)...)
	return append(out, make([]int16, core.SampleRate)...)
}

func toneSamples(secs float64) []int16 {
	out := make([]int16, int(secs*core.SampleRate))
	for i := range out {
		out[i] = int16(8000 * math.Sin(2*math.Pi*220*float64(i)/core.SampleRate))
	}
	return out
}

func serveWithPCM(t *testing.T, eng core.Transcriber, serverLang string, pcm []int16) *httptest.Server {
	t.Helper()
	prev := decodeFile
	decodeFile = func(context.Context, string) ([]int16, error) { return pcm, nil }
	t.Cleanup(func() { decodeFile = prev })
	s := New(func() (core.Transcriber, error) { return eng, nil }, serverLang, 0)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestConvertLanguagePerCall(t *testing.T) {
	for _, tc := range []struct {
		field   string
		set     bool
		wantEng string
		wantOut string
	}{
		{"tr", true, "tr", "tr"},
		{"PT-br", true, "pt", "pt"}, // a region form maps to the base code
		{"auto", true, "", ""},
		{"", false, "<default>", "de"},
	} {
		eng := &perCallEngine{}
		ts := serve(t, eng, "de")
		resp, out := convertWithLanguage(t, ts.URL, tc.field, tc.set)
		if resp.StatusCode != 200 {
			t.Fatalf("%q: status %d", tc.field, resp.StatusCode)
		}
		if len(eng.seen) != 1 || eng.seen[0] != tc.wantEng || out["language"] != tc.wantOut {
			t.Errorf("%q: engine %v response %v, want %q / %q", tc.field, eng.seen, out["language"], tc.wantEng, tc.wantOut)
		}
		// The engine's shared language is never touched by a request: only
		// the start-up SetLanguage(server language) ever ran.
		if eng.setCalls != 1 || eng.lang != "de" {
			t.Errorf("%q: engine language set %d times, now %q", tc.field, eng.setCalls, eng.lang)
		}
	}
}

func TestConvertUnknownLanguageIs400(t *testing.T) {
	ts := serve(t, &perCallEngine{}, "")
	for _, bad := range []string{"xx", "english1", "tr,xx", "klingon"} {
		if resp, _ := convertWithLanguage(t, ts.URL, bad, true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: status %d, want 400", bad, resp.StatusCode)
		}
	}
	for _, bad := range []string{"tr;rm", "../x", "waytoolonglanguagecode", "t r"} {
		if resp, _ := convertWithLanguage(t, ts.URL, bad, true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: status %d, want 400", bad, resp.StatusCode)
		}
	}
}

func TestConvertCandidateListPicksDetectedLanguage(t *testing.T) {
	for _, tc := range []struct{ heard, field, want string }{
		{"en", "tr,en", "en"},
		{"tr", "tr, EN ,tr", "tr"},
		{"", "tr,en", "tr"},    // no candidate clear: the first listed
		{"", "pt-br,tr", "pt"}, // the fallback is the resolved first code
		{"hu", "tr,en,hu", "hu"},
	} {
		eng := &perCallEngine{heard: tc.heard}
		ts := serve(t, eng, "de")
		resp, out := convertWithLanguage(t, ts.URL, tc.field, true)
		if resp.StatusCode != 200 {
			t.Fatalf("%q: status %d", tc.field, resp.StatusCode)
		}
		if len(eng.seen) != 1 || eng.seen[0] != tc.want || out["language"] != tc.want {
			t.Errorf("heard %q, %q: engine %v response %v, want %q", tc.heard, tc.field, eng.seen, out["language"], tc.want)
		}
	}
}

// Backends that fix the language at start ignore the field: the engine is
// never touched after start-up, and the answer reports the server's language,
// for a code and for a list, as v1.3.4 did.
func TestConvertFieldIgnoredByFixedLanguageBackends(t *testing.T) {
	for _, field := range []string{"tr", "tr,en", "auto"} {
		eng := &fixedEngine{}
		ts := serve(t, eng, "de")
		resp, out := convertWithLanguage(t, ts.URL, field, true)
		if resp.StatusCode != 200 || out["language"] != "de" {
			t.Errorf("%q: status %d, language %v, want 200 / de", field, resp.StatusCode, out["language"])
		}
		if eng.setCalls != 1 || eng.lang != "de" {
			t.Errorf("%q: engine language set %d times, now %q; want only the start-up call", field, eng.setCalls, eng.lang)
		}
	}
	// A server without a language: nothing was ever set.
	eng := &fixedEngine{}
	ts := serve(t, eng, "")
	if _, out := convertWithLanguage(t, ts.URL, "tr", true); out["language"] != "" || eng.setCalls != 0 {
		t.Errorf("language %v, set calls %d", out["language"], eng.setCalls)
	}
	// An invalid value is still refused, for every backend.
	if resp, _ := convertWithLanguage(t, ts.URL, "tr;rm", true); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid value: status %d", resp.StatusCode)
	}
}

// A failing request leaves the engine's language as it was.
func TestConvertErrorLeavesLanguageUnchanged(t *testing.T) {
	eng := &fixedEngine{failNext: true}
	ts := serve(t, eng, "de")
	if resp, _ := convertWithLanguage(t, ts.URL, "tr", true); resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", resp.StatusCode)
	}
	if eng.lang != "de" || eng.setCalls != 1 {
		t.Errorf("language %q after %d sets", eng.lang, eng.setCalls)
	}
	if _, out := convertWithLanguage(t, ts.URL, "", false); out["language"] != "de" {
		t.Errorf("next request: %v", out["language"])
	}
}

// /convert with a language field runs concurrently with a reader of the
// engine's language (what /live does when it opens a session); with -race
// this fails if /convert ever writes the shared engine.
func TestConvertLanguageConcurrentWithLiveReader(t *testing.T) {
	for name, eng := range map[string]interface {
		core.Transcriber
		language() string
	}{"fixed": &fixedLang{}, "per-call": &perCallLang{}} {
		t.Run(name, func(t *testing.T) {
			ts := serve(t, eng, "de")
			// The engine is created on the first request, before readers run.
			convertWithLanguage(t, ts.URL, "tr", true)
			stop := make(chan struct{})
			var readers sync.WaitGroup
			readers.Add(1)
			go func() {
				defer readers.Done()
				for {
					select {
					case <-stop:
						return
					default:
						_ = eng.language()
					}
				}
			}()
			var wg sync.WaitGroup
			for i, f := range []string{"tr", "en", "tr,en", "auto", "de", "tr"} {
				wg.Add(1)
				go func(i int, f string) {
					defer wg.Done()
					convertWithLanguage(t, ts.URL, f, true)
				}(i, f)
			}
			wg.Wait()
			close(stop)
			readers.Wait()
		})
	}
}

type fixedLang struct{ fixedEngine }

func (e *fixedLang) language() string { return e.lang }

type perCallLang struct{ perCallEngine }

func (e *perCallLang) language() string { return e.lang }

func TestRequestLanguageList(t *testing.T) {
	r, err := requestLanguage(" TR, en,tr ")
	if err != nil || len(r.codes) != 2 || r.codes[0] != "tr" || r.codes[1] != "en" || !r.set {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := requestLanguage("tr,auto"); !r.set || r.code != "" || r.codes != nil {
		t.Errorf("auto in a list: %+v", r)
	}
	if r, _ := requestLanguage("tr,tr"); r.code != "tr" || r.codes != nil {
		t.Errorf("one distinct code: %+v", r)
	}
	for _, bad := range []string{"tr,", ",tr", "tr,,en", "tr,e n"} {
		if _, err := requestLanguage(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Under about 3 s of speech detection is skipped and the first listed language
// is used, even when the detector would have said otherwise.
func TestConvertShortClipSkipsDetection(t *testing.T) {
	for _, tc := range []struct {
		name string
		pcm  []int16
		want string // language used
		ran  bool   // detection ran
	}{
		{"1 s word", speechPCM(0, 1), "tr", false},
		{"1 s word after silence", speechPCM(4, 1), "tr", false},
		{"2.5 s", speechPCM(0, 2.5), "tr", false},
		{"digital silence", make([]int16, 5*core.SampleRate), "tr", false},
		{"3.5 s", speechPCM(0, 3.5), "en", true},
	} {
		eng := &perCallEngine{heard: "en"}
		ts := serveWithPCM(t, eng, "de", tc.pcm)
		resp, out := convertWithLanguage(t, ts.URL, "tr,en", true)
		if resp.StatusCode != 200 || out["language"] != tc.want {
			t.Errorf("%s: status %d language %v, want %s", tc.name, resp.StatusCode, out["language"], tc.want)
		}
		if ran := len(eng.gotPCM) > 0; ran != tc.ran {
			t.Errorf("%s: detection ran %v, want %v", tc.name, ran, tc.ran)
		}
	}
}

// Detection sees the audio from the first speech on; the transcription still
// gets the whole PCM, so its output does not change.
func TestConvertDetectionSkipsLeadingSilence(t *testing.T) {
	pcm := speechPCM(20, 6) // 20 s silence, 6 s speech, 1 s silence
	eng := &perCallEngine{heard: "en"}
	ts := serveWithPCM(t, eng, "de", pcm)
	if _, out := convertWithLanguage(t, ts.URL, "tr,en", true); out["language"] != "en" {
		t.Fatalf("language %v", out["language"])
	}
	if len(eng.gotPCM) != 1 || eng.gotPCM[0] >= len(pcm)-19*core.SampleRate || eng.gotPCM[0] < 7*core.SampleRate {
		t.Errorf("detection got %v samples of %d", eng.gotPCM, len(pcm))
	}
	if len(eng.segPCM) != 1 || eng.segPCM[0] != len(pcm) {
		t.Errorf("transcription got %v samples, want the whole %d", eng.segPCM, len(pcm))
	}
}

// detectingEngine names the language it heard, like a Whisper model.
type detectingEngine struct{ perCallEngine }

func (e *detectingEngine) TranscribeFile(ctx context.Context, path string) ([]core.Segment, error) {
	core.NoteLanguage(ctx, "tr")
	return e.perCallEngine.TranscribeFile(ctx, path)
}

func (e *detectingEngine) TranscribeSegmentsLang(ctx context.Context, pcm []int16, lang string) ([]core.Segment, error) {
	core.NoteLanguage(ctx, "tr")
	return e.perCallEngine.TranscribeSegmentsLang(ctx, pcm, lang)
}

// The answer names the language that was used: the one the engine detected, or
// none when the engine does not tell; never "auto".
func TestConvertAnswersTheDetectedLanguage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		eng    core.Transcriber
		server string
		field  string
		want   string
	}{
		{"request auto", &detectingEngine{}, "de", "auto", "tr"},
		{"server auto", &detectingEngine{}, "auto", "", "tr"},
		{"server unset", &detectingEngine{}, "", "", "tr"},
		{"engine that does not tell", &fixedEngine{}, "auto", "", ""},
		{"fixed", &fixedEngine{}, "de", "", "de"},
	} {
		ts := serve(t, tc.eng, tc.server)
		if resp, out := convertWithLanguage(t, ts.URL, tc.field, tc.field != ""); resp.StatusCode != 200 || out["language"] != tc.want {
			t.Errorf("%s: status %d, language %v, want %q", tc.name, resp.StatusCode, out["language"], tc.want)
		}
	}
}

// elapsed_ms tells decoding from transcribing without a refiner too.
func TestConvertMeasuresDecoding(t *testing.T) {
	eng := &perCallEngine{}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) {
		time.Sleep(60 * time.Millisecond)
		return speechPCM(0, 5), nil
	})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	_, out := convertWithLanguage(t, ts.URL, "tr", true)
	ms, _ := out["elapsed_ms"].(map[string]any)
	decode, _ := ms["decode"].(float64)
	transcribe, _ := ms["transcribe"].(float64)
	total, _ := ms["total"].(float64)
	if decode < 60 || decode+transcribe > total+1 {
		t.Errorf("elapsed_ms = %v, want decode >= 60 and the parts within the total", ms)
	}
}
