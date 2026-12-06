package core

import "testing"

func TestBestCandidate(t *testing.T) {
	probs := map[string]float32{"tr": 0.2, "en": 0.5, "de": 0.5}
	p := func(c string) (float32, bool) { v, ok := probs[c]; return v, ok }
	for _, tc := range []struct {
		cands []string
		want  string
	}{
		{[]string{"tr", "en"}, "en"},
		{[]string{"de", "en"}, "de"}, // tie: the earlier one
		{[]string{"xx", "tr"}, "tr"}, // unknown skipped
		{[]string{"xx"}, ""},
		{nil, ""},
	} {
		if got := BestCandidate(tc.cands, p); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.cands, got, tc.want)
		}
	}
}
