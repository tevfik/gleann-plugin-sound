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

func TestChooseCandidateFloor(t *testing.T) {
	probs := map[string]float32{"tr": 0.022, "en": 0.034, "hu": 0.287, "de": 0.10, "fr": 0.099}
	p := func(c string) (float32, bool) { v, ok := probs[c]; return v, ok }
	for _, tc := range []struct {
		cands []string
		want  string
	}{
		{[]string{"tr", "en"}, ""}, // nothing reaches 0.1: the caller uses the first
		{[]string{"tr", "en", "hu"}, "hu"},
		{[]string{"fr", "de"}, "de"}, // exactly the floor counts
		{[]string{"fr"}, ""},         // just below it does not
		{[]string{"xx"}, ""},
	} {
		if got := ChooseCandidate(tc.cands, p, 0); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.cands, got, tc.want)
		}
	}
}

// The review cases: another language dominates the detection. Whatever the
// order of the list, the result is "" (the caller then takes the first listed).
func TestChooseCandidateRelativeGuard(t *testing.T) {
	cases := []struct {
		name  string
		probs map[string]float32
		top   float32
		want  string // for any order of tr,en
	}{
		{"politikaci medium: ro dominates", map[string]float32{"tr": 0.074, "en": 0.086}, 0.705, ""},
		{"suriyeli base: en at the floor, ja leads", map[string]float32{"tr": 0.066, "en": 0.100}, 0.208, ""},
		{"politikaci small: tr clear", map[string]float32{"tr": 0.607, "en": 0.104}, 0.607, "tr"},
		// 0.185 is just under half of 0.379: the guard hands it to the first listed.
		{"politikaci base: ko leads, tr just under half", map[string]float32{"tr": 0.185, "en": 0.064}, 0.379, ""},
		{"normal Turkish", map[string]float32{"tr": 0.99, "en": 0.001}, 0.99, "tr"},
		{"normal English", map[string]float32{"tr": 0.0, "en": 0.94}, 0.94, "en"},
		{"exactly half of the top counts", map[string]float32{"tr": 0.2, "en": 0.1}, 0.4, "tr"},
		{"just under half does not", map[string]float32{"tr": 0.199, "en": 0.1}, 0.4, ""},
	}
	for _, tc := range cases {
		p := func(c string) (float32, bool) { v, ok := tc.probs[c]; return v, ok }
		for _, order := range [][]string{{"tr", "en"}, {"en", "tr"}} {
			if got := ChooseCandidate(order, p, tc.top); got != tc.want {
				t.Errorf("%s %v: %q, want %q", tc.name, order, got, tc.want)
			}
		}
	}
}
