package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

func cat(parts ...[]int16) []int16 {
	var out []int16
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestTranscribeFile_FindsSpeechAndTimestamps(t *testing.T) {
	pcm := cat(quiet(1000), tone(2000), quiet(300), tone(1000), quiet(2000), tone(1500), quiet(500))
	ref := &fakeRefiner{}
	segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, ref, FileConfig{})
	if err != nil {
		t.Fatal(err)
	}
	// The 0.3 s pause is bridged; the 2 s pause splits.
	if len(segs) != 2 {
		t.Fatalf("want 2 segments, got %+v", segs)
	}
	if segs[0].Start < 700*time.Millisecond || segs[0].Start > 1100*time.Millisecond {
		t.Errorf("first segment starts at %v, speech begins at 1 s", segs[0].Start)
	}
	if d := segs[0].End - segs[0].Start; d < 3300*time.Millisecond || d > 4000*time.Millisecond {
		t.Errorf("first segment lasts %v, want ~3.3 s plus padding", d)
	}
	if segs[1].Start < segs[0].End {
		t.Errorf("segments overlap: %+v", segs)
	}
	if !strings.HasPrefix(segs[0].Text, "refined-") {
		t.Errorf("text: %+v", segs[0])
	}
}

func TestTranscribeFile_SplitsLongStretches(t *testing.T) {
	pcm := cat(quiet(300), tone(40000), quiet(300))
	ref := &fakeRefiner{}
	segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, ref, FileConfig{MaxSegment: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) < 3 {
		t.Fatalf("40 s of speech with a 15 s cap should give >=3 segments, got %d", len(segs))
	}
	for _, s := range segs {
		if s.End-s.Start > 16*time.Second {
			t.Errorf("segment of %v exceeds the cap", s.End-s.Start)
		}
	}
}

func TestTranscribeFile_Speakers(t *testing.T) {
	pcm := cat(quiet(500), tone(7000), quiet(1500))
	segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: splitLabeler{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 || segs[0].Speaker != "Ayşe" || segs[1].Speaker != "Mehmet" {
		t.Fatalf("segments: %+v", segs)
	}
	if segs[0].End > segs[1].Start+time.Millisecond {
		t.Errorf("turns overlap: %+v", segs)
	}
}

func TestTranscribeFile_NeedsRefiner(t *testing.T) {
	if _, err := TranscribeFile(context.Background(), quiet(1000), loudVAD{}, nil, FileConfig{}); err == nil {
		t.Error("expected an error without a refiner")
	}
}

var _ core.Refiner = (*fakeRefiner)(nil)

// scoreLabeler matches nobody: "?" with a closest candidate, or a matched name.
type scoreLabeler struct{ m core.SpeakerMatch }

func (s scoreLabeler) Label([]int16) (string, float64)       { return s.m.Name, s.m.Score }
func (s scoreLabeler) LabelDetail([]int16) core.SpeakerMatch { return s.m }

func TestTranscribeFile_SpeakerScoreOnSegments(t *testing.T) {
	pcm := cat(quiet(500), tone(7000), quiet(1500))
	run := func(l core.SpeakerLabeler) core.Segment {
		segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: l})
		if err != nil || len(segs) != 1 {
			t.Fatalf("segs %+v err %v", segs, err)
		}
		return segs[0]
	}
	if sg := run(scoreLabeler{core.SpeakerMatch{Name: "Tevfik", Score: 0.8249}}); sc(sg.SpeakerScore) != 0.82 || sg.SpeakerBest != "" {
		t.Errorf("matched: %+v", sg)
	}
	if sg := run(scoreLabeler{core.SpeakerMatch{Name: "?", Score: 0.414, Best: "Savaş"}}); sg.Speaker != "?" || sc(sg.SpeakerScore) != 0.41 || sg.SpeakerBest != "Savaş" {
		t.Errorf("unmatched: %+v", sg)
	}
	if sg := run(scoreLabeler{core.SpeakerMatch{Name: "Speaker 1"}}); sg.SpeakerScore != nil {
		t.Errorf("numbered: %+v", sg)
	}
	// A labeler without LabelDetail still carries its score.
	if sg := run(plainScore{}); sc(sg.SpeakerScore) != 0.6 {
		t.Errorf("plain: %+v", sg)
	}
}

type plainScore struct{}

func (plainScore) Label([]int16) (string, float64) { return "Ayşe", 0.6 }

func TestTranscribeFile_SpeakerScorePerTurn(t *testing.T) {
	pcm := cat(quiet(500), tone(7000), quiet(1500))
	segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: splitLabeler{}})
	if err != nil || len(segs) != 2 || sc(segs[0].SpeakerScore) != 0.8 || sc(segs[1].SpeakerScore) != 0.7 {
		t.Fatalf("segs %+v err %v", segs, err)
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

func TestTranscribeFile_SpeakerScoreRoundingToZeroIsKept(t *testing.T) {
	pcm := cat(quiet(500), tone(7000), quiet(1500))
	segs, err := TranscribeFile(context.Background(), pcm, loudVAD{}, &fakeRefiner{},
		FileConfig{Speakers: scoreLabeler{core.SpeakerMatch{Name: "?", Score: -0.004, Best: "Savaş"}}})
	if err != nil || len(segs) != 1 || segs[0].SpeakerScore == nil || *segs[0].SpeakerScore != 0 {
		t.Fatalf("segs %+v err %v", segs, err)
	}
}
