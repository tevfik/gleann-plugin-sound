package speaker

import (
	"context"
	"testing"
)

type fixedEmbed []float32

func (f fixedEmbed) Embed([]int16) ([]float32, error) { return f, nil }

// Embeddings without any content leave the file undiarized instead of crashing.
func TestDiarizeEmptyEmbeddings(t *testing.T) {
	l := &Labeler{Emb: fixedEmbed(make([]float32, 4)), Reg: &Registry{}}
	n := 5 * sampleRate
	turns, err := l.DiarizeFile(context.Background(), make([]int16, n), [][2]int{{0, n}})
	if err != nil || len(turns) != 1 || turns[0] != nil {
		t.Errorf("turns = %v, err = %v; want none", turns, err)
	}
}

// Voices enrolled with another speaker model match nobody, with a score that is
// a cosine.
func TestVoicesOfAnotherModel(t *testing.T) {
	l := &Labeler{Emb: fixedEmbed{1, 0}, Reg: &Registry{Profiles: []Profile{{Name: "Alice", Vec: []float32{1, 0, 0}}}}}
	if m := l.LabelDetail(make([]int16, 3*sampleRate)); m.Name != UnknownName || m.Score != 0 || m.Best != "" {
		t.Errorf("match = %+v", m)
	}
}
