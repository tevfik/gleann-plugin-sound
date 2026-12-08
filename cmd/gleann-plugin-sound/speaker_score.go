package main

import (
	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
)

// addSpeakerScoreFlag registers --speaker-score on cmd.
func addSpeakerScoreFlag(cmd *cobra.Command, what string) {
	cmd.Flags().Bool("speaker-score", false,
		"Show the match score after speaker names in "+what+", e.g. Tevfik (0.82) or ? (Savaş 0.41); an explicit flag overrides speaker_score in sound.json (--speaker-score=false hides it). JSON output always carries speaker_score")
}

// speakerScoreFor decides whether names are shown with their score: an explicit
// --speaker-score[=bool] wins, otherwise speaker_score from sound.json.
func speakerScoreFor(cmd *cobra.Command) bool {
	if cmd.Flags().Changed("speaker-score") {
		v, _ := cmd.Flags().GetBool("speaker-score")
		return v
	}
	cfg := config.Load()
	return cfg != nil && cfg.SpeakerScore
}
