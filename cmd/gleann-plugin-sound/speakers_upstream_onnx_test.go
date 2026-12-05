//go:build onnx

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestUpstreamSpeakerPin reports whether the voice-print model download still
// has the pinned sha256 (it streams ~40 MB and stores nothing):
//
//	GLEANN_SOUND_CHECK_UPSTREAM=1 go test -tags onnx ./cmd/gleann-plugin-sound -run TestUpstreamSpeakerPin -v
func TestUpstreamSpeakerPin(t *testing.T) {
	if os.Getenv("GLEANN_SOUND_CHECK_UPSTREAM") == "" {
		t.Skip("set GLEANN_SOUND_CHECK_UPSTREAM=1 to query upstream (network)")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Get(speakerModelURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d for %s", resp.StatusCode, speakerModelURL)
	}
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		t.Fatal(err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	status := "same"
	if got != speakerModelSHA256 {
		status = "FILE CHANGED"
	}
	t.Logf("titanet-small  pinned %s  upstream %s  %s  (%s)", speakerModelSHA256[:12], got[:12], status, speakerModelURL)
}
