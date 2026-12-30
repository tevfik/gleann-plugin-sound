package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

func TestModelsVerifyExitsNonZeroOnMismatchAndChangesNothing(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	_ = os.MkdirAll(config.ModelsDir(), 0o755)
	p := config.ModelPath("whisper-tiny-Q8_0.gguf")
	_ = os.WriteFile(p, []byte("not the pinned model"), 0o644)

	cmd := newModelsVerifyCmd()
	cmd.SetArgs([]string{"whisper-tiny-q8-gguf"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("want mismatch error, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "not the pinned model" {
		t.Error("verify modified the file")
	}

	// A model that is not installed is only "missing": exit 0.
	cmd = newModelsVerifyCmd()
	cmd.SetArgs([]string{"whisper-base-q8-gguf"})
	if err := cmd.Execute(); err != nil {
		t.Errorf("missing file must not fail: %v", err)
	}
	// Unknown id is an error.
	cmd = newModelsVerifyCmd()
	cmd.SetArgs([]string{"nope"})
	if err := cmd.Execute(); err == nil {
		t.Error("unknown model accepted")
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	defer func() { os.Stdout = old }()
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	f()
	w.Close()
	return <-done
}

func TestModelsVerifyWithoutArgs(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	_ = os.MkdirAll(config.ModelsDir(), 0o755)

	// A model of an engine that no longer exists is not in the catalog, so
	// there is nothing to compare it with: it is not checked and not an error.
	_ = os.MkdirAll(config.ModelPath("whisper-medium-onnx"), 0o755)
	_ = os.WriteFile(config.ModelPath("whisper-medium-onnx/encoder.onnx"), []byte("x"), 0o644)
	_ = os.WriteFile(config.ModelPath("ggml-base.en.bin"), []byte("x"), 0o644)
	var err error
	out := captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs(nil)
		err = cmd.Execute()
	})
	if err != nil {
		t.Fatalf("exit: %v\n%s", err, out)
	}
	if !strings.Contains(out, "catalog models not installed") || strings.Contains(out, "mismatch  ") {
		t.Errorf("output:\n%s", out)
	}
	if strings.Contains(out, "whisper-base-q8-gguf\n") {
		t.Error("not installed model listed without args")
	}

	// A mismatching file makes the run fail.
	_ = os.WriteFile(config.ModelPath("whisper-base-Q8_0.gguf"), []byte("junk"), 0o644)
	captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs(nil)
		err = cmd.Execute()
	})
	if err == nil {
		t.Error("mismatch without args must fail")
	}
}

// An id of the catalog of the removed engines names the model that replaced it.
func TestModelsVerifyKnowsTheOldIDs(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	var err error
	out := captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs([]string{"onnx-medium.en"})
		err = cmd.Execute()
	})
	if err != nil || !strings.Contains(out, "whisper-medium-q8-gguf") || !strings.Contains(out, "missing") {
		t.Errorf("err %v\n%s", err, out)
	}
}

// models list names the files older versions left behind, which only take
// space now, with what replaced them. It lists them; it never deletes.
func TestModelsListNamesLeftoverFiles(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	out := captureStdout(t, func() { newModelsListCmd().Run(nil, nil) })
	if strings.Contains(out, "no longer") {
		t.Errorf("a clean installation is told about leftovers:\n%s", out)
	}
	_ = os.MkdirAll(config.ModelPath("whisper-medium-onnx"), 0o755)
	_ = os.WriteFile(config.ModelPath("whisper-medium-onnx/encoder.onnx"), []byte("x"), 0o644)
	_ = os.WriteFile(config.ModelPath("ggml-base.en.bin"), []byte("x"), 0o644)
	_ = os.WriteFile(config.ModelPath("my-own.gguf"), []byte("x"), 0o644)
	out = captureStdout(t, func() { newModelsListCmd().Run(nil, nil) })
	for _, want := range []string{"ggml-base.en.bin", "whisper-base-q8-gguf", "whisper-medium-onnx", "whisper-medium-q8-gguf"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "my-own.gguf") {
		t.Errorf("a user's own model is called a leftover:\n%s", out)
	}
	for _, f := range []string{"ggml-base.en.bin", "whisper-medium-onnx/encoder.onnx", "my-own.gguf"} {
		if _, err := os.Stat(config.ModelPath(f)); err != nil {
			t.Errorf("%s was removed", f)
		}
	}
}
