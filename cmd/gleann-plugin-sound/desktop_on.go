//go:build desktop

package main

import "github.com/spf13/cobra"

// desktopCommands are the commands that use the machine they run on: its
// microphone, its hotkeys, its keyboard.
func desktopCommands() []*cobra.Command {
	return []*cobra.Command{
		newListenCmd(),
		newDictateCmd(),
		newDaemonCmd(),
		newDevicesCmd(),
		newTestCmd(),
		newEvaluateCmd(),
	}
}

func speakersRecordCommand() *cobra.Command { return newSpeakersRecordCmd() }
