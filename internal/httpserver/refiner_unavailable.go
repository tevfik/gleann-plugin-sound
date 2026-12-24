package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// S2: the refiner supervises its own sidecar. While that sidecar is being
// restarted (or has been given up on) /convert is temporarily unable to
// transcribe: that is the plugin's state, not a fault in the upload, so it is
// answered 503 with Retry-After, in the same JSON shape as the
// dependency_missing refusal.

// refinerRetryAfter is the seconds the refiner's supervision wants the client
// to wait, falling back to core.RetryAfter for a refiner that cannot say.
func (s *Server) refinerRetryAfter() int {
	if h, ok := s.refiner.(core.RefinerHealth); ok && h.RetryAfter() > 0 {
		return h.RetryAfter()
	}
	return core.RetryAfter
}

// writeRefinerUnavailable answers 503 + Retry-After with code
// "refiner_unavailable".
func writeRefinerUnavailable(w http.ResponseWriter, msg string, secs int) {
	writeUnavailable(w, "refiner_unavailable", msg, secs)
}

// writeUnavailable answers 503 + Retry-After with a machine-readable code.
func writeUnavailable(w http.ResponseWriter, code, msg string, secs int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":       msg,
		"code":        code,
		"retry_after": secs,
	})
}

// remoteBusy answers a /convert whose remote server stayed busy, with the wait
// that server asked for, and reports whether err was that. A 500 would blame
// the plugin; gleann takes a 503 for temporary and passes the wait on.
func remoteBusy(w http.ResponseWriter, err error) bool {
	var busy *remote.BusyError
	if !errors.As(err, &busy) {
		return false
	}
	writeUnavailable(w, "remote_busy", fmt.Sprintf("the transcription server is busy: %v", err), busy.RetryAfter)
	return true
}

// refinerRefused answers a /convert that the refiner's supervision turned
// away (its process died and the replacement is not ready). It reports
// whether err was such a refusal.
func (s *Server) refinerRefused(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, core.ErrRefinerUnavailable) {
		return false
	}
	secs := s.refinerRetryAfter()
	if h, ok := s.refiner.(core.RefinerHealth); ok && h.Status() == "down" {
		writeRefinerUnavailable(w, fmt.Sprintf("transcription failed: %v; the refiner is down, restart the plugin to recover", err), secs)
		return true
	}
	writeRefinerUnavailable(w, fmt.Sprintf("transcription failed: %v; retry in %d s", err, secs), secs)
	return true
}

// refinerDownNow answers a /convert whose refiner has given up restarting,
// before the upload is decoded (down is terminal: only a plugin restart
// recovers, hence the long Retry-After), so no CPU is spent on a recording that cannot
// be transcribed. It reports whether it answered.
func (s *Server) refinerDownNow(w http.ResponseWriter) bool {
	h, ok := s.refiner.(core.RefinerHealth)
	if !ok || strings.TrimSpace(h.Status()) != "down" {
		return false
	}
	secs := s.refinerRetryAfter()
	writeRefinerUnavailable(w, "asr refiner is down and is not restarting; restart the plugin to recover", secs)
	return true
}
