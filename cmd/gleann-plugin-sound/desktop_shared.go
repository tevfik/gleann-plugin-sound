//go:build desktop

package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// What listen and dictate share.

// backendName returns the --backend value of cmd (its default is the backend
// from sound.json).
func backendName(cmd *cobra.Command) string {
	b, _ := cmd.Flags().GetString("backend")
	return b
}

// requireModelArg refuses an empty --model for a local backend; a remote
// backend names its model with --remote-model instead (and fails with that
// hint when it is missing).
func requireModelArg(backend, modelPath string) error {
	if modelPath == "" && !isRemoteBackend(backend) {
		return fmt.Errorf("no model specified: use --model flag or run TUI setup")
	}
	return nil
}

// Capture buffers, in 30 ms chunks. The capture callback drops audio when the
// buffer is full, which a slow remote server (one request per utterance, made
// while capture goes on) could cause; the remote buffer holds about two minutes.
const (
	localAudioBuffer  = 256
	remoteAudioBuffer = 4096
)

// liveAudioBuffer sizes the dictation capture channel for engine.
func liveAudioBuffer(engine core.Transcriber) int {
	if _, ok := engine.(*remote.Engine); ok {
		return remoteAudioBuffer
	}
	return localAudioBuffer
}

// withSpeaker sets the speaker fields from a labelled stretch; show adds the
// display form.
func (j *jsonSegment) withSpeaker(name string, score float64, best string, show bool) {
	j.Speaker, j.SpeakerBest = name, best
	j.SpeakerScore = core.ScorePtr(name, score)
	if show {
		j.SpeakerLabel = core.FormatSpeaker(name, j.SpeakerScore, best, true)
	}
}
