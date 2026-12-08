package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatSpeaker(t *testing.T) {
	cases := []struct {
		name  string
		score float64
		best  string
		show  bool
		want  string
	}{
		{"Tevfik", 0.82, "", true, "Tevfik (0.82)"},
		{"Tevfik", 0.82, "", false, "Tevfik"},
		{"Tevfik", 0.8249, "", true, "Tevfik (0.82)"},
		{"?", 0.41, "Savaş", true, "? (Savaş 0.41)"},
		{"?", 0.41, "Savaş", false, "?"},
		{"?", 0.41, "", true, "?"},
		{"Speaker 2", 0, "", true, "Speaker 2"},
		{"Speaker 2", 0, "", false, "Speaker 2"},
		{"", 0.5, "", true, ""},
	}
	for _, c := range cases {
		if got := FormatSpeaker(c.name, c.score, c.best, c.show); got != c.want {
			t.Errorf("FormatSpeaker(%q, %v, %q, %v) = %q, want %q", c.name, c.score, c.best, c.show, got, c.want)
		}
	}
	sg := Segment{Speaker: "?", SpeakerScore: 0.41, SpeakerBest: "Savaş"}
	if got := sg.SpeakerText(true); got != "? (Savaş 0.41)" {
		t.Errorf("SpeakerText = %q", got)
	}
}

func TestSegmentJSONSpeakerFields(t *testing.T) {
	b, _ := json.Marshal(Segment{Text: "x", Speaker: "A", SpeakerScore: 0.82})
	if !strings.Contains(string(b), `"speaker_score":0.82`) || strings.Contains(string(b), "speaker_best") {
		t.Errorf("matched: %s", b)
	}
	b, _ = json.Marshal(Segment{Text: "x", Speaker: "?", SpeakerScore: 0.41, SpeakerBest: "B"})
	if !strings.Contains(string(b), `"speaker_best":"B"`) {
		t.Errorf("unmatched: %s", b)
	}
	b, _ = json.Marshal(Segment{Text: "x", Speaker: "Speaker 1"})
	if strings.Contains(string(b), "speaker_score") {
		t.Errorf("numbered mode must omit the score: %s", b)
	}
}

type plainLabeler struct{}

func (plainLabeler) Label([]int16) (string, float64) { return "A", 0.5 }

type detailLabeler struct{ plainLabeler }

func (detailLabeler) LabelDetail([]int16) SpeakerMatch { return SpeakerMatch{"?", 0.3, "B"} }

func TestLabelPCM(t *testing.T) {
	if m := LabelPCM(plainLabeler{}, nil); m != (SpeakerMatch{Name: "A", Score: 0.5}) {
		t.Errorf("plain: %+v", m)
	}
	if m := LabelPCM(detailLabeler{}, nil); m.Best != "B" {
		t.Errorf("detail: %+v", m)
	}
}
