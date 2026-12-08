package main

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// The JSONL always carries the score; the display label only when asked.
func TestTranscribeRemoteSpeakerScoreFields(t *testing.T) {
	srv, _ := fakeServer(t)
	withLabeler(t, levelLabeler{})
	segs := runTranscribe(t, srv.URL)
	if len(segs) != 2 || sc(segs[0].SpeakerScore) != 0.9 || sc(segs[1].SpeakerScore) != 0.9 {
		t.Fatalf("segments = %+v", segs)
	}
	if segs[0].SpeakerLabel != "" {
		t.Errorf("label without the option: %q", segs[0].SpeakerLabel)
	}
}

func TestTranscribeSpeakerScoreFlagAndSoundJSON(t *testing.T) {
	on := func(c *config.Config) { c.SpeakerScore = true }
	cases := []struct {
		name  string
		mod   func(*config.Config)
		extra []string
		want  string
	}{
		{"flag", nil, []string{"--speaker-score"}, "Alice (0.90)"},
		{"sound.json", on, nil, "Alice (0.90)"},
		{"flag=false beats sound.json", on, []string{"--speaker-score=false"}, ""},
		{"flag beats default", nil, []string{"--speaker-score=true"}, "Alice (0.90)"},
		{"neither", nil, nil, ""},
	}
	for _, c := range cases {
		srv, _ := fakeServer(t)
		withLabeler(t, levelLabeler{})
		segs := runTranscribeCfg(t, srv.URL, c.mod, c.extra...)
		if len(segs) != 2 || segs[0].SpeakerLabel != c.want {
			t.Errorf("%s: segments = %+v, want label %q", c.name, segs, c.want)
		}
		if len(segs) == 2 && segs[0].Speaker != "Alice" {
			t.Errorf("%s: speaker must stay the bare name, got %q", c.name, segs[0].Speaker)
		}
	}
}

func TestSpeakerScoreForPrecedence(t *testing.T) {
	for _, c := range []struct {
		cfg  bool
		args []string
		want bool
	}{
		{false, nil, false},
		{true, nil, true},
		{false, []string{"--speaker-score"}, true},
		{true, []string{"--speaker-score=false"}, false},
		{true, []string{"--speaker-score=true"}, true},
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if err := config.Save(&config.Config{SpeakerScore: c.cfg}); err != nil {
			t.Fatal(err)
		}
		cmd := &cobra.Command{Use: "x"}
		addSpeakerScoreFlag(cmd, "x")
		if err := cmd.ParseFlags(c.args); err != nil {
			t.Fatal(err)
		}
		if got := speakerScoreFor(cmd); got != c.want {
			t.Errorf("sound.json=%v args=%v: got %v, want %v", c.cfg, c.args, got, c.want)
		}
	}
}

func TestSpeakerScoreFlagOnEveryCommand(t *testing.T) {
	for _, cmd := range []*cobra.Command{newTranscribeCmd(), newListenCmd(), newPluginServeCmd()} {
		if cmd.Flags().Lookup("speaker-score") == nil {
			t.Errorf("%s has no --speaker-score", cmd.Name())
		}
	}
}

func TestJSONSegmentWithSpeaker(t *testing.T) {
	var j jsonSegment
	j.withSpeaker("?", 0.414, "Savaş", true)
	if j.Speaker != "?" || sc(j.SpeakerScore) != 0.41 || j.SpeakerBest != "Savaş" || j.SpeakerLabel != "? (Savaş 0.41)" {
		t.Errorf("unmatched: %+v", j)
	}
	j = jsonSegment{}
	j.withSpeaker("Speaker 1", 0, "", true)
	if j.SpeakerScore != nil || j.SpeakerLabel != "Speaker 1" {
		t.Errorf("numbered: %+v", j)
	}
	j = jsonSegment{}
	j.withSpeaker("", 0.9, "", false)
	if j.Speaker != "" || j.SpeakerScore != nil {
		t.Errorf("unlabelled: %+v", j)
	}
	if got := newJSONSegment(core.Segment{Speaker: "A", SpeakerScore: fp(0.5)}); sc(got.SpeakerScore) != 0.5 {
		t.Errorf("newJSONSegment: %+v", got)
	}
}

// sc reads an optional score; -1 when absent.
func sc(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func fp(f float64) *float64 { return &f }
