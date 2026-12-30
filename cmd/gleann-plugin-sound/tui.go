package main

import (
	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
	"github.com/tevfik/gleann-plugin-sound/internal/tui"
)

func newTUICmd() *cobra.Command {
	desktop := ""
	if buildinfo.Desktop {
		desktop = `  • Dictate, Listen, Test — run those commands with your saved settings
  • Daemon — run dictation in the background, starting at login
  • Speakers — record and forget voices, and how they are matched
`
	}
	return &cobra.Command{
		Use:   "tui",
		Short: "Open interactive setup & configuration UI",
		Long: `Launch the interactive terminal UI for gleann-plugin-sound.

The TUI provides:
` + desktop + `  • Serve — run the plugin server in the background, starting at login
  • Models — check the downloaded model files
  • Setup — language, models, refine model, step by step
  • Settings — change one setting (the same ones as the gleann web UI)
  • Update — install the latest release
  • Install — copy the program to PATH, shell completions, register with gleann
  • Uninstall — remove from gleann, the program, settings or models`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tui.Run()
		},
	}
}
