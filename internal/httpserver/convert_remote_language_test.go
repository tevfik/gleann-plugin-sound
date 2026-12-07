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
	_ = json.NewEncoder(w).Encode(map[string]string{"text": "said in " + used, "language": used})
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
