package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// twoBursts is 1 s of silence, 2 s of sound, a 1.2 s pause, 2 s of sound and
// 1 s of silence (16 kHz mono).
func twoBursts() []int16 {
	pcm := make([]int16, int(7.2*16000))
	for i := range pcm {
		sec := float64(i) / 16000
		if (sec >= 1 && sec < 3) || (sec >= 4.2 && sec < 6.2) {
			a := int16(8000)
			if i%2 == 0 {
				a = -a
			}
			pcm[i] = a
		}
	}
	return pcm
}

// SetPieces decides /convert's pieces for the openai backend too: the 1.2 s
// pause splits with the default 0.7 s, and not with 2 s.
func TestConvertPiecesWithTheRemoteEngine(t *testing.T) {
	isolateHome(t)
	for _, tc := range []struct {
		name   string
		pause  time.Duration
		pieces int
	}{{"default", 0, 2}, {"2 s", 2 * time.Second, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			requests := 0
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests++
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]string{"text": "words"})
			}))
			defer fake.Close()
			factory := func() (core.Transcriber, error) {
				return remote.New(remote.Options{URL: fake.URL, Model: "m"})
			}
			s := New(factory, "tr", 0)
			defer s.Close()
			s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoBursts(), nil })
			if tc.pause > 0 {
				s.SetPieces(tc.pause, 0)
			}
			ts := httptest.NewServer(s.Handler())
			defer ts.Close()
			resp := uploadNamed(t, ts.URL, "talk.wav", []byte("not audio, the decoder is replaced"), "")
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode /convert response: %v", err)
			}
			em, ok := body["elapsed_ms"].(map[string]any)
			if !ok || em["total"] == nil || em["decode"] == nil || em["transcribe"] == nil {
				t.Fatalf("missing elapsed_ms breakdown in /convert response: %v", body)
			}
			mu.Lock()
			defer mu.Unlock()
			if requests != tc.pieces {
				t.Errorf("%d requests to the recognizer, want %d", requests, tc.pieces)
			}
		})
	}
}
