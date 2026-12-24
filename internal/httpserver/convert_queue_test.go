package httpserver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// gateEngine transcribes until its gate opens, whatever the context says.
type gateEngine struct {
	fakeEngine
	entered chan struct{}
	gate    chan struct{}
}

func newGateEngine() *gateEngine {
	return &gateEngine{entered: make(chan struct{}, 16), gate: make(chan struct{})}
}

func (g *gateEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	g.entered <- struct{}{}
	<-g.gate
	return []core.Segment{{End: time.Second, Text: "hello"}}, nil
}

func gateServer(t *testing.T, g *gateEngine) (*Server, string) {
	t.Helper()
	s := New(func() (core.Transcriber, error) { return g, nil }, "", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return make([]int16, 16000), nil })
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts.URL
}

// form builds a /convert body of name/value fields and, for "file", content.
func form(t *testing.T, url, filename string, content []byte, fields ...[2]string) *http.Request {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	if filename != "" {
		fw, _ := mw.CreateFormFile("file", filename)
		_, _ = fw.Write(content)
	}
	for _, f := range fields {
		_ = mw.WriteField(f[0], f[1])
	}
	mw.Close()
	r, err := http.NewRequest(http.MethodPost, url+"/convert", &b)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func send(t *testing.T, r *http.Request) (int, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A long /convert must not hold up a /live handshake, and a request that waits
// for its turn is released when its client leaves.
func TestConvertInProgressBlocksNobodyElse(t *testing.T) {
	g := newGateEngine()
	s, url := gateServer(t, g)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if code, body := send(t, form(t, url, "a.wav", nil)); code != http.StatusOK {
			t.Errorf("first convert: %d %s", code, body)
		}
	}()
	<-g.entered

	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	_, resp, err := d.Dial("ws"+strings.TrimPrefix(url, "http")+"/live", nil)
	if resp == nil {
		t.Errorf("/live while a file is transcribed: %v", err)
	} else if resp.StatusCode != http.StatusNotImplemented { // the fake engine cannot stream
		t.Errorf("/live: %d", resp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		r := form(t, "http://127.0.0.1", "b.wav", nil).WithContext(ctx)
		s.Handler().ServeHTTP(w, r)
		close(done)
	}()
	select {
	case <-done:
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
			t.Errorf("queued request: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
		}
	case <-time.After(5 * time.Second):
		t.Error("a queued request outlived its client")
	}
	close(g.gate)
	wg.Wait()
}

// An engine that answers a stopped run with a part of the text must not make
// that part look like the whole.
func TestConvertPartialResultAfterDeadlineIsAnError(t *testing.T) {
	g := newGateEngine()
	s, _ := gateServer(t, g)
	ctx, cancel := context.WithCancel(context.Background())
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.Handler().ServeHTTP(w, form(t, "http://127.0.0.1", "a.wav", nil).WithContext(ctx))
		close(done)
	}()
	<-g.entered
	cancel()
	close(g.gate)
	<-done
	if w.Code == http.StatusOK {
		t.Errorf("answered 200: %s", w.Body)
	}
}

// The refiner path holds only a few decoded recordings at a time; the others
// wait and still get their answer.
func TestRefinerPathBoundsParallelDecodes(t *testing.T) {
	var cur, peak atomic.Int64
	s := New(nil, "", 0)
	s.SetRefiner(decodeRefiner{})
	s.SetDecoder(func(context.Context, string) ([]int16, error) {
		n := cur.Add(1)
		defer cur.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		return make([]int16, 16000), nil // silence
	})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, body := send(t, form(t, ts.URL, "a.wav", nil)); code != http.StatusUnprocessableEntity {
				t.Errorf("%d %s, want 422 (no speech)", code, body)
			}
		}()
	}
	wg.Wait()
	if p := peak.Load(); p > maxRefineConverts {
		t.Errorf("%d recordings decoded at once, want at most %d", p, maxRefineConverts)
	}
}

// A web page of another site can post a form to a local port without asking;
// without a token only its Origin gives it away.
func TestForeignOriginIsRefusedWithoutToken(t *testing.T) {
	for _, tc := range []struct {
		origin, token string
		want          int
	}{
		{"https://evil.example", "", http.StatusForbidden},
		{"null", "", http.StatusForbidden},
		{"http://localhost:8080", "", http.StatusOK},
		{"", "", http.StatusOK}, // the gleann host and other native clients
		{"https://app.example", "tok", http.StatusOK},
	} {
		s := New(func() (core.Transcriber, error) {
			return &fakeEngine{segs: []core.Segment{{End: time.Second, Text: "hello"}}}, nil
		}, "", 0)
		s.SetDecoder(func(context.Context, string) ([]int16, error) { return nil, nil })
		if err := s.SetListen("", tc.token, 0); err != nil {
			t.Fatal(err)
		}
		r := form(t, "http://127.0.0.1", "a.wav", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("Origin %q, token %q: %d %s, want %d", tc.origin, tc.token, w.Code, w.Body, tc.want)
		}
	}
}

// A large upload exists once on disk, in the staging directory the shutdown
// and the start-up sweep clean.
func TestUploadIsStagedOnlyOnce(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	oldRoot := uploadRoot
	uploadRoot = filepath.Join(t.TempDir(), "staging")
	t.Cleanup(func() { uploadRoot = oldRoot })
	g := newGateEngine()
	s, url := gateServer(t, g)
	content := bytes.Repeat([]byte("0123456789abcdef"), 40<<20/16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		send(t, form(t, url, "big.wav", content))
	}()
	<-g.entered
	if es, _ := os.ReadDir(tmp); len(es) != 0 {
		t.Errorf("spooled outside the staging directory: %v", es)
	}
	files, _ := filepath.Glob(filepath.Join(s.uploadDir(), uploadPrefix+"*.wav"))
	if len(files) != 1 {
		t.Fatalf("staged files: %v", files)
	}
	if b, _ := os.ReadFile(files[0]); !bytes.Equal(b, content) {
		t.Errorf("staged %d bytes, want the %d sent", len(b), len(content))
	}
	close(g.gate)
	<-done
	if es, _ := os.ReadDir(s.uploadDir()); len(es) != 0 {
		t.Errorf("left behind: %v", es)
	}
}

func TestReceiveUploadErrorsAndFields(t *testing.T) {
	oldRoot := uploadRoot
	uploadRoot = filepath.Join(t.TempDir(), "staging")
	t.Cleanup(func() { uploadRoot = oldRoot })
	s := New(func() (core.Transcriber, error) {
		return &fakeEngine{segs: []core.Segment{{End: time.Second, Text: "hello"}}}, nil
	}, "", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return nil, nil })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	// The answer reaches a client that is still sending a large body.
	big := make([]byte, 8<<20)
	if code, body := send(t, form(t, ts.URL, "a.txt", big)); code != http.StatusUnsupportedMediaType {
		t.Errorf("unsupported type: %d %s", code, body)
	}
	if code, body := send(t, form(t, ts.URL, "", nil, [2]string{"language", "tr"})); code != http.StatusBadRequest || !strings.Contains(body, "missing 'file'") {
		t.Errorf("no file: %d %s", code, body)
	}
	r := form(t, ts.URL, "a.wav", nil)
	r.Header.Set("Content-Type", "text/plain")
	if code, body := send(t, r); code != http.StatusBadRequest {
		t.Errorf("not multipart: %d %s", code, body)
	}
	// A field counts after the file as well as in the URL, which wins.
	if code, body := send(t, form(t, ts.URL, "a.wav", nil, [2]string{"language", "??"})); code != http.StatusBadRequest || !strings.Contains(body, "invalid language") {
		t.Errorf("field after the file: %d %s", code, body)
	}
	r = form(t, ts.URL, "a.wav", nil, [2]string{"language", "??"})
	r.URL.RawQuery = "language=tr"
	if code, body := send(t, r); code != http.StatusOK {
		t.Errorf("query: %d %s", code, body)
	}
	if es, _ := os.ReadDir(s.uploadDir()); len(es) != 0 {
		t.Errorf("left behind: %v", es)
	}
}

type undecodableEngine struct{ fakeEngine }

func (undecodableEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	return nil, fmt.Errorf("whisper: %w: it has no audio track", core.ErrUndecodable)
}

// A file without usable audio is the file's fault (422), not a failing plugin.
func TestConvertUndecodableFileIs422(t *testing.T) {
	s := New(func() (core.Transcriber, error) { return &undecodableEngine{}, nil }, "", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return make([]int16, 16000), nil })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	code, body := send(t, form(t, ts.URL, "a.wav", nil))
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "no audio track") {
		t.Errorf("%d %s, want 422 with the reason", code, body)
	}
}
