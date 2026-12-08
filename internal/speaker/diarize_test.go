package speaker

import (
	"bytes"
	"context"
	"log"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// part is a stretch of one voice inside a span; a span is a list of parts.
type part struct {
	sec float64
	vec []float32
}

// synth builds windows over spans (one span per entry, 0.5 s apart) the way
// DiarizeFile does: a window's embedding is the unit-length, time-weighted mix
// of the parts it covers plus a little noise.
func synth(spans ...[]part) ([]Window, [][2]float64) {
	rng := rand.New(rand.NewSource(1))
	var wins []Window
	var sp [][2]float64
	t := 0.0
	for si, parts := range spans {
		start := t
		var total float64
		for _, p := range parts {
			total += p.sec
		}
		end := start + total
		sp = append(sp, [2]float64{start, end})
		for a := start; a+DiarWindow <= end+1e-9; a += DiarHop {
			mix := make([]float64, len(parts[0].vec))
			at := start
			for _, p := range parts {
				ov := math.Min(a+DiarWindow, at+p.sec) - math.Max(a, at)
				if ov > 0 {
					for i, x := range p.vec {
						mix[i] += ov * float64(x)
					}
				}
				at += p.sec
			}
			for i := range mix {
				mix[i] += 0.05 * rng.NormFloat64()
			}
			wins = append(wins, Window{Start: a, End: a + DiarWindow, Span: si, Emb: normalizeVec(mix)})
		}
		t = end + 0.5
	}
	return wins, sp
}

func one(sec float64, v []float32) []part { return []part{{sec, v}} }

var (
	voiceAlice = unitv(1, 0, 0, 0)
	voiceBob   = unitv(0, 1, 0, 0)
	voiceCarol = unitv(0, 0, 1, 0)
)

func voicesAB() []Voice {
	return []Voice{{"Alice", voiceAlice}, {"Bob", voiceBob}}
}

// meeting is a long conversation: 20 s turns of Alice, Bob and an unenrolled
// voice, three rounds.
func meeting() [][]part {
	var spans [][]part
	for range 3 {
		spans = append(spans, one(20, voiceAlice), one(20, voiceBob), one(20, voiceCarol))
	}
	return spans
}

func runNames(d *Diarization) map[string]float64 {
	got := map[string]float64{}
	for _, r := range d.Runs {
		got[r.Name] += r.End - r.Start
	}
	return got
}

func TestDiarizeNamesEnrolledAndLettersTheUnknown(t *testing.T) {
	wins, sp := synth(meeting()...)
	d := mustDiarize(wins, sp, voicesAB(), DiarizeParams{MinClusterSec: 30})
	if d.Clusters != 3 {
		t.Fatalf("clusters = %d, want 3", d.Clusters)
	}
	got := runNames(d)
	for _, n := range []string{"Alice", "Bob", "Speaker A"} {
		if got[n] < 55 {
			t.Errorf("%s has %.0f s of speech, want about 60: %v", n, got[n], got)
		}
	}
	for _, r := range d.Runs {
		switch r.Name {
		case "Alice", "Bob":
			if r.NameScore < 0.9 {
				t.Errorf("%s run scores %.2f", r.Name, r.NameScore)
			}
		case "Speaker A":
			if r.NameScore != 0 {
				t.Errorf("unnamed run carries score %.2f", r.NameScore)
			}
		}
		if !r.HasFit || r.Fit < 0.5 {
			t.Errorf("run %+v: fit %.2f, want a clear one", r, r.Fit)
		}
	}
}

func TestDiarizeWithoutVoicesLettersBySpeechTime(t *testing.T) {
	spans := [][]part{one(20, voiceAlice), one(20, voiceBob), one(20, voiceBob), one(20, voiceBob),
		one(20, voiceCarol), one(20, voiceCarol), one(20, voiceAlice)}
	wins, sp := synth(spans...)
	d := mustDiarize(wins, sp, nil, DiarizeParams{MinClusterSec: 30})
	got := runNames(d)
	// Bob 60 s -> A, Alice 40 s and Carol 40 s -> B and C, in order of speech time (a tie keeps appearance order).
	if len(got) != 3 || got["Speaker A"] < 55 || got["Speaker B"] < 35 || got["Speaker C"] < 35 {
		t.Fatalf("names: %v", got)
	}
	if d.Names[d.Runs[len(d.Runs)-1].Cluster] != "Speaker B" {
		t.Errorf("last span (Alice, 40 s, first to appear) should be Speaker B: %v", d.Names)
	}
}

func TestDiarizeShortBackChannelKeepsTheTurnsSpeaker(t *testing.T) {
	// Bob says "yes" for 0.8 s in the middle of Alice's long turn.
	talk := []part{{9.6, voiceAlice}, {0.8, voiceBob}, {9.6, voiceAlice}}
	spans := [][]part{talk, one(20, voiceBob), talk, one(20, voiceBob), talk, one(20, voiceBob)}
	wins, sp := synth(spans...)
	d := mustDiarize(wins, sp, voicesAB(), DiarizeParams{MinClusterSec: 30})
	n := 0
	for _, r := range d.Runs {
		if r.Span%2 == 0 {
			n++
			if r.Name != "Alice" {
				t.Errorf("run %+v inside Alice's turn is %s", r, r.Name)
			}
		}
	}
	if n != 3 {
		t.Errorf("Alice's three long turns gave %d runs, want 3 (one each)", n)
	}
}

func TestDiarizeSplitsAStretchWhereTheVoiceChanges(t *testing.T) {
	// One 20 s stretch: Alice, then a 3 s answer by Bob, then Alice again.
	mixed := []part{{8.5, voiceAlice}, {3, voiceBob}, {8.5, voiceAlice}}
	spans := [][]part{mixed, one(20, voiceAlice), one(20, voiceBob), one(20, voiceBob), one(20, voiceAlice)}
	wins, sp := synth(spans...)
	d := mustDiarize(wins, sp, voicesAB(), DiarizeParams{MinClusterSec: 30})
	var first []Run
	for _, r := range d.Runs {
		if r.Span == 0 {
			first = append(first, r)
		}
	}
	if len(first) != 3 || first[0].Name != "Alice" || first[1].Name != "Bob" || first[2].Name != "Alice" {
		t.Fatalf("stretch 0 runs: %+v", first)
	}
	if got := first[1].End - first[1].Start; got < 2.0 || got > 4.5 {
		t.Errorf("Bob's answer lasts %.1f s, want about 3 s", got)
	}
	if first[0].End != first[1].Start || first[1].End != first[2].Start || first[2].End != sp[0][1] {
		t.Errorf("runs must tile the stretch: %+v, span %v", first, sp[0])
	}
}

func TestDiarizeNamingIsOneToOne(t *testing.T) {
	// Alice's profile lies between two clearly different clusters: both are
	// near it (cosine 0.71), but only the closer one may take the name.
	between := unitv(1, 0.9, 0, 0)
	voices := []Voice{{"Alice", between}}
	spans := [][]part{one(40, unitv(1, 0.05, 0, 0)), one(40, voiceBob), one(40, unitv(1, 0.05, 0, 0)), one(40, voiceBob)}
	wins, sp := synth(spans...)
	d := mustDiarize(wins, sp, voices, DiarizeParams{MinClusterSec: 30})
	if d.Clusters != 2 {
		t.Fatalf("clusters = %d", d.Clusters)
	}
	named, lettered := 0, 0
	for _, n := range d.Names {
		switch {
		case n == "Alice":
			named++
		case strings.HasPrefix(n, "Speaker "):
			lettered++
		}
	}
	if named != 1 || lettered != 1 {
		t.Errorf("names %v: want one Alice and one lettered speaker", d.Names)
	}
}

func TestDiarizeMergeThreshold(t *testing.T) {
	close2 := unitv(0.7, 0.714, 0, 0) // cosine 0.70 to voiceAlice
	spans := [][]part{one(40, voiceAlice), one(40, close2), one(40, voiceAlice), one(40, close2)}
	wins, sp := synth(spans...)
	merged := mustDiarize(wins, sp, nil, DiarizeParams{Merge: 0.65, MinClusterSec: 30})
	apart := mustDiarize(wins, sp, nil, DiarizeParams{Merge: 0.80, MinClusterSec: 30})
	if merged.Clusters != 1 || apart.Clusters != 2 {
		t.Errorf("merge 0.65 gives %d clusters, merge 0.80 gives %d; want 1 and 2", merged.Clusters, apart.Clusters)
	}
	if apart.TopCosine < 0.6 || apart.TopCosine > 0.8 {
		t.Errorf("TopCosine = %.2f, want about 0.70", apart.TopCosine)
	}
}

func TestDiarizeFoldsSmallClusters(t *testing.T) {
	// Carol speaks 10 s in 100 s of speech.
	spans := [][]part{one(45, voiceAlice), one(10, voiceCarol), one(45, voiceBob)}
	wins, sp := synth(spans...)
	folded := mustDiarize(wins, sp, nil, DiarizeParams{MinClusterSec: 30})
	kept := mustDiarize(wins, sp, nil, DiarizeParams{MinClusterSec: 5})
	if folded.Clusters != 2 || kept.Clusters != 3 {
		t.Errorf("min cluster 30 s gives %d clusters, 5 s gives %d; want 2 and 3", folded.Clusters, kept.Clusters)
	}
}

func TestMinClusterSeconds(t *testing.T) {
	cases := []struct{ setting, speech, want float64 }{
		{60, 3600, 60}, // long file: the setting
		{60, 600, 60},
		{60, 300, 30}, // a tenth of the speech
		{60, 120, 12},
		{60, 20, 5}, // never below 5 s
		{0, 3600, 60},
		{10, 3600, 10},
		{3, 20, 3}, // a setting under the floor is the cap
	}
	for _, c := range cases {
		if got := MinClusterSeconds(c.setting, c.speech); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("MinClusterSeconds(%v, %v) = %v, want %v", c.setting, c.speech, got, c.want)
		}
	}
}

func TestSpeakerLetter(t *testing.T) {
	for i, want := range map[int]string{0: "Speaker A", 1: "Speaker B", 25: "Speaker Z", 26: "Speaker AA", 27: "Speaker AB", 701: "Speaker ZZ", 702: "Speaker AAA"} {
		if got := SpeakerLetter(i); got != want {
			t.Errorf("SpeakerLetter(%d) = %q, want %q", i, got, want)
		}
	}
}

func TestDiarizeNoWindows(t *testing.T) {
	if d := mustDiarize(nil, nil, nil, DiarizeParams{}); d.Clusters != 0 || len(d.Runs) != 0 {
		t.Errorf("empty input: %+v", d)
	}
}

// pcmEmbed derives a voice from the audio: samples carry a voice tag (1, 2,
// 3), the embedding is the share of each tag plus a little noise.
type pcmEmbed struct{ rng *rand.Rand }

func (e *pcmEmbed) Embed(pcm []int16) ([]float32, error) {
	mix := make([]float64, 4)
	for _, s := range pcm {
		mix[s-1]++
	}
	for i := range mix {
		mix[i] = mix[i]/float64(len(pcm)) + 0.02*e.rng.NormFloat64()
	}
	return normalizeVec(mix), nil
}

// pcmOf renders turns (seconds, voice tag) as audio.
func pcmOf(turns ...[2]float64) ([]int16, [][2]int) {
	var pcm []int16
	var spans [][2]int
	for _, t := range turns {
		start := len(pcm)
		for range int(t[0] * sampleRate) {
			pcm = append(pcm, int16(t[1]))
		}
		spans = append(spans, [2]int{start, len(pcm)})
	}
	return pcm, spans
}

func newLabeler(voices ...Voice) *Labeler {
	reg := &Registry{}
	for _, v := range voices {
		_ = reg.Enroll(v.Name, [][]float32{v.Vec})
	}
	return &Labeler{Emb: &pcmEmbed{rand.New(rand.NewSource(3))}, Reg: reg, MinClusterSec: 30}
}

func TestDiarizeFileNamesTurnsAndReportsScores(t *testing.T) {
	var turns [][2]float64
	for range 3 {
		turns = append(turns, [2]float64{20, 1}, [2]float64{20, 2}, [2]float64{20, 3})
	}
	pcm, spans := pcmOf(turns...)
	got, err := newLabeler(voicesAB()...).DiarizeFile(context.Background(), pcm, spans)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(spans) {
		t.Fatalf("%d span results for %d spans", len(got), len(spans))
	}
	want := []string{"Alice", "Bob", "Speaker A"}
	for i, ts := range got {
		if len(ts) != 1 || ts[0].Name != want[i%3] {
			t.Fatalf("span %d: %+v, want one %s turn", i, ts, want[i%3])
		}
		if ts[0].Start != 0 || ts[0].End < 19*time.Second || ts[0].End > 20*time.Second {
			t.Errorf("span %d turn %v-%v: offsets are inside the span", i, ts[0].Start, ts[0].End)
		}
		if ts[0].Fit == nil {
			t.Errorf("span %d: fit missing", i)
		}
		if i%3 == 2 && ts[0].Score != 0 {
			t.Errorf("an unnamed speaker carries score %.2f", ts[0].Score)
		}
		if i%3 != 2 && ts[0].Score < 0.9 {
			t.Errorf("%s scores %.2f", ts[0].Name, ts[0].Score)
		}
	}
}

func TestDiarizeFileOneSpeakerFallsBackWhenVoicesAreEnrolled(t *testing.T) {
	pcm, spans := pcmOf([2]float64{40, 1}, [2]float64{40, 1}, [2]float64{40, 1})
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(log.Writer())
	got, err := newLabeler(voicesAB()...).DiarizeFile(context.Background(), pcm, spans)
	if err != nil || got != nil {
		t.Fatalf("got %v, %v; want nil, nil (per-stretch fallback)", got, err)
	}
	if !strings.Contains(buf.String(), "only one speaker") {
		t.Errorf("the fallback is not logged: %q", buf.String())
	}
	// Without voices a single speaker is a result, not a fallback.
	got, err = newLabeler().DiarizeFile(context.Background(), pcm, spans)
	if err != nil || len(got) != 3 || len(got[0]) != 1 || got[0][0].Name != "Speaker A" {
		t.Fatalf("no voices enrolled: %+v, %v", got, err)
	}
}

func TestDiarizeFileWarnsWhenTheTwoLargestSpeakersAreClose(t *testing.T) {
	// Cosine 0.62 between the two voices: apart, but within 0.05 of 0.65.
	pcm, spans := pcmOf([2]float64{40, 1}, [2]float64{40, 2}, [2]float64{40, 1}, [2]float64{40, 2})
	l := newLabeler()
	l.Emb = fixedVoices{1: unitv(1, 0, 0, 0), 2: unitv(0.62, 0.785, 0, 0)}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(log.Writer())
	if _, err := l.DiarizeFile(context.Background(), pcm, spans); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "are close") {
		t.Errorf("no warning for close speakers: %q", buf.String())
	}
	buf.Reset()
	l.Emb = fixedVoices{1: unitv(1, 0, 0, 0), 2: unitv(0, 1, 0, 0)}
	if _, err := l.DiarizeFile(context.Background(), pcm, spans); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "are close") {
		t.Errorf("warning for distant speakers: %q", buf.String())
	}
}

// fixedVoices maps the tag of the first sample to a fixed embedding.
type fixedVoices map[int16][]float32

func (f fixedVoices) Embed(pcm []int16) ([]float32, error) { return f[pcm[0]], nil }

func TestDiarizeFileStopsOnACancelledContext(t *testing.T) {
	pcm, spans := pcmOf([2]float64{20, 1})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newLabeler().DiarizeFile(ctx, pcm, spans); err == nil {
		t.Error("a cancelled context must stop the embedding")
	}
}

func mustDiarize(wins []Window, spans [][2]float64, voices []Voice, p DiarizeParams) *Diarization {
	d, err := DiarizeWindows(context.Background(), wins, spans, voices, p)
	if err != nil {
		panic(err)
	}
	return d
}

func TestDiarizeWindowsStopsOnACancelledContext(t *testing.T) {
	wins, sp := synth(meeting()...)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DiarizeWindows(ctx, wins, sp, nil, DiarizeParams{}); err == nil {
		t.Error("a cancelled context must stop the clustering")
	}
}
