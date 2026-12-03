package main

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

func TestDictateNeedsNoLocalModelForTheRemoteBackend(t *testing.T) {
	if err := requireModelArg("openai", ""); err != nil {
		t.Errorf("remote backend refused: %v", err)
	}
	if err := requireModelArg("whisper", ""); err == nil {
		t.Error("a local backend without a model was accepted")
	}
	if err := requireModelArg("whisper", "m.bin"); err != nil {
		t.Error(err)
	}
}

func TestRemoteEngineNamesTheMissingModelSetting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv(remote.EnvURL, "http://localhost:8000")
	t.Setenv(remote.EnvModel, "")
	_, err := remote.New(remote.Resolve(nil, "", ""))
	if err == nil || !strings.Contains(err.Error(), "--remote-model") || !strings.Contains(err.Error(), remote.EnvModel) {
		t.Fatalf("got %v", err)
	}
}

func TestDictateBufferIsLargerForARemoteEngine(t *testing.T) {
	e, err := remote.New(remote.Options{URL: "http://h", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if liveAudioBuffer(e) <= localAudioBuffer {
		t.Errorf("remote buffer %d, local %d", liveAudioBuffer(e), localAudioBuffer)
	}
}
