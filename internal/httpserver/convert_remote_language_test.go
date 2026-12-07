package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// langFake is an OpenAI-compatible server that records the language it was
// sent. A request without language answers with the language it detected.
type langFake struct {
	mu          sync.Mutex
	calls       []string
	detected    string
	unsupported string
	jsonOnly    bool // plain json answers carry no language (OpenAI, whisper.cpp)
}

func (f *langFake) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(32 << 20)
	lang := r.FormValue("language")
	f.mu.Lock()
	f.calls = append(f.calls, lang+"/"+r.FormValue("response_format"))
	f.mu.Unlock()
	if lang != "" && lang == f.unsupported {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"code":"unsupported_language","message":"nope"}}`)
		return
	}
	used := lang
	if used == "" {
		used = f.detected
	}
	out := map[string]string{"text": "said in " + used}
	if !f.jsonOnly || r.FormValue("response_format") == "verbose_json" {
		out["language"] = used
	}
	_ = json.NewEncoder(w).Encode(out)
}

func convertLang(t *testing.T, f *langFake, serverLang, field string) (int, map[string]any) {
	t.Helper()
	isolateHome(t)
	fake := httptest.NewServer(http.HandlerFunc(f.handler))
	defer fake.Close()
	s := New(func() (core.Transcriber, error) {
		return remote.New(remote.Options{URL: fake.URL, Model: "m"})
	}, serverLang, 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoTestVoices(), nil })
	ts := httptest.NewServer(s.Handler())
	defer func() { ts.Close(); s.Close() }()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "talk.wav")
	_, _ = fw.Write([]byte("not audio, the decoder is replaced"))
	if field != "" {
		_ = mw.WriteField("language", field)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/convert", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"raw": string(raw)}
	}
	return resp.StatusCode, out
}

func TestConvertForwardsTheRequestLanguageToTheRemoteServer(t *testing.T) {
	f := &langFake{}
	code, out := convertLang(t, f, "en", "turkish")
	if code != 200 || out["language"] != "tr" {
		t.Fatalf("%d %v", code, out)
	}
	for _, c := range f.calls {
		if c != "tr/json" {
			t.Errorf("calls %v", f.calls)
		}
	}
}

func TestConvertDetectsAmongCandidatesOnTheRemoteServer(t *testing.T) {
	for det, want := range map[string]string{"en": "en", "de": "tr"} {
		f := &langFake{detected: det}
		code, out := convertLang(t, f, "", "tr,en")
		if code != 200 || out["language"] != want {
			t.Fatalf("detected %s: %d %v", det, code, out)
		}
		if f.calls[0] != "/verbose_json" {
			t.Errorf("detected %s: first call %q", det, f.calls[0])
		}
		for _, c := range f.calls[1:] {
			if c != want+"/json" {
				t.Errorf("detected %s: calls %v", det, f.calls)
			}
		}
	}
}

func TestConvertWithoutFieldUsesTheServerLanguageAndAutoLeavesItToTheServer(t *testing.T) {
	f := &langFake{detected: "fr"}
	_, out := convertLang(t, f, "de", "")
	if out["language"] != "de" || f.calls[0] != "de/json" {
		t.Errorf("no field: %v %v", out["language"], f.calls)
	}
	f = &langFake{detected: "fr"}
	_, out = convertLang(t, f, "de", "auto")
	if out["language"] != "fr" || f.calls[0] != "/json" {
		t.Errorf("auto: %v %v", out["language"], f.calls)
	}
}

func TestConvertUnsupportedRemoteLanguageIsA400NamingIt(t *testing.T) {
	f := &langFake{unsupported: "xq"}
	code, out := convertLang(t, f, "", "xq")
	if code != 400 || !strings.Contains(fmt.Sprint(out), `"xq"`) {
		t.Fatalf("%d %v", code, out)
	}
}

func TestConvertAutoWithAJSONOnlyServerReportsNoLanguage(t *testing.T) {
	f := &langFake{detected: "fr", jsonOnly: true}
	code, out := convertLang(t, f, "de", "auto") // the plugin's own "de" is not in force
	if code != 200 || out["language"] != "" {
		t.Fatalf("%d %v", code, out["language"])
	}
}

func TestConvertListFromTheServerSettingNeedsNoField(t *testing.T) {
	f := &langFake{detected: "en"}
	code, out := convertLang(t, f, "tr,en", "")
	if code != 200 || out["language"] != "en" || f.calls[0] != "/verbose_json" {
		t.Fatalf("%d %v %v", code, out["language"], f.calls)
	}
}

func TestConvertUnsupportedConfiguredLanguageIsNotTheCallersFault(t *testing.T) {
	f := &langFake{unsupported: "xq"}
	code, out := convertLang(t, f, "xq", "")
	if code != 500 || !strings.Contains(fmt.Sprint(out), "configured language") {
		t.Fatalf("%d %v", code, out)
	}
}

// /live?lang=tr,en reaches the remote engine: the first utterance with enough
// speech decides and its answer is the final text.
func TestLiveListLanguageThroughTheRemoteEngine(t *testing.T) {
	isolateHome(t)
	f := &langFake{detected: "en"}
	fake := httptest.NewServer(http.HandlerFunc(f.handler))
	defer fake.Close()
	s := New(func() (core.Transcriber, error) {
		return remote.New(remote.Options{URL: fake.URL, Model: "m"})
	}, "de", 0)
	if err := s.SetListen("127.0.0.1", "", 2); err != nil {
		t.Fatal(err)
	}
	s.SetVADFactory(func() (core.VADProvider, func()) { return loudVAD{}, func() {} })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	c, _, err := dial(t, ts, "?lang=tr,en")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var ready liveMsg
	if err := c.ReadJSON(&ready); err != nil || ready.Type != "ready" {
		t.Fatalf("ready %+v %v", ready, err)
	}
	loud := make([]byte, 100*16*2)
	for i := 0; i < len(loud); i += 4 {
		loud[i], loud[i+1], loud[i+2], loud[i+3] = 0x88, 0x13, 0x78, 0xEC // +5000, -5000
	}
	for i := 0; i < 4000; i += 100 {
		_ = c.WriteMessage(websocket.BinaryMessage, loud)
	}
	for i := 0; i < 1200; i += 100 {
		_ = c.WriteMessage(websocket.BinaryMessage, make([]byte, 100*16*2))
	}
	_ = c.WriteJSON(liveMsg{Type: "end"})
	var final liveMsg
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		var m liveMsg
		if err := c.ReadJSON(&m); err != nil {
			t.Fatalf("read: %v", err)
		}
		if m.Type == "final" {
			final = m
		}
		if m.Type == "done" {
			break
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if final.Text != "said in en" || len(f.calls) != 1 || f.calls[0] != "/verbose_json" {
		t.Errorf("final %+v, calls %v", final, f.calls)
	}
}
