package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// fixedEngine fixes its language when it starts (a streaming model): it takes
// no language per request. lang is deliberately unsynchronised, like the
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
	s := New(func() (core.Transcriber, error) { return eng, nil }, serverLang, 0)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// A streaming model fixes its language when it starts and ignores the field:
// the engine is never touched after start-up, and the answer reports the
// server's language, for a code and for a list. (An engine that gets the file
// in pieces takes the field: convert_remote_language_test.go.)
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
	eng := &fixedEngine{}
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
				_ = eng.lang
			}
		}
	}()
	var wg sync.WaitGroup
	for _, f := range []string{"tr", "en", "tr,en", "auto", "de", "tr"} {
		wg.Add(1)
		go func(f string) {
			defer wg.Done()
			convertWithLanguage(t, ts.URL, f, true)
		}(f)
	}
	wg.Wait()
	close(stop)
	readers.Wait()
}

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

// The answer names the language that was used, or none when it was left to
// the model; never "auto".
func TestConvertNeverAnswersAuto(t *testing.T) {
	for _, tc := range []struct{ name, server, field, want string }{
		{"server auto", "auto", "", ""},
		{"server unset", "", "", ""},
		{"fixed", "de", "", "de"},
		{"fixed, request auto", "de", "auto", "de"},
	} {
		ts := serve(t, &fixedEngine{}, tc.server)
		if resp, out := convertWithLanguage(t, ts.URL, tc.field, tc.field != ""); resp.StatusCode != 200 || out["language"] != tc.want {
			t.Errorf("%s: status %d, language %v, want %q", tc.name, resp.StatusCode, out["language"], tc.want)
		}
	}
}
