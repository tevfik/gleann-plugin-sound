package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// addSpeakerMethodFlag registers --speaker-method on cmd.
func addSpeakerMethodFlag(cmd *cobra.Command, what string) {
	cmd.Flags().String("speaker-method", "",
		"How files are labelled: diarize (decide who spoke when over the whole file, then name the voices; unknown voices are Speaker A, B, ...) or per-stretch (match every stretch of speech on its own). Default: speaker_method from sound.json, else diarize"+what+". Live dictation and 'listen' always label per utterance")
}

// speakerMethodFor decides how files are labelled: an explicit
// --speaker-method wins, otherwise speaker_method from sound.json (default
// diarize). An invalid value is an error naming the choices.
func speakerMethodFor(cmd *cobra.Command) (string, error) {
	v, _ := cmd.Flags().GetString("speaker-method")
	if cmd.Flags().Changed("speaker-method") {
		m, err := core.ParseSpeakerMethod(v)
		if err != nil {
			return "", fmt.Errorf("--speaker-method: %w", err)
		}
		return m, nil
	}
	m, err := core.ParseSpeakerMethod(config.Load().FileSpeakerMethod())
	if err != nil {
		return "", fmt.Errorf("speaker_method in sound.json: %w", err)
	}
	return m, nil
}
