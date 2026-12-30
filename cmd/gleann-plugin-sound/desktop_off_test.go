//go:build !desktop

package main

import (
	"strings"
	"testing"
)

// In the server build a desktop command says which build has it, whatever
// flags it was given, instead of "unknown command" or "unknown flag".
func TestDesktopCommandsNameTheirBuild(t *testing.T) {
	for _, args := range [][]string{
		{"dictate"},
		{"dictate", "--key", "ctrl+space", "--language", "tr"},
		{"listen", "--source", "both", "-o", "x.jsonl"},
		{"daemon", "install"},
		{"devices"},
		{"test"},
		{"evaluate"},
	} {
		var cmd = desktopCommands()
		found := false
		for _, c := range cmd {
			if c.Name() != args[0] {
				continue
			}
			found = true
			c.SilenceErrors = true
			c.SetArgs(args[1:])
			err := c.Execute()
			if err == nil || !strings.Contains(err.Error(), "update --flavor desktop") || !strings.Contains(err.Error(), "server") {
				t.Errorf("%v: %v", args, err)
			}
		}
		if !found {
			t.Errorf("no stand-in for %s", args[0])
		}
	}
	rec := speakersRecordCommand()
	rec.SilenceErrors = true
	rec.SetArgs([]string{"Alice", "--windows", "3"})
	if err := rec.Execute(); err == nil || !strings.Contains(err.Error(), "desktop") {
		t.Errorf("speakers record: %v", err)
	}
}
