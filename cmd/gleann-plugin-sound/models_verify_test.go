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
	p := config.ModelPath("ggml-tiny.bin")
	_ = os.WriteFile(p, []byte("not the pinned model"), 0o644)

	cmd := newModelsVerifyCmd()
	cmd.SetArgs([]string{"tiny"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("want mismatch error, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "not the pinned model" {
		t.Error("verify modified the file")
	}

	// A model that is not installed is only "missing": exit 0.
	cmd = newModelsVerifyCmd()
	cmd.SetArgs([]string{"base.en"})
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

	// An installed retired bundle (no pin) and an unknown-content pinned file.
	_ = os.MkdirAll(config.ModelPath("whisper-medium-onnx"), 0o755)
	for _, f := range []string{"encoder.onnx", "decoder.onnx", "tokenizer.json"} {
		_ = os.WriteFile(config.ModelPath("whisper-medium-onnx/"+f), []byte("x"), 0o644)
	}
	var err error
	out := captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs(nil)
		err = cmd.Execute()
	})
	if err != nil {
		t.Fatalf("exit: %v\n%s", err, out)
	}
	if !strings.Contains(out, "onnx-medium\n") || !strings.Contains(out, "unpinned") || !strings.Contains(out, "catalog models not installed") {
		t.Errorf("output:\n%s", out)
	}
	if strings.Contains(out, "base.en\n") {
		t.Error("not installed model listed without args")
	}

	// A mismatching file makes the run fail.
	_ = os.WriteFile(config.ModelPath("ggml-base.en.bin"), []byte("junk"), 0o644)
	captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs(nil)
		err = cmd.Execute()
	})
	if err == nil {
		t.Error("mismatch without args must fail")
	}
}

func TestModelsVerifyExplicitRetiredIsUnpinnedNotMissingError(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	var err error
	out := captureStdout(t, func() {
		cmd := newModelsVerifyCmd()
		cmd.SetArgs([]string{"onnx-medium.en"})
		err = cmd.Execute()
	})
	if err != nil || !strings.Contains(out, "missing") {
		t.Errorf("err %v\n%s", err, out)
	}
}

func TestModelsListMarksRetired(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	var out string
	out = captureStdout(t, func() { newModelsListCmd().Run(nil, nil) })
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "onnx-medium ") {
			line = l
		}
	}
	if !strings.Contains(line, "retired") {
		t.Errorf("not installed: %q", line)
	}
	_ = os.MkdirAll(config.ModelPath("whisper-medium-onnx"), 0o755)
	_ = os.WriteFile(config.ModelPath("whisper-medium-onnx/encoder.onnx"), []byte("x"), 0o644)
	out = captureStdout(t, func() { newModelsListCmd().Run(nil, nil) })
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "onnx-medium ") && strings.Contains(l, "retired") {
			t.Errorf("installed copy marked retired: %q", l)
		}
	}
}
