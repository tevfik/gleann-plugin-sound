package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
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
		if m.Retired != "" {
			continue // explicit: retired entries have no upstream to pin
		}
		n++
		if m.IsBundle() {
			for _, bf := range m.BundleFiles {
				check(m.Name+"/"+bf.Name, bf.URL, bf.SHA256)
			}
		} else {
			check(m.Name, m.URL, m.SHA256)
		}
	}
	if n < 27 {
		t.Errorf("only %d catalog models", n)
	}
}

// Every id of the catalog of v1.3.3 (3638f25) with its FileName.
func TestCatalogIDsAndFileNamesStable(t *testing.T) {
	want := map[string]string{
		"silero-vad":               "silero_vad.onnx",
		"silero-vad-gguf":          "silero-vad-v6.2-F32.gguf", // added since: the detector for the helper
		"nemotron-3.5-asr-int4":    "nemotron-3.5-asr-int4-onnx",
		"nemotron-3.5-asr-q8-gguf": "nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf",
		RecommendedRefineModel:     "Qwen3-ASR-1.7B-Q8_0.gguf",
	}
	for _, id := range []string{"tiny", "tiny.en", "base", "base.en", "small", "small.en", "medium", "medium.en", "large-v3-turbo",
		"tiny-q5_1", "tiny.en-q5_1", "base-q5_1", "base.en-q5_1", "small-q5_1", "small.en-q5_1",
		"medium-q5_0", "medium.en-q5_0", "large-v3-turbo-q5_0", "large-v3-turbo-q8_0"} {
		want[id] = "ggml-" + id + ".bin"
	}
	for _, slug := range []string{"tiny.en", "tiny", "base.en", "base", "small.en", "small", "medium.en", "medium"} {
		want["onnx-"+slug] = "whisper-" + slug + "-onnx"
	}
	// Added since: Whisper as GGUF for the tc backend.
	for _, name := range []string{"whisper-base", "whisper-small", "whisper-large-v3-turbo"} {
		want[name+"-q8-gguf"] = name + "-Q8_0.gguf"
	}
	got := map[string]WhisperModel{}
	for _, m := range AllAvailableModels() {
		got[m.Name] = m
	}
	if len(got) != len(want) {
		t.Errorf("catalog has %d models, v1.3.3 had %d", len(got), len(want))
	}
	for id, file := range want {
		m, ok := got[id]
		if !ok {
			t.Errorf("catalog id %q is gone", id)
			continue
		}
		if m.FileName != file {
			t.Errorf("%s: FileName %q, want %q", id, m.FileName, file)
		}
		if strings.HasPrefix(id, "onnx-") || id == "nemotron-3.5-asr-int4" {
			if m.BundleFiles[0].Name != "encoder.onnx" {
				t.Errorf("%s: bundle layout changed", id)
			}
		}
	}
	if m := got["onnx-base"]; len(m.BundleFiles) != 3 || m.BundleFiles[1].Name != "decoder.onnx" || m.BundleFiles[2].Name != "tokenizer.json" {
		t.Errorf("onnx-base layout changed: %+v", m)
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

func TestDownloadLargeBodyHashesEverything(t *testing.T) {
	tmpHome(t)
	big := make([]byte, 300*1024+17) // several 64 KB chunks
	for i := range big {
		big[i] = byte(i * 7)
	}
	srv := serveFiles(map[string][]byte{"/m.bin": big})
	defer srv.Close()
	// Uppercase pin hex is accepted.
	m := WhisperModel{FileName: "big.bin", URL: srv.URL + "/m.bin", SHA256: strings.ToUpper(sum(big))}
	if err := DownloadModelWithProgress(m, nil); err != nil {
		t.Fatal(err)
	}
	// A difference only in the last chunk is caught.
	tail := append([]byte(nil), big...)
	tail[len(tail)-1] ^= 1
	srv2 := serveFiles(map[string][]byte{"/m.bin": tail})
	defer srv2.Close()
	m = WhisperModel{FileName: "big2.bin", URL: srv2.URL + "/m.bin", SHA256: sum(big)}
	if err := DownloadModelWithProgress(m, nil); err == nil {
		t.Fatal("difference in the last chunk accepted")
	}
	if IsModelDownloaded("big2.bin") {
		t.Error("big2.bin installed")
	}
}

func TestDownloadTruncatedBodyLeavesNothing(t *testing.T) {
	tmpHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000")
		_, _ = w.Write(make([]byte, 70000))
	}))
	defer srv.Close()
	for _, pin := range []string{"", sum(make([]byte, 100000))} {
		err := DownloadModelWithProgress(WhisperModel{FileName: "t.bin", URL: srv.URL, SHA256: pin}, nil)
		if err == nil {
			t.Fatalf("truncated body accepted (pin %q)", pin)
		}
	}
	ents, _ := os.ReadDir(ModelsDir())
	if len(ents) != 0 {
		t.Errorf("left behind: %v", ents)
	}
}

func TestDownloadCleansOnlyOldTempFiles(t *testing.T) {
	tmpHome(t)
	_ = os.MkdirAll(ModelsDir(), 0o755)
	old := time.Now().Add(-25 * time.Hour)
	young := time.Now().Add(-1 * time.Hour)
	files := map[string]time.Time{
		"s.bin.tmp":       old, // older version's name
		"s.bin.123.tmp":   old,
		"s.bin.456.tmp":   young, // maybe another process is writing it
		"other.bin.1.tmp": old,   // another model's temp file
		"s.bin.partial":   old,   // not a temp file
	}
	for n, mt := range files {
		_ = os.WriteFile(ModelPath(n), []byte("x"), 0o644)
		_ = os.Chtimes(ModelPath(n), mt, mt)
	}
	srv := serveFiles(map[string][]byte{"/m": []byte("ok")})
	defer srv.Close()
	if err := DownloadModelWithProgress(WhisperModel{FileName: "s.bin", URL: srv.URL + "/m", SHA256: sum([]byte("ok"))}, nil); err != nil {
		t.Fatal(err)
	}
	gone := map[string]bool{"s.bin.tmp": true, "s.bin.123.tmp": true}
	for n := range files {
		_, err := os.Stat(ModelPath(n))
		if gone[n] != (err != nil) {
			t.Errorf("%s: removed=%v, want %v", n, err != nil, gone[n])
		}
	}
	if !IsModelDownloaded("s.bin") {
		t.Error("model missing")
	}
}

func TestDownloadedFileIsWorldReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permission bits")
	}
	tmpHome(t)
	srv := serveFiles(map[string][]byte{"/m": []byte("ok")})
	defer srv.Close()
	if err := DownloadModelWithProgress(WhisperModel{FileName: "p.bin", URL: srv.URL + "/m", SHA256: sum([]byte("ok"))}, nil); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(ModelPath("p.bin"))
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v, want 0644", fi.Mode().Perm())
	}
}

func TestRetiredPartialBundleNamesMissingFiles(t *testing.T) {
	tmpHome(t)
	m := FindModel("onnx-medium")
	_ = os.MkdirAll(ModelPath(m.FileName), 0o755)
	_ = os.WriteFile(ModelPath(m.FileName+"/encoder.onnx"), []byte("x"), 0o644)
	err := DownloadModelWithProgress(*m, nil)
	if err == nil || !strings.Contains(err.Error(), "decoder.onnx") || !strings.Contains(err.Error(), "tokenizer.json") ||
		strings.Contains(err.Error(), "encoder.onnx") || strings.Contains(err.Error(), "keeps working") || !strings.Contains(err.Error(), "no longer available") {
		t.Errorf("error: %v", err)
	}
}

// The files raw/master served before the pin are "older", not damaged.
func TestSileroHistoricalFilesAreOlder(t *testing.T) {
	pin := SileroVADModel().SHA256
	for _, h := range []string{
		"1a153a22f4509e292a94e67d6f9b85e8deb25b4988682b7e174c65279d8788e3",
		"597d30b3ec076608d059477bb14cfeffdf951bf5cae370d38f65d33bbfe82004",
		"2623a2953f6ff3d2c1e61740c6cdb7168133479b267dfef114a4a3cc5bdd788f",
		strings.ToUpper("2623a2953f6ff3d2c1e61740c6cdb7168133479b267dfef114a4a3cc5bdd788f"),
	} {
		if st := classify("silero_vad.onnx", h, pin); st != VerifyOlder {
			t.Errorf("%s: %s, want older", h, st)
		}
	}
	if st := classify("silero_vad.onnx", sum([]byte("other")), pin); st != VerifyMismatch {
		t.Errorf("unknown file: %s", st)
	}
}

func TestRetiredModels(t *testing.T) {
	tmpHome(t)
	for _, id := range []string{"onnx-medium", "onnx-medium.en"} {
		m := FindModel(id)
		if m == nil || m.Retired == "" || !m.IsBundle() {
			t.Fatalf("%s: %+v", id, m)
		}
		for _, bf := range m.BundleFiles {
			if bf.URL != "" || bf.SHA256 != "" {
				t.Errorf("%s/%s should have neither URL nor pin", id, bf.Name)
			}
		}
		// Not installed: download is refused with the reason and creates nothing.
		err := DownloadModelWithProgress(*m, nil)
		if err == nil || !strings.Contains(err.Error(), "no longer available (HTTP 401)") || !strings.Contains(err.Error(), "encoder.onnx") {
			t.Errorf("%s: download error %v", id, err)
		}
		if _, e := os.Stat(ModelPath(m.FileName)); e == nil {
			t.Errorf("%s: refused download created the bundle directory", id)
		}
		// Catalog: blocked while missing.
		var got *settingsModel
		for _, sm := range Catalog().List() {
			if sm.ID == id {
				sm := sm
				got = &settingsModel{sm.Installed, sm.Blocked}
			}
		}
		if got == nil || got.installed || got.blocked == "" {
			t.Errorf("%s catalog before install: %+v", id, got)
		}
		// Installed copy: listed as installed, not blocked, "download" is a skip, verify says unpinned.
		dir := ModelPath(m.FileName)
		_ = os.MkdirAll(dir, 0o755)
		for _, bf := range m.BundleFiles {
			_ = os.WriteFile(filepath.Join(dir, bf.Name), []byte("x"), 0o644)
		}
		got = nil
		for _, sm := range Catalog().List() {
			if sm.ID == id {
				sm := sm
				got = &settingsModel{sm.Installed, sm.Blocked}
			}
		}
		if got == nil || !got.installed || got.blocked != "" {
			t.Errorf("%s catalog after install: %+v", id, got)
		}
		if err := DownloadModelWithProgress(*m, nil); err != nil {
			t.Errorf("%s: installed copy: %v", id, err)
		}
		if err := RegisterModel(*m); err != nil {
			t.Error(err)
		}
		for _, c := range VerifyModel(*m) {
			if c.Status != VerifyUnpinned {
				t.Errorf("%s/%s: %s", id, c.File, c.Status)
			}
		}
	}
	if c := Load(); c == nil || len(c.Models) != 2 || BackendForModel(c.Models[0]) != "onnx" {
		t.Errorf("registered: %+v", c)
	}
}

type settingsModel struct {
	installed bool
	blocked   string
}
