package main

import (
	"strings"
	"testing"
)

func TestSpeakersWindowFlagsAreChecked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{
		{"test", "x.wav", "--window", "0"},
		{"test", "x.wav", "--window", "-3"},
		{"enroll", "Alice", "x.wav", "--windows", "-1"},
	} {
		cmd := newSpeakersCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--window") {
			t.Errorf("%v: err = %v, want one about the flag", args, err)
		}
	}
}
