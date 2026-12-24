package evaluate

import "testing"

func TestErrorRates(t *testing.T) {
	for _, c := range []struct {
		name, ref, hyp string
		wer, cer       float64
	}{
		{"equal", "Hello, world!", "hello world", 0, 0},
		{"one of two words", "hello world", "hello word", 0.5, 0.1},
		{"nothing said", "", "", 0, 0},
		{"nothing recognised", "one two", "", 1, 1},
		// Vowel signs are marks, not letters; they still tell words apart.
		{"vowel sign", "की", "का", 1, 0.5},
		{"vowel sign inside", "किताब", "कताब", 1, 0.2},
		{"dotted capital I", "İstanbul", "istanbul", 0, 0},
	} {
		if got := CalculateWER(c.ref, c.hyp); got != c.wer {
			t.Errorf("%s: WER = %v, want %v", c.name, got, c.wer)
		}
		if got := CalculateCER(c.ref, c.hyp); got != c.cer {
			t.Errorf("%s: CER = %v, want %v", c.name, got, c.cer)
		}
	}
}
