package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// diarLabeler is a per-stretch labeler (it names everything "Stretch") that can
// also diarize a file: it answers with the canned turns of each span.
type diarLabeler struct {
	turns  [][]core.SpeakerTurn
	err    error
	calls  int
	spans  [][2]int
	labels int
}

func (d *diarLabeler) Label([]int16) (string, float64) { d.labels++; return "Stretch", 0.5 }

func (d *diarLabeler) DiarizeFile(_ context.Context, _ []int16, spans [][2]int) ([][]core.SpeakerTurn, error) {
	d.calls++
	d.spans = spans
	return d.turns, d.err
}

func fit(v float64) *float64 { return &v }

// twoStretches is 6 s and 4 s of speech separated by a long pause.
func twoStretches() []int16 {
	return cat(quiet(500), tone(6000), quiet(2500), tone(4000), quiet(500))
}

func diarTurns() [][]core.SpeakerTurn {
	return [][]core.SpeakerTurn{
		{{End: 3 * time.Second, Name: "Alice", Score: 0.81, Fit: fit(0.5)},
			{Start: 3 * time.Second, End: 7 * time.Second, Name: "Speaker A", Fit: fit(0.4)}},
		{{End: 5 * time.Second, Name: "Alice", Score: 0.77, Fit: fit(0.6)}},
	}
}

func TestTranscribeFile_DiarizedTurnsBecomeSegments(t *testing.T) {
	d := &diarLabeler{turns: diarTurns()}
	ref := &fakeRefiner{}
	segs, err := TranscribeFile(context.Background(), twoStretches(), loudVAD{}, ref, FileConfig{Speakers: d})
	if err != nil {
		t.Fatal(err)
	}
	if d.calls != 1 || len(d.spans) != 2 {
		t.Fatalf("DiarizeFile called %d times with %v spans, want once with 2", d.calls, d.spans)
	}
	if d.labels != 0 {
		t.Errorf("per-stretch labelling ran %d times next to diarization", d.labels)
	}
	if len(segs) != 3 || segs[0].Speaker != "Alice" || segs[1].Speaker != "Speaker A" || segs[2].Speaker != "Alice" {
		t.Fatalf("segments: %+v", segs)
	}
	if sc(segs[0].SpeakerScore) != 0.81 || segs[1].SpeakerScore != nil {
		t.Errorf("scores: named %v, unnamed %v (must be none)", segs[0].SpeakerScore, segs[1].SpeakerScore)
	}
	if segs[0].SpeakerFit == nil || *segs[0].SpeakerFit != 0.5 {
		t.Errorf("fit not carried: %+v", segs[0])
	}
	if len(ref.calls) != 3 {
		t.Errorf("refiner called %d times, want one per turn (3)", len(ref.calls))
	}
	if segs[0].End > segs[1].Start+time.Millisecond {
		t.Errorf("turns overlap: %+v", segs)
	}
}

func TestTranscribeFile_PerStretchMethodDoesNotDiarize(t *testing.T) {
	d := &diarLabeler{turns: diarTurns()}
	segs, err := TranscribeFile(context.Background(), twoStretches(), loudVAD{}, &fakeRefiner{},
		FileConfig{Speakers: d, SpeakerMethod: core.SpeakerMethodPerStretch})
	if err != nil {
		t.Fatal(err)
	}
	if d.calls != 0 || d.labels != 2 {
		t.Errorf("DiarizeFile %d, Label %d calls; want 0 and 2", d.calls, d.labels)
	}
	if len(segs) != 2 || segs[0].Speaker != "Stretch" || segs[0].SpeakerFit != nil {
		t.Errorf("segments: %+v", segs)
	}
}

func TestTranscribeFile_DiarizationFallbacks(t *testing.T) {
	for name, d := range map[string]*diarLabeler{
		"nil result":  {},
		"error":       {err: errors.New("model gone")},
		"wrong count": {turns: diarTurns()[:1]},
	} {
		segs, err := TranscribeFile(context.Background(), twoStretches(), loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: d})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(segs) != 2 || segs[0].Speaker != "Stretch" || d.labels != 2 {
			t.Errorf("%s: want per-stretch labels, got %+v (%d labels)", name, segs, d.labels)
		}
	}
}

func TestTranscribeFile_SpansWithoutTurnsAreLabelledOnTheirOwn(t *testing.T) {
	d := &diarLabeler{turns: [][]core.SpeakerTurn{diarTurns()[0], nil}}
	segs, err := TranscribeFile(context.Background(), twoStretches(), loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: d})
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 3 || segs[2].Speaker != "Stretch" {
		t.Errorf("segments: %+v", segs)
	}
}

func TestTranscribeFile_BadSpeakerMethod(t *testing.T) {
	_, err := TranscribeFile(context.Background(), twoStretches(), loudVAD{}, &fakeRefiner{}, FileConfig{SpeakerMethod: "magic"})
	if err == nil || !strings.Contains(err.Error(), "invalid speaker method") {
		t.Errorf("error = %v", err)
	}
}

func TestTranscribeFile_CancelledDuringDiarization(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &cancelDiar{cancel: cancel}
	_, err := TranscribeFile(ctx, twoStretches(), loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: d})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

type cancelDiar struct {
	diarLabeler
	cancel func()
}

func (c *cancelDiar) DiarizeFile(context.Context, []int16, [][2]int) ([][]core.SpeakerTurn, error) {
	c.cancel()
	return nil, context.Canceled
}

func TestSnapTurnsKeepsOrderAndMovesCutToAPause(t *testing.T) {
	// 4 s of speech, a 100 ms pause at 2.2 s, more speech; the diarizer cut at 2.0 s.
	pcm := cat(tone(2200), quiet(100), tone(1700))
	got := snapTurns(pcm, []core.SpeakerTurn{{End: 2 * time.Second, Name: "A"}, {Start: 2 * time.Second, End: 4 * time.Second, Name: "B"}})
	cut := got[1].Start
	if cut < 2150*time.Millisecond || cut > 2300*time.Millisecond {
		t.Errorf("cut at %v, want inside the pause (2.2-2.3 s)", cut)
	}
	if got[0].End != cut || got[1].End != 4*time.Second {
		t.Errorf("turns must stay contiguous: %+v", got)
	}
}

// dipped is 3 s of speech with 20 ms dips at 1.38 s and 1.62 s, the cuts the
// diarizer makes at 1 s and 2 s being 0.4 s away from them.
func dipped() []int16 {
	return cat(tone(1380), quiet(20), tone(220), quiet(20), tone(1360))
}

func TestSnapTurnsKeepsEveryTurnAtLeastHalfASecond(t *testing.T) {
	pcm := dipped()
	got := snapTurns(pcm, []core.SpeakerTurn{{End: time.Second, Name: "A"},
		{Start: time.Second, End: 2 * time.Second, Name: "B"}, {Start: 2 * time.Second, End: 3 * time.Second, Name: "A"}})
	for i, tn := range got {
		if d := tn.End - tn.Start; d < 500*time.Millisecond {
			t.Errorf("turn %d lasts %v: %+v", i, d, got)
		}
	}
	if got[0].End != got[1].Start || got[1].End != got[2].Start || got[2].End != 3*time.Second {
		t.Errorf("turns must stay contiguous: %+v", got)
	}
}

func TestTranscribeFile_ShortDiarizedTurnSurvives(t *testing.T) {
	d := &diarLabeler{turns: [][]core.SpeakerTurn{{
		{End: time.Second, Name: "A"}, {Start: time.Second, End: 2 * time.Second, Name: "B"},
		{Start: 2 * time.Second, End: 3 * time.Second, Name: "A"}}}}
	segs, err := TranscribeFile(context.Background(), cat(quiet(300), dipped(), quiet(1500)), loudVAD{}, &fakeRefiner{}, FileConfig{Speakers: d})
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 3 || segs[1].Speaker != "B" {
		t.Fatalf("B's turn must be transcribed: %+v", segs)
	}
}

func TestMergeShortTurns(t *testing.T) {
	ms := time.Millisecond
	got := mergeShortTurns([]core.SpeakerTurn{{End: 300 * ms, Name: "A"}, {Start: 300 * ms, End: 2000 * ms, Name: "B"}, {Start: 2000 * ms, End: 2200 * ms, Name: "C"}})
	if len(got) != 1 || got[0].Name != "B" || got[0].Start != 0 || got[0].End != 2200*ms {
		t.Errorf("first and last remnants must join their neighbours: %+v", got)
	}
}
