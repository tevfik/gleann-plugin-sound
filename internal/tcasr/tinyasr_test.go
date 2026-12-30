package tcasr

import (
	"encoding/json"
	"os"
	"testing"
)

func TestReplyText(t *testing.T) {
	for line, want := range map[string]string{
		`{"text":" plain text "}`: "plain text",
		`{"text":"","pieces":[[{"text":"One","start":0.1,"end":0.2},{"text":"two."}],[{"text":"Three."}]],"language":"en"}`: "One two. Three.",
		`{"text":"","pieces":[[{"text":"你"},{"text":"好","join":true}],[{"text":"再","join":true}]]}`:                         "你好 再",
		`{"text":"","pieces":[]}`: "",
	} {
		var r reply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if got := r.text(); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}

// With real packs (GLEANN_TEST_TINYASR, a directory) and a helper that has
// TinyASR: its languages are listed and one without a pack names its download.
func TestTinyASRPacks(t *testing.T) {
	dir := os.Getenv("GLEANN_TEST_TINYASR")
	if dir == "" {
		t.Skip("GLEANN_TEST_TINYASR is not set")
	}
	caps, known, err := Probe(t.Context(), dir)
	if err != nil || !known || caps.Arch != archTinyASR || caps.Streaming || len(caps.Languages) == 0 {
		t.Fatalf("caps %+v, %v, %v", caps, known, err)
	}
	r, err := NewRefiner(dir, "auto")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, lang := range []string{caps.Languages[0], ""} {
		if text, _, err := r.RefineLang(t.Context(), make([]int16, 32000), lang); err != nil || text != "" {
			t.Errorf("silence in %q: %q, %v; want no text and no error", lang, text, err)
		}
	}
	if _, _, err := r.RefineLang(t.Context(), make([]int16, 16000), "xx"); err == nil {
		t.Error("a language without a pack was accepted")
	}
	if text, _, err := r.RefineLang(t.Context(), make([]int16, 16000), caps.Languages[0]); err != nil || text != "" {
		t.Errorf("after the refused language: %q, %v", text, err)
	}
}
