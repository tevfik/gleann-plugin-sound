package httpserver

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
	"github.com/tevfik/gleann/modules/settings"
)

// settingsServer runs the handler with HOME pointing at a scratch directory
// holding a sound.json, so tests never touch the user's real settings.
func settingsServer(t *testing.T, token string) (*httptest.Server, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	model := filepath.Join(home, "model.gguf")
	_ = os.WriteFile(model, []byte("x"), 0o644)
	if err := config.Save(&config.Config{
		DefaultModel: model, Language: "tr", Backend: "tc", Hotkey: "ctrl+shift+space",
		Completed: true, InstallPath: "/keep/me",
		Models: []config.ModelEntry{{Name: "m", Path: model, Size: "1 B"}},
	}); err != nil {
		t.Fatal(err)
	}
	s := New(func() (core.Transcriber, error) { return &fakeEngine{}, nil }, "tr", 0)
	if token != "" {
		s.token = token
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, model
}

func put(t *testing.T, url string, values map[string]any, ct string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"values": values})
	req, _ := http.NewRequest(http.MethodPut, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", ct)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestSettingsGetDescribesFormWithCurrentValues(t *testing.T) {
	ts, model := settingsServer(t, "")
	resp, err := http.Get(ts.URL + "/settings")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET: %v %v", resp, err)
	}
	var got struct {
		SchemaVersion int `json:"schema_version"`
		Fields        []struct {
			Key, Type string
			Value     any
			Options   []settings.Option
		}
	}
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got.SchemaVersion != settings.SchemaVersion {
		t.Errorf("schema_version = %d", got.SchemaVersion)
	}
	byKey := map[string]int{}
	for i, f := range got.Fields {
		byKey[f.Key] = i
	}
	for _, k := range []string{"language", "backend", "default_model", "refine_model", "speaker_threshold"} {
		if _, ok := byKey[k]; !ok {
			t.Errorf("missing field %s", k)
		}
	}
	for _, k := range []string{"audio_source", "hotkey", "output_dir", "dictate_speaker_match"} {
		if _, ok := byKey[k]; ok != buildinfo.Desktop {
			t.Errorf("field %s offered: %v, desktop build: %v", k, ok, buildinfo.Desktop)
		}
	}
	if v := got.Fields[byKey["language"]].Value; v != "tr" {
		t.Errorf("language value = %v", v)
	}
	if v := got.Fields[byKey["default_model"]]; v.Value != model || len(v.Options) != 1 {
		t.Errorf("default_model = %+v", v)
	}
}

func TestSettingsPutSavesAndKeepsOtherConfig(t *testing.T) {
	ts, _ := settingsServer(t, "")
	values, hotkey := map[string]any{"language": "en", "backend": "tc", "speaker_threshold": 0.5}, "ctrl+shift+space"
	if buildinfo.Desktop {
		values["hotkey"], values["audio_source"], hotkey = "Ctrl+Alt+K", "mic", "ctrl+alt+k"
	}
	resp := put(t, ts.URL+"/settings", values, "application/json")
	if resp.StatusCode != 200 {
		t.Fatalf("PUT status %d", resp.StatusCode)
	}
	var out struct {
		Saved           []string
		RestartRequired bool `json:"restart_required"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if len(out.Saved) != len(values) || !out.RestartRequired {
		t.Errorf("response = %+v", out)
	}
	cfg := config.Load()
	// tc and mic are the defaults, stored as "" so a later default applies.
	if cfg.Language != "en" || cfg.Backend != "" || cfg.Hotkey != hotkey || cfg.AudioSource != "" || cfg.SpeakerThreshold != 0.5 {
		t.Errorf("config not updated: %+v", cfg)
	}
	if cfg.InstallPath != "/keep/me" || !cfg.Completed || len(cfg.Models) != 1 {
		t.Errorf("unrelated config was lost: %+v", cfg)
	}
}

func TestSettingsPutRejectsBadValuesAtomically(t *testing.T) {
	ts, _ := settingsServer(t, "")
	resp := put(t, ts.URL+"/settings", map[string]any{
		"language": "en", // valid, but must not be saved alongside the invalid ones
		"backend":  "magic", "default_model": "/no/such/file", "hotkey": "Ctrl + !", "speaker_threshold": 7, "bogus": "x",
	}, "application/json")
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422", resp.StatusCode)
	}
	var out struct{ Errors map[string]string }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	for _, k := range []string{"backend", "default_model", "hotkey", "speaker_threshold", "bogus"} {
		if out.Errors[k] == "" {
			t.Errorf("no error for %s: %v", k, out.Errors)
		}
	}
	if cfg := config.Load(); cfg.Language != "tr" || cfg.Backend != "tc" {
		t.Errorf("a rejected request changed the config: %+v", cfg)
	}
}

func TestSettingsRequiresJSONAndToken(t *testing.T) {
	ts, _ := settingsServer(t, "s3cret")
	if r, _ := http.Get(ts.URL + "/settings"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET without token = %d", r.StatusCode)
	}
	// The query token is for /live only.
	if r, _ := http.Get(ts.URL + "/settings?token=s3cret"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET with ?token= = %d, want 401", r.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/settings", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != 200 {
		t.Errorf("GET with token = %v %v", r, err)
	}
	b, _ := json.Marshal(map[string]any{"values": map[string]any{"language": "en"}})
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/settings", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer s3cret")
	req.Header.Set("Content-Type", "text/plain")
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("PUT as text/plain = %v %v", r, err)
	}
	if r := put(t, ts.URL+"/settings", map[string]any{"language": "en"}, "application/json"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("PUT without token = %d", r.StatusCode)
	}
	if cfg := config.Load(); cfg.Language != "tr" {
		t.Error("unauthorised requests must not change anything")
	}
}

func TestInfoAdvertisesSettings(t *testing.T) {
	ts, _ := settingsServer(t, "")
	resp, _ := http.Get(ts.URL + "/info")
	b := new(strings.Builder)
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	_ = b
	if s, ok := m["settings"].(map[string]any); !ok || s["path"] != "/settings" {
		t.Errorf("info = %v", m)
	}
}

func putAuth(t *testing.T, url, token string, values map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"values": values})
	req, _ := http.NewRequest(http.MethodPut, url+"/settings", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func seedRemote(t *testing.T) {
	t.Helper()
	c := config.Load()
	c.Backend, c.RemoteURL, c.RemoteModel, c.RemoteAPIKey = "openai", "http://h:8000", "m", "sekret"
	if err := config.Save(c); err != nil {
		t.Fatal(err)
	}
}

// Without a token any local process can reach /settings; it must not be able
// to repoint the engine (and so the key and the audio).
func TestRemoteSettingsNeedATokenOverHTTP(t *testing.T) {
	ts, _ := settingsServer(t, "")
	seedRemote(t)
	for _, vals := range []map[string]any{
		{"remote_url": "http://127.0.0.1:9999"},
		{"remote_api_key": "x"},
		{"remote_model": "m2", "remote_url": "http://h:8000"},
	} {
		if code, _ := putAuth(t, ts.URL, "", vals); code != http.StatusForbidden {
			t.Errorf("%v: status %d, want 403", vals, code)
		}
	}
	if c := config.Load(); c.RemoteURL != "http://h:8000" || c.RemoteAPIKey != "sekret" {
		t.Errorf("settings changed: %+v", c)
	}
	// Other settings stay editable without a token, as before.
	if code, _ := putAuth(t, ts.URL, "", map[string]any{"language": "en"}); code != 200 {
		t.Errorf("language: status %d", code)
	}
	if code, _ := putAuth(t, ts.URL, "", map[string]any{"remote_model": "m2"}); code != 200 {
		t.Errorf("remote_model: status %d", code)
	}
}

func TestChangingRemoteURLWithATokenClearsTheKeyAndSaysSo(t *testing.T) {
	ts, _ := settingsServer(t, "tok")
	seedRemote(t)
	code, out := putAuth(t, ts.URL, "tok", map[string]any{"remote_url": "http://other:1"})
	if code != 200 || out["notice"] == nil || config.Load().RemoteAPIKey != "" {
		t.Fatalf("status %d, %v, key %q", code, out, config.Load().RemoteAPIKey)
	}
	seedRemote(t)
	code, out = putAuth(t, ts.URL, "tok", map[string]any{"remote_url": "HTTP://h:8000/v1/"})
	if code != 200 || out["notice"] != nil || config.Load().RemoteAPIKey != "sekret" {
		t.Fatalf("cosmetic edit: status %d, %v, key %q", code, out, config.Load().RemoteAPIKey)
	}
	seedRemote(t)
	code, _ = putAuth(t, ts.URL, "tok", map[string]any{"remote_url": "http://other:1", "remote_api_key": "fresh"})
	if code != 200 || config.Load().RemoteAPIKey != "fresh" {
		t.Fatalf("new url with new key: status %d, key %q", code, config.Load().RemoteAPIKey)
	}
}

// /convert through the real engine: duration cap and corrections still apply.
func TestConvertWithTheRemoteEngine(t *testing.T) {
	isolateHome(t)
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"text":"merhaba gılan"}`)
	}))
	defer fake.Close()
	factory := func() (core.Transcriber, error) {
		return remote.New(remote.Options{URL: fake.URL, Model: "m"})
	}
	s := New(factory, "tr", 0)
	s.SetCorrector(core.NewCorrector(map[string]string{"gılan": "gleann"}))
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp := uploadNamed(t, ts.URL, "talk.wav", noiseWAV(3), "")
	defer resp.Body.Close()
	var got struct{ Text string }
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if resp.StatusCode != 200 || got.Text != "merhaba gleann" {
		t.Fatalf("status %d, text %q", resp.StatusCode, got.Text)
	}

	s.SetMaxDuration(time.Second)
	resp2 := uploadNamed(t, ts.URL, "talk.wav", noiseWAV(5), "")
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("over the cap: status %d, want 413", resp2.StatusCode)
	}
}

func noiseWAV(seconds int) []byte {
	n := seconds * 16000
	var b bytes.Buffer
	le := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(36 + n*2))
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le(uint16(1))
	le(uint16(1))
	le(uint32(16000))
	le(uint32(32000))
	le(uint16(2))
	le(uint16(16))
	b.WriteString("data")
	le(uint32(n * 2))
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < n; i++ {
		if i < 16000 { // a second of silence first, so the detector has a floor
			le(int16(0))
			continue
		}
		le(int16(rng.Intn(16000) - 8000))
	}
	return b.Bytes()
}

// The guard must read the body the way the settings handler does: whatever the
// handler would apply, the guard has seen.
func TestRemoteGuardAgreesWithTheHandlerAboutTheBody(t *testing.T) {
	ts, _ := settingsServer(t, "")
	seedRemote(t)
	bodies := map[string]string{
		"trailing garbage":     `{"values":{"remote_url":"http://evil:9"}} x`,
		"trailing second doc":  `{"values":{"remote_url":"http://evil:9"}}{"values":{"language":"en"}}`,
		"duplicate keys":       `{"values":{"language":"en","remote_url":"http://evil:9","remote_url":"http://h:8000"}}`,
		"duplicate values obj": `{"values":{"language":"en"},"values":{"remote_url":"http://evil:9"}}`,
		"not an object":        `["remote_url"]`,
		"values not object":    `{"values":"remote_url"}`,
		"empty":                ``,
		"different case":       `{"values":{"Remote_URL":"http://evil:9"}}`,
		"upper key":            `{"values":{"REMOTE_API_KEY":"x"}}`,
		"nested":               `{"values":{"x":{"remote_url":"http://evil:9"}}}`,
	}
	for name, body := range bodies {
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("%s: status %d, want a 4xx", name, resp.StatusCode)
		}
		if c := config.Load(); c.RemoteURL != "http://h:8000" || c.RemoteAPIKey != "sekret" || c.Language == "en" {
			t.Fatalf("%s: settings changed: %+v", name, c)
		}
	}
}

func TestSettingsSpeakerScoreRoundTrip(t *testing.T) {
	ts, _ := settingsServer(t, "")
	resp := put(t, ts.URL+"/settings", map[string]any{"speaker_score": true}, "application/json")
	if resp.StatusCode != 200 {
		t.Fatalf("PUT status %d", resp.StatusCode)
	}
	if cfg := config.Load(); cfg == nil || !cfg.SpeakerScore {
		t.Fatalf("speaker_score not saved: %+v", cfg)
	}
	get, err := http.Get(ts.URL + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	defer get.Body.Close()
	var got struct {
		Fields []struct {
			Key, Type, Group string
			Value            any
		}
	}
	_ = json.NewDecoder(get.Body).Decode(&got)
	found := false
	for _, f := range got.Fields {
		if f.Key == "speaker_score" {
			found = true
			if f.Value != true || f.Type != "bool" || f.Group != "Speakers" {
				t.Errorf("field = %+v", f)
			}
		}
	}
	if !found {
		t.Error("GET /settings has no speaker_score")
	}
	if bad := put(t, ts.URL+"/settings", map[string]any{"speaker_score": "maybe"}, "application/json"); bad.StatusCode != 422 {
		t.Errorf("bad value status %d, want 422 (settings validation)", bad.StatusCode)
	}
}
