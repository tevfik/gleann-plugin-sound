//go:build desktop

package main

import (
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

func TestDictateNeedsNoLocalModelForTheRemoteBackend(t *testing.T) {
	if err := requireModelArg("openai", ""); err != nil {
		t.Errorf("remote backend refused: %v", err)
	}
	if err := requireModelArg("tc", ""); err == nil {
		t.Error("a local backend without a model was accepted")
	}
	if err := requireModelArg("tc", "m.gguf"); err != nil {
		t.Error(err)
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
