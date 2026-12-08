package speaker

import (
	"math"
	"path/filepath"
	"testing"
)

// fakeEmbed maps a tag stored in the first sample to a fixed direction, so the
// labelling logic can be tested without a model.
type fakeEmbed struct{ dirs map[int16][]float32 }

func (f fakeEmbed) Embed(pcm []int16) ([]float32, error) { return f.dirs[pcm[0]], nil }

func unitv(xs ...float64) []float32 {
	var n float64
	for _, x := range xs {
		n += x * x
	}
	n = math.Sqrt(n)
	out := make([]float32, len(xs))
	for i, x := range xs {
		out[i] = float32(x / n)
	}
	return out
}

func clip(tag int16) []int16 {
	p := make([]int16, 3*sampleRate)
	p[0] = tag
	return p
}

func TestLabelerWithEnrolledVoices(t *testing.T) {
	emb := fakeEmbed{dirs: map[int16][]float32{
		1: unitv(1, 0.1, 0), // Ayşe, slightly off her profile
		2: unitv(0, 1, 0.1), // Mehmet
		3: unitv(0, 0, 1),   // stranger / TV
	}}
	reg := &Registry{path: filepath.Join(t.TempDir(), "s.json")}
	if err := reg.Enroll("Ayşe", [][]float32{unitv(1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Enroll("Mehmet", [][]float32{unitv(0, 1, 0)}); err != nil {
		t.Fatal(err)
	}
	l := &Labeler{Emb: emb, Reg: reg}
	for tag, want := range map[int16]string{1: "Ayşe", 2: "Mehmet", 3: UnknownName} {
		if got, _ := l.Label(clip(tag)); got != want {
			t.Errorf("tag %d labelled %q, want %q", tag, got, want)
		}
	}
	if name, _ := l.Label(make([]int16, sampleRate)); name != "" {
		t.Errorf("1 s of audio must not be labelled, got %q", name)
	}

	// Dictation judges shorter audio, with a stricter threshold.
	l.MinSamples = sampleRate
	short := make([]int16, sampleRate)
	short[0] = 2
	if name, _ := l.Label(short); name != "Mehmet" {
		t.Errorf("1 s with MinSamples 1 s labelled %q", name)
	}
	l.Threshold = 0.999 // Ayşe's clip scores 0.995
	if name, _ := l.Label(clip(1)); name != UnknownName {
		t.Errorf("a voice slightly off its profile passed a strict threshold: %q", name)
	}
}

func TestLabelerFallbackNumbersVoices(t *testing.T) {
	emb := fakeEmbed{dirs: map[int16][]float32{1: unitv(1, 0), 2: unitv(0, 1), 3: unitv(1, 0.1)}}
	l := &Labeler{Emb: emb, Reg: &Registry{}}
	var got []string
	for _, tag := range []int16{1, 2, 3, 2} {
		n, _ := l.Label(clip(tag))
		got = append(got, n)
	}
	want := []string{"Speaker 1", "Speaker 2", "Speaker 1", "Speaker 2"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("labels %v, want %v", got, want)
		}
	}
}

func TestRegistryPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "speakers.json")
	r, err := LoadRegistry(path)
	if err != nil || r.Len() != 0 {
		t.Fatalf("empty registry: %v %d", err, r.Len())
	}
	_ = r.Enroll("Ali", [][]float32{unitv(1, 0), unitv(0.9, 0.1)})
	_ = r.Enroll("ali", [][]float32{unitv(0, 1)}) // same name (case-insensitive) replaces
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	r2, err := LoadRegistry(path)
	if err != nil || r2.Len() != 1 {
		t.Fatalf("reload: %v len=%d", err, r2.Len())
	}
	if name, score := r2.Match(unitv(0, 1)); name != "ali" || score < 0.99 {
		t.Errorf("match = %q %.2f", name, score)
	}
	if !r2.Remove("ALI") || r2.Remove("ali") {
		t.Error("Remove should succeed once, case-insensitively")
	}
}

// contentEmbed maps the value of the sample in the middle of the window to a
// voice, so synthetic "speakers" can occupy stretches of a buffer.
type contentEmbed struct{ dirs map[int16][]float32 }

func (c contentEmbed) Embed(pcm []int16) ([]float32, error) { return c.dirs[pcm[len(pcm)/2]], nil }

func stretch(v int16, sec float64) []int16 {
	p := make([]int16, int(sec*sampleRate))
	for i := range p {
		p[i] = v
	}
	return p
}

func TestTurnsFindsSpeakerChange(t *testing.T) {
	emb := contentEmbed{dirs: map[int16][]float32{1: unitv(1, 0, 0), 2: unitv(0, 1, 0), 3: unitv(0, 0, 1)}}
	reg := &Registry{}
	_ = reg.Enroll("Ayşe", [][]float32{unitv(1, 0, 0)})
	_ = reg.Enroll("Mehmet", [][]float32{unitv(0, 1, 0)})
	l := &Labeler{Emb: emb, Reg: reg}

	var pcm []int16
	pcm = append(pcm, stretch(1, 6)...) // Ayşe 0-6 s
	pcm = append(pcm, stretch(2, 5)...) // Mehmet 6-11 s
	turns := l.Turns(pcm)
	if len(turns) != 2 {
		t.Fatalf("want 2 turns, got %+v", turns)
	}
	if turns[0].Name != "Ayşe" || turns[1].Name != "Mehmet" {
		t.Errorf("names: %+v", turns)
	}
	if b := turns[0].End.Seconds(); b < 5.0 || b > 7.0 {
		t.Errorf("boundary at %.2f s, want about 6 s", b)
	}
	if turns[0].End != turns[1].Start || turns[1].End.Seconds() < 10.9 {
		t.Errorf("turns must tile the utterance: %+v", turns)
	}

	// One speaker, a brief interjection, and short audio: no split.
	if got := l.Turns(stretch(1, 9)); got != nil {
		t.Errorf("single speaker must not split: %+v", got)
	}
	blip := append(append(stretch(1, 4), stretch(2, 1)...), stretch(1, 4)...)
	if got := l.Turns(blip); got != nil {
		t.Errorf("a 1 s interjection should be absorbed: %+v", got)
	}
	if got := l.Turns(stretch(2, 3)); got != nil {
		t.Errorf("short audio must not split: %+v", got)
	}
	// Without enrolled voices there are no stable labels to split on.
	if got := (&Labeler{Emb: emb, Reg: &Registry{}}).Turns(pcm); got != nil {
		t.Errorf("no enrolled voices: %+v", got)
	}
}

func TestLabelDetailReportsClosestVoice(t *testing.T) {
	emb := fakeEmbed{dirs: map[int16][]float32{
		1: unitv(1, 0.1, 0),
		3: unitv(0.3, 0, 1), // matches nobody, closest to Ayşe
	}}
	reg := &Registry{path: filepath.Join(t.TempDir(), "s.json")}
	if err := reg.Enroll("Ayşe", [][]float32{unitv(1, 0, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Enroll("Mehmet", [][]float32{unitv(0, 1, 0)}); err != nil {
		t.Fatal(err)
	}
	l := &Labeler{Emb: emb, Reg: reg}
	if m := l.LabelDetail(clip(1)); m.Name != "Ayşe" || m.Best != "" || m.Score < 0.9 {
		t.Errorf("matched: %+v", m)
	}
	m := l.LabelDetail(clip(3))
	if m.Name != UnknownName || m.Best != "Ayşe" || m.Score <= 0 || m.Score >= DefaultThreshold {
		t.Errorf("unmatched: %+v", m)
	}
	// Unnumbered mode has no candidate and no score.
	n := &Labeler{Emb: emb}
	if m := n.LabelDetail(clip(1)); m.Name != "Speaker 1" || m.Score != 0 || m.Best != "" {
		t.Errorf("numbered: %+v", m)
	}
}

// A turn's score is measured on the turn's own audio. Smoothing and absorbing
// short runs relabel windows, so a mean of the windows' raw cosines could put
// "? (Savaş 0.40)" above the threshold or "Tevfik (0.31)" below it.
func TestTurnScoreIsMeasuredOnTheTurnAudio(t *testing.T) {
	emb := contentEmbed{dirs: map[int16][]float32{
		1: {0.3, 0, 0.9539392},     // cosine 0.30 to Savaş / Tevfik, 0 to Mehmet
		2: {0.6, 0, 0.8},           // cosine 0.60 to Savaş
		3: {0, 1, 0},               // Mehmet
		4: {0.9, 0, 0.43588990},    // cosine 0.90 to Tevfik
		5: {0.45, 0.45, 0.7714286}, // between the two, fallback test
	}}
	enrol := func(names ...string) *Registry {
		reg := &Registry{}
		for _, n := range names {
			v := unitv(1, 0, 0)
			if n == "Mehmet" {
				v = unitv(0, 1, 0)
			}
			if err := reg.Enroll(n, [][]float32{v}); err != nil {
				t.Fatal(err)
			}
		}
		return reg
	}
	cat := func(parts ...[]int16) []int16 {
		var out []int16
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	near := func(got, want float64) bool { return got > want-0.005 && got < want+0.005 }

	// "?" turn that absorbed a 1 s stretch of 0.60 windows: still 0.30 to Savaş.
	l := &Labeler{Emb: emb, Reg: enrol("Savaş", "Mehmet")}
	turns := l.Turns(cat(stretch(1, 1), stretch(2, 1), stretch(1, 4), stretch(3, 6)))
	if len(turns) != 2 || turns[0].Name != UnknownName || turns[0].Best != "Savaş" ||
		!near(turns[0].Score, 0.30) || turns[0].Score >= DefaultThreshold {
		t.Fatalf("unmatched turn: %+v", turns)
	}
	if turns[1].Name != "Mehmet" || turns[1].Best != "" || !near(turns[1].Score, 1) {
		t.Errorf("matched turn: %+v", turns[1])
	}

	// [? 0.30, Savaş 0.60, ? 0.30]: each turn keeps its own cosine and Best is
	// the cosine to Best.
	turns = l.Turns(cat(stretch(1, 6), stretch(2, 6), stretch(1, 6)))
	if len(turns) != 3 {
		t.Fatalf("want 3 turns: %+v", turns)
	}
	if turns[0].Name != UnknownName || !near(turns[0].Score, 0.30) || turns[0].Best != "Savaş" ||
		turns[1].Name != "Savaş" || !near(turns[1].Score, 0.60) || turns[1].Best != "" ||
		turns[2].Name != UnknownName || !near(turns[2].Score, 0.30) {
		t.Errorf("turns: %+v", turns)
	}

	// A named turn that absorbed 0.30 windows is not dragged below its score.
	l = &Labeler{Emb: emb, Reg: enrol("Tevfik", "Mehmet")}
	turns = l.Turns(cat(stretch(4, 1), stretch(1, 1), stretch(4, 4), stretch(3, 6)))
	if len(turns) != 2 || turns[0].Name != "Tevfik" || !near(turns[0].Score, 0.90) {
		t.Fatalf("named turn: %+v", turns)
	}

	// The run's name wins even when another voice is closer to the turn audio.
	l = &Labeler{Emb: emb, Reg: enrol("Tevfik", "Mehmet")}
	turns = l.Turns(cat(stretch(4, 1), stretch(5, 1), stretch(4, 4), stretch(3, 6)))
	if len(turns) != 2 || turns[0].Name != "Tevfik" || turns[0].Best != "" {
		t.Fatalf("named turn: %+v", turns)
	}
}

// failingEmbed embeds windows but refuses turn-sized audio, as a turn too
// short to embed would; the score then falls back to the matching windows.
type failingEmbed struct{ contentEmbed }

func (f failingEmbed) Embed(pcm []int16) ([]float32, error) {
	if len(pcm) != turnWindow {
		return nil, errShort
	}
	return f.contentEmbed.Embed(pcm)
}

var errShort = &shortErr{}

type shortErr struct{}

func (*shortErr) Error() string { return "too short" }

func TestTurnScoreFallsBackToMatchingWindows(t *testing.T) {
	base := contentEmbed{dirs: map[int16][]float32{
		1: {0.3, 0, 0.9539392}, 2: {0.6, 0, 0.8}, 3: {0, 1, 0},
	}}
	reg := &Registry{}
	_ = reg.Enroll("Savaş", [][]float32{unitv(1, 0, 0)})
	_ = reg.Enroll("Mehmet", [][]float32{unitv(0, 1, 0)})
	l := &Labeler{Emb: failingEmbed{base}, Reg: reg}
	var pcm []int16
	for _, p := range [][]int16{stretch(1, 1), stretch(2, 1), stretch(1, 4), stretch(3, 6)} {
		pcm = append(pcm, p...)
	}
	turns := l.Turns(pcm)
	// Only windows labelled "?" with Savaş closest count for the "?" turn: the
	// 0.60 windows (raw label Savaş) are left out.
	if len(turns) != 2 || turns[0].Name != UnknownName || turns[0].Best != "Savaş" ||
		turns[0].Score < 0.299 || turns[0].Score > 0.301 {
		t.Fatalf("fallback: %+v", turns)
	}
}
