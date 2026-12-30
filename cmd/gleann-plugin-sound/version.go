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
			fmt.Printf("gleann-sound %s (%s)\n", version, buildName())
		},
	}
}

// buildName says which build this is: "server build" or "desktop build", and
// whether it names speakers. "version" and "--version" print it; gleann reads
// it from "--version" to keep the installed build when it updates the plugin.
func buildName() string {
	name := buildinfo.Flavor + " build"
	if buildinfo.SpeakerNames {
		name += ", speaker names"
	}
	return name
}
