package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// remoteKeys are the settings that decide where audio and the API key are
// sent. Without an access token any local process can reach /settings, so
// these are not editable over HTTP then (the TUI and sound.json still are).
var remoteKeys = []string{"remote_url", "remote_api_key"}

// touches reports whether values names key, ignoring case.
func touches(values map[string]any, key string) bool {
	for k := range values {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// handleSettings serves the generic settings form (GET/PUT /settings, see
// github.com/tevfik/gleann/modules/settings) for config.Settings, so a client
// such as the gleann web UI edits the same fields as the TUI.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	h := config.Settings().Handler(s.authorizedConfig)
	if r.Method != http.MethodPut {
		h.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "settings body too large")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	// Decode exactly as the settings module does (json.Decoder, first value
	// only), so the guard and the handler cannot disagree about the body. A
	// body that does not parse is refused here, before anything is saved.
	var req struct {
		Values map[string]any `json:"values"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil || len(req.Values) == 0 {
		writeError(w, http.StatusBadRequest, `body must be {"values":{...}} with at least one value`)
		return
	}

	if !s.hasToken() && s.authorizedConfig(r) {
		for _, k := range remoteKeys {
			if touches(req.Values, k) {
				writeError(w, http.StatusForbidden,
					"the remote server settings can only be changed over HTTP when the plugin runs with an access token (--token or GLEANN_SOUND_TOKEN); use 'gleann-plugin-sound tui' or edit ~/.gleann/sound.json")
				return
			}
		}
	}

	var before string
	if c := config.Load(); c != nil {
		before = c.RemoteAPIKey
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	out := rec.Body.Bytes()
	if rec.Code == http.StatusOK && before != "" {
		if c := config.Load(); c != nil && c.RemoteAPIKey == "" {
			if !touches(req.Values, "remote_api_key") {
				var m map[string]any
				if json.Unmarshal(out, &m) == nil {
					m["notice"] = "the remote server URL changed, so the stored API key was cleared; set it again for the new server"
					if b, err := json.Marshal(m); err == nil {
						out = append(b, '\n')
					}
				}
			}
		}
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(out)
}
