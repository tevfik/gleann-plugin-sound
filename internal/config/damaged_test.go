package config

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stray comma must not cost the user the whole file: nothing may save over
// a sound.json that cannot be parsed.
func TestDamagedConfigIsNeverOverwritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	const damaged = `{"language":"tr","remote_api_key":"k","corrections":{"a":"b"},}`
	if err := os.WriteFile(ConfigPath(), []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RegisterModel(AvailableGGUFModels()[0]); err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Errorf("RegisterModel: %v, want an error naming the invalid file", err)
	}
	h := Settings().Handler(nil)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		r := httptest.NewRequest(method, "/settings", strings.NewReader(`{"values":{"language":"en"}}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("%s /settings: %d, want 500", method, w.Code)
		}
	}
	if b, _ := os.ReadFile(ConfigPath()); string(b) != damaged {
		t.Errorf("the file was changed to %s", b)
	}
	// An empty file holds nothing to protect.
	if err := os.WriteFile(ConfigPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(&Config{Language: "en"}); err != nil {
		t.Errorf("saving over an empty file: %v", err)
	}
}
