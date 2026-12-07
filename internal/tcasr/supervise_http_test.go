package tcasr

// A real /convert against the supervised refiner while it is idle: the
// request wakes the helper, waits for it and answers normally; a failed wake
// answers 503 + Retry-After and shows on /health. The upload is decoded by a
// stub, so no ffmpeg is needed.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
)

// speechPCM is silence, a loud burst and silence again, enough for the
// energy detector (which calibrates on the first frame) to find one utterance
// of more than half a second.
func speechPCM() []int16 {
	pcm := make([]int16, 16000*4)
	x := uint32(1)
	for i := 16000 / 2; i < 16000*2; i++ {
		x = x*1664525 + 1013904223
		pcm[i] = int16(int32(x>>16)%16000 - 8000)
	}
	return pcm
}

func convertHTTP(t *testing.T, url string) (int, http.Header, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "a.wav")
	_, _ = fw.Write([]byte("not really audio; the decoder is a stub"))
	mw.Close()
	req, _ := http.NewRequest("POST", url+"/convert", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(raw)
}

func refinerOnHealth(t *testing.T, url string) (status, refiner string) {
	t.Helper()
	resp, err := http.Get(url + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	status, _ = m["status"].(string)
	refiner, _ = m["refiner"].(string)
	return
}

func TestConvertWhileRefinerIdle(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // nothing of the real home is read
	r, _ := newCountingRefiner(t, false)
	fastSup(r.sup)
	toIdle(t, r)
	var spawns atomic.Int64
	var failing atomic.Bool
	setSpawnHook(r, func(s *supervisor) (*helper, error) {
		spawns.Add(1)
		time.Sleep(200 * time.Millisecond) // the model load
		if failing.Load() {
			return nil, errTestSpawn
		}
		return startHelper(s.mode, s.model, s.lang, s.attRight)
	})
	r.mu.Lock()
	r.retryWindow = 50 * time.Millisecond // shorter than the load: the wake must not use it
	r.mu.Unlock()

	s := httpserver.New(func() (core.Transcriber, error) { return nil, io.EOF }, "en", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return speechPCM(), nil })
	s.SetRefiner(r)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	defer s.Close()

	if st, ref := refinerOnHealth(t, ts.URL); st != "ok" || ref != "idle" {
		t.Fatalf("/health while idle: status %q refiner %q, want ok and idle", st, ref)
	}
	// The request wakes the helper, waits for the load and answers normally.
	code, _, body := convertHTTP(t, ts.URL)
	if code != http.StatusOK {
		t.Fatalf("/convert while idle: %d %s", code, body)
	}
	if !strings.Contains(body, "ok") {
		t.Errorf("/convert body has no refined text: %s", body)
	}
	if n := spawns.Load(); n != 1 {
		t.Errorf("%d spawns for one request, want 1", n)
	}
	if st, ref := refinerOnHealth(t, ts.URL); st != "ok" || ref != "up" {
		t.Errorf("/health after the wake: status %q refiner %q, want ok and up", st, ref)
	}

	// Idle again; this time the wake fails.
	toIdle(t, r)
	failing.Store(true)
	code, hdr, body := convertHTTP(t, ts.URL)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("/convert with a failing wake: %d %s, want 503", code, body)
	}
	if ra, _ := strconv.Atoi(hdr.Get("Retry-After")); ra < 1 {
		t.Errorf("Retry-After = %q, want a back-off in seconds", hdr.Get("Retry-After"))
	}
	if st, ref := refinerOnHealth(t, ts.URL); st != "ok" || ref != "idle-failed" {
		t.Errorf("/health after a failed wake: status %q refiner %q, want ok and idle-failed", st, ref)
	}
	before := spawns.Load()
	if code, _, _ := convertHTTP(t, ts.URL); code != http.StatusServiceUnavailable {
		t.Errorf("/convert inside the back-off: %d, want 503", code)
	}
	if n := spawns.Load(); n != before {
		t.Errorf("a refused request loaded the model again (%d -> %d spawns)", before, n)
	}
}
