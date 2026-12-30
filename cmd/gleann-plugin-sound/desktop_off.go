//go:build !desktop

package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// The server build leaves out everything that needs a sound device, hotkeys
// or the keyboard, so it links no C library and runs on a machine without a
// desktop. The commands are still listed, so that asking for one says which
// build has it instead of "unknown command".

func desktopCommands() []*cobra.Command {
	return []*cobra.Command{
		desktopOnly("listen", "Transcribe the microphone or the speakers while they are heard"),
		desktopOnly("dictate", "Push-to-talk dictation into the focused window"),
		desktopOnly("daemon", "Run push-to-talk dictation in the background"),
		desktopOnly("devices", "List the sound devices"),
		desktopOnly("test", "Test microphone, hotkey, model and keyboard"),
		desktopOnly("evaluate", "Dictate a text and measure the errors"),
	}
}

func speakersRecordCommand() *cobra.Command {
	return desktopOnly("record", "Enroll a voice from the microphone")
}

// desktopOnly stands in for a command of the desktop build.
func desktopOnly(name, short string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Short:              short + " (desktop build)",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return fmt.Errorf("%q needs a sound device, hotkeys or the keyboard, which this build of gleann-plugin-sound (server) leaves out. "+
				"Switch to the desktop build with 'gleann-plugin-sound update --flavor desktop', or build it with 'make build-desktop'", cmd.CommandPath())
		},
	}
}
