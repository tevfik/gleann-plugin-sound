package core

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestFormatSpeaker(t *testing.T) {
	cases := []struct {
		name  string
		score *float64
		best  string
		show  bool
		want  string
	}{
		{"Tevfik", fp(0.82), "", true, "Tevfik (0.82)"},
		{"Tevfik", fp(0.82), "", false, "Tevfik"},
		{"Tevfik", fp(0.8249), "", true, "Tevfik (0.82)"},
		{"?", fp(0.41), "Savaş", true, "? (Savaş 0.41)"},
		{"?", fp(0.41), "Savaş", false, "?"},
		{"?", fp(0.41), "", true, "?"},
		{"Speaker 2", nil, "", true, "Speaker 2"},
		{"Speaker 2", nil, "", false, "Speaker 2"},
		{"", fp(0.5), "", true, ""},
	}
	for _, c := range cases {
		if got := FormatSpeaker(c.name, c.score, c.best, c.show); got != c.want {
			t.Errorf("FormatSpeaker(%q, %v, %q, %v) = %q, want %q", c.name, sc(c.score), c.best, c.show, got, c.want)
		}
	}
	sg := Segment{Speaker: "?", SpeakerScore: fp(0.41), SpeakerBest: "Savaş"}
	if got := sg.SpeakerText(true); got != "? (Savaş 0.41)" {
		t.Errorf("SpeakerText = %q", got)
	}
}

func TestSegmentJSONSpeakerFields(t *testing.T) {
	b, _ := json.Marshal(Segment{Text: "x", Speaker: "A", SpeakerScore: fp(0.82)})
	if !strings.Contains(string(b), `"speaker_score":0.82`) || strings.Contains(string(b), "speaker_best") {
		t.Errorf("matched: %s", b)
	}
	b, _ = json.Marshal(Segment{Text: "x", Speaker: "?", SpeakerScore: fp(0.41), SpeakerBest: "B"})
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

// sc reads an optional score; -1 when absent.
func sc(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func fp(f float64) *float64 { return &f }

func TestScoreThatRoundsToZeroIsStillReported(t *testing.T) {
	if r := RoundScore(-0.004); r != 0 || math.Signbit(r) {
		t.Errorf("RoundScore(-0.004) = %v, want +0", r)
	}
	p := ScorePtr("Ayşe", -0.004)
	if p == nil || *p != 0 || math.Signbit(*p) {
		t.Fatalf("ScorePtr = %v", p)
	}
	b, _ := json.Marshal(Segment{Text: "x", Speaker: "Ayşe", SpeakerScore: p})
	if !strings.Contains(string(b), `"speaker_score":0`) {
		t.Errorf("a 0 score must be in the JSON: %s", b)
	}
	b, _ = json.Marshal(Segment{Text: "x", Speaker: "?", SpeakerScore: ScorePtr("?", 0.003), SpeakerBest: "B"})
	if !strings.Contains(string(b), `"speaker_score":0`) || !strings.Contains(string(b), `"speaker_best":"B"`) {
		t.Errorf("unmatched with 0 score: %s", b)
	}
	if ScorePtr("", 0.5) != nil || ScorePtr("Speaker 1", 0) != nil {
		t.Error("no name or the numbered mode must have no score")
	}
	if got := FormatSpeaker("Ayşe", p, "", true); got != "Ayşe (0.00)" {
		t.Errorf("shown = %q", got)
	}
}
