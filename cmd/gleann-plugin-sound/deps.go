package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/systools"
)

func newDepsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "deps",
		Short: "List the external programs the plugin needs and how to install missing ones",
		Long: `Checks for ffmpeg and ffprobe, which decode the files that are transcribed, and
prints the command that installs them on this machine. Exits with 1 when one is
missing. Live audio (dictate, listen, the /live WebSocket) works without them.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			if code := systools.Print(cmd.OutOrStdout(), []systools.Tool{systools.FFmpeg()}, asJSON); code != 0 {
				os.Exit(code)
			}
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print the report as JSON")
	return cmd
}
