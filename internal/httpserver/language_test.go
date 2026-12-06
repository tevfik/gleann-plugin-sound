package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// langEngine records the language the engine had at each transcription.
type langEngine struct {
	mu   sync.Mutex
	lang string
	seen []string
}

func (e *langEngine) TranscribeStream(context.Context, []int16) (string, error) { return "", nil }
func (e *langEngine) TranscribeStreamSegments(context.Context, []int16) ([]core.Segment, error) {
	return nil, nil
}
func (e *langEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	e.mu.Lock()
	e.seen = append(e.seen, e.lang)
	e.mu.Unlock()
	return []core.Segment{{Start: 0, End: time.Second, Text: "merhaba"}}, nil
}
func (e *langEngine) SetLanguage(l string) { e.mu.Lock(); e.lang = l; e.mu.Unlock() }
func (e *langEngine) Close() error         { return nil }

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
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestConvertLanguageFieldOverridesPerRequest(t *testing.T) {
	eng := &langEngine{}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "", 0)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	for _, tc := range []struct {
		lang    string
		set     bool
		wantEng string
		wantOut string
	}{
		{"tr", true, "tr", "tr"},
		{"", false, "", ""},
		{"auto", true, "", ""},
		{"PT-br", true, "pt-br", "pt-br"},
	} {
		eng.mu.Lock()
		eng.seen = nil
		eng.mu.Unlock()
		resp, out := convertWithLanguage(t, ts.URL, tc.lang, tc.set)
		if resp.StatusCode != 200 {
			t.Fatalf("%q: status %d", tc.lang, resp.StatusCode)
		}
		if len(eng.seen) != 1 || eng.seen[0] != tc.wantEng {
			t.Errorf("%q: engine language %v, want %q", tc.lang, eng.seen, tc.wantEng)
		}
		if got, _ := out["language"].(string); got != tc.wantOut {
			t.Errorf("%q: response language %q, want %q", tc.lang, got, tc.wantOut)
		}
	}
	// The override does not stick: the engine is back on the server language.
	if eng.lang != "" {
		t.Errorf("engine language after requests = %q, want the server's (empty)", eng.lang)
	}
}

func TestConvertLanguageFieldFallsBackToServerLanguage(t *testing.T) {
	eng := &langEngine{}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "de", 0)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	if _, out := convertWithLanguage(t, ts.URL, "tr", true); out["language"] != "tr" {
		t.Errorf("override: %v", out["language"])
	}
	if _, out := convertWithLanguage(t, ts.URL, "", false); out["language"] != "de" {
		t.Errorf("no field: %v", out["language"])
	}
	if eng.seen[1] != "de" {
		t.Errorf("second request ran with %q, want the server's de", eng.seen[1])
	}
}

func TestConvertLanguageFieldRejectsGarbage(t *testing.T) {
	s := New(func() (core.Transcriber, error) { return &langEngine{}, nil }, "", 0)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	for _, bad := range []string{"tr;rm", "../x", "waytoolonglanguagecode", "t r"} {
		if resp, _ := convertWithLanguage(t, ts.URL, bad, true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: status %d, want 400", bad, resp.StatusCode)
		}
	}
}
