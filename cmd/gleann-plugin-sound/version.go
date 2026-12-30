package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tevfik/gleann-plugin-sound/internal/buildinfo"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version number of gleann-plugin-sound",
		Run: func(cmd *cobra.Command, args []string) {
			build := buildinfo.Flavor + " build"
			if buildinfo.SpeakerNames {
				build += ", speaker names"
			}
			fmt.Printf("gleann-sound %s (%s)\n", version, build)
		},
	}
}
