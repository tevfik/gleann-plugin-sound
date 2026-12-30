//go:build desktop

package main

import (
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

func TestJSONSegmentWithSpeaker(t *testing.T) {
	var j jsonSegment
	j.withSpeaker("?", 0.414, "Bob", true)
	if j.Speaker != "?" || sc(j.SpeakerScore) != 0.41 || j.SpeakerBest != "Bob" || j.SpeakerLabel != "? (Bob 0.41)" {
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

func TestListenHasTheSpeakerScoreFlag(t *testing.T) {
	if newListenCmd().Flags().Lookup("speaker-score") == nil {
		t.Error("listen has no --speaker-score")
	}
}

func fp(f float64) *float64 { return &f }
