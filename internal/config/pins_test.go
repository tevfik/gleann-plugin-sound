package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var hex40 = regexp.MustCompile(`/resolve/[0-9a-f]{40}/`)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestCatalogIsPinned(t *testing.T) {
	check := func(id, url, sha string) {
		t.Helper()
		if strings.Contains(url, "/resolve/main") || strings.Contains(url, "/raw/master") {
			t.Errorf("%s: floating URL %s", id, url)
		}
		if strings.Contains(url, "huggingface.co") && !hex40.MatchString(url) {
			t.Errorf("%s: URL not pinned to a 40-hex commit: %s", id, url)
		}
		if strings.Contains(url, "github.com") && !strings.Contains(url, "/raw/v") {
			t.Errorf("%s: URL not pinned to a release tag: %s", id, url)
		}
		if !hex64.MatchString(sha) {
			t.Errorf("%s: SHA256 %q is not 64 lowercase hex", id, sha)
		}
	}
	n := 0
	for _, m := range AllAvailableModels() {
		n++
		if m.IsBundle() {
			for _, bf := range m.BundleFiles {
				check(m.Name+"/"+bf.Name, bf.URL, bf.SHA256)
			}
		} else {
			check(m.Name, m.URL, m.SHA256)
		}
	}
	if n < 29 {
		t.Errorf("only %d catalog models", n)
	}
}

func TestCatalogIDsAndFileNamesStable(t *testing.T) {
	for _, id := range []string{"silero-vad", "base.en", "small-q5_1", "large-v3-turbo-q8_0", "onnx-tiny", "onnx-small.en",
		"nemotron-3.5-asr-int4", "nemotron-3.5-asr-q8-gguf", RecommendedRefineModel} {
		if FindModel(id) == nil {
			t.Errorf("catalog id %q is gone", id)
		}
	}
	if m := FindModel("base.en"); m.FileName != "ggml-base.en.bin" {
		t.Errorf("FileName %q", m.FileName)
	}
	if m := FindModel("onnx-base"); m.FileName != "whisper-base-onnx" || len(m.BundleFiles) != 3 || m.BundleFiles[0].Name != "encoder.onnx" {
		t.Errorf("onnx-base layout changed: %+v", m)
	}
	if m := SileroVADModel(); m.FileName != "silero_vad.onnx" {
		t.Errorf("silero file %q", m.FileName)
	}
}

func serveFiles(files map[string][]byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
}

func tmpHome(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
}

func TestDownloadVerifiedSingle(t *testing.T) {
	tmpHome(t)
	good := []byte("model bytes")
	srv := serveFiles(map[string][]byte{"/m.bin": good})
	defer srv.Close()
	m := WhisperModel{Name: "x", FileName: "x.bin", URL: srv.URL + "/m.bin", SHA256: sum(good)}
	if err := DownloadModelWithProgress(m, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ModelPath("x.bin")); string(b) != string(good) {
		t.Errorf("installed %q", b)
	}
}

func TestDownloadMismatchInstallsNothing(t *testing.T) {
	tmpHome(t)
	srv := serveFiles(map[string][]byte{"/m.bin": []byte("tampered")})
	defer srv.Close()
	want := sum([]byte("model bytes"))
	m := WhisperModel{Name: "x", FileName: "x.bin", URL: srv.URL + "/m.bin", SHA256: want}
	err := DownloadModelWithProgress(m, nil)
	if err == nil {
		t.Fatal("mismatch accepted")
	}
	for _, s := range []string{"x.bin", sum([]byte("tampered")), want} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
	ents, _ := os.ReadDir(ModelsDir())
	if len(ents) != 0 {
		t.Errorf("left behind: %v", ents)
	}
}

func TestDownloadUnpinnedStillWorks(t *testing.T) {
	tmpHome(t)
	srv := serveFiles(map[string][]byte{"/m.bin": []byte("anything")})
	defer srv.Close()
	if err := DownloadModelWithProgress(WhisperModel{FileName: "u.bin", URL: srv.URL + "/m.bin"}, nil); err != nil {
		t.Fatal(err)
	}
	if !IsModelDownloaded("u.bin") {
		t.Error("not installed")
	}
}

func TestBundleDownloadFailsOnBadFileKeepsGoodOnes(t *testing.T) {
	tmpHome(t)
	enc, dec := []byte("encoder"), []byte("decoder")
	srv := serveFiles(map[string][]byte{"/enc": enc, "/dec": []byte("bad"), "/tok": []byte("tok")})
	defer srv.Close()
	m := WhisperModel{Name: "b", FileName: "b-onnx", BundleFiles: []BundleFile{
		{Name: "encoder.onnx", URL: srv.URL + "/enc", SHA256: sum(enc)},
		{Name: "decoder.onnx", URL: srv.URL + "/dec", SHA256: sum(dec)},
		{Name: "tokenizer.json", URL: srv.URL + "/tok", SHA256: sum([]byte("tok"))},
	}}
	err := DownloadModelWithProgress(m, nil)
	if err == nil || !strings.Contains(err.Error(), "decoder.onnx") || !strings.Contains(err.Error(), sum(dec)) {
		t.Fatalf("error: %v", err)
	}
	if _, e := os.Stat(ModelPath("b-onnx/encoder.onnx")); e != nil {
		t.Error("verified earlier file should stay")
	}
	for _, f := range []string{"decoder.onnx", "decoder.onnx.tmp", "tokenizer.json"} {
		if _, e := os.Stat(ModelPath("b-onnx/" + f)); e == nil {
			t.Errorf("%s must not exist", f)
		}
	}
}

// Files already on disk are neither re-downloaded nor rejected, even when
// they do not match the pin (a user's older or custom file).
func TestExistingFilesAreLeftAlone(t *testing.T) {
	tmpHome(t)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; _, _ = w.Write([]byte("new")) }))
	defer srv.Close()
	_ = os.MkdirAll(filepath.Join(ModelsDir(), "b-onnx"), 0o755)
	_ = os.WriteFile(ModelPath("x.bin"), []byte("old"), 0o644)
	_ = os.WriteFile(ModelPath("b-onnx/encoder.onnx"), []byte("old"), 0o644)
	pin := sum([]byte("new"))
	var msgs []string
	cb := func(p DownloadProgress) {
		if p.Message != "" {
			msgs = append(msgs, p.Message)
		}
	}
	if err := DownloadModelWithProgress(WhisperModel{FileName: "x.bin", URL: srv.URL, SHA256: pin}, cb); err != nil {
		t.Fatal(err)
	}
	b := WhisperModel{FileName: "b-onnx", BundleFiles: []BundleFile{{Name: "encoder.onnx", URL: srv.URL, SHA256: pin}}}
	if err := DownloadModelWithProgress(b, cb); err != nil {
		t.Fatal(err)
	}
	if hits != 0 {
		t.Errorf("%d requests for files that exist", hits)
	}
	for _, f := range []string{"x.bin", "b-onnx/encoder.onnx"} {
		if got, _ := os.ReadFile(ModelPath(f)); string(got) != "old" {
			t.Errorf("%s changed to %q", f, got)
		}
	}
	if len(msgs) != 2 || !strings.Contains(msgs[0], "already exists, skipping") || !strings.Contains(msgs[1], "already exists, skipping") {
		t.Errorf("messages: %q", msgs)
	}
	if !IsModelDownloaded("x.bin") || !IsModelDownloaded("b-onnx") {
		t.Error("IsModelDownloaded changed behaviour")
	}
}

func TestSileroPathAndEnvUnchanged(t *testing.T) {
	tmpHome(t)
	if filepath.Base(SileroVADPath()) != "silero_vad.onnx" || filepath.Base(filepath.Dir(SileroVADPath())) != "models" {
		t.Errorf("SileroVADPath %s", SileroVADPath())
	}
}

func TestVerifyModelStates(t *testing.T) {
	tmpHome(t)
	_ = os.MkdirAll(filepath.Join(ModelsDir(), "b-onnx"), 0o755)
	_ = os.WriteFile(ModelPath("b-onnx/encoder.onnx"), []byte("enc"), 0o644)
	_ = os.WriteFile(ModelPath("b-onnx/decoder.onnx"), []byte("wrong"), 0o644)
	_ = os.WriteFile(ModelPath("b-onnx/tokenizer.json"), []byte("tok"), 0o644)
	m := WhisperModel{Name: "b", FileName: "b-onnx", BundleFiles: []BundleFile{
		{Name: "encoder.onnx", SHA256: sum([]byte("enc"))},
		{Name: "decoder.onnx", SHA256: sum([]byte("dec"))},
		{Name: "tokenizer.json"},
		{Name: "joint.onnx", SHA256: sum([]byte("j"))},
	}}
	got := map[string]FileCheck{}
	for _, c := range VerifyModel(m) {
		got[filepath.Base(c.File)] = c
	}
	want := map[string]string{"encoder.onnx": VerifyOK, "decoder.onnx": VerifyMismatch, "tokenizer.json": VerifyUnpinned, "joint.onnx": VerifyMissing}
	for f, st := range want {
		if got[f].Status != st {
			t.Errorf("%s: %s, want %s", f, got[f].Status, st)
		}
	}
	if d := got["decoder.onnx"]; d.Got != sum([]byte("wrong")) || d.Want != sum([]byte("dec")) {
		t.Errorf("mismatch details: %+v", d)
	}
	// Verification is read-only.
	if _, err := os.Stat(ModelPath("b-onnx/decoder.onnx")); err != nil {
		t.Error("verify removed a file")
	}
	if _, err := os.Stat(ModelPath("b-onnx/joint.onnx")); err == nil {
		t.Error("verify created a file")
	}
}

func TestVerifyOlderPin(t *testing.T) {
	tmpHome(t)
	_ = os.MkdirAll(ModelsDir(), 0o755)
	_ = os.WriteFile(ModelPath("o.bin"), []byte("v1"), 0o644)
	previousSHA256["o.bin"] = []string{sum([]byte("v1"))}
	defer delete(previousSHA256, "o.bin")
	c := VerifyModel(WhisperModel{Name: "o", FileName: "o.bin", SHA256: sum([]byte("v2"))})[0]
	if c.Status != VerifyOlder || !strings.Contains(c.String(), "older pinned version") {
		t.Errorf("%+v", c)
	}
}
