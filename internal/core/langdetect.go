package core

import "context"

// LanguageDetector is implemented by engines that can tell which language is
// spoken (whisper.cpp). DetectLanguage returns the most probable of the
// candidate codes for the audio, or "" when none of them is a language the
// model knows.
type LanguageDetector interface {
	DetectLanguage(ctx context.Context, pcm []int16, candidates []string) (string, error)
}

// MinCandidateProb is the probability a candidate language needs to be picked
// by detection. Clear speech in a candidate language scores above 0.9; below
// this no candidate stands out and the first listed one is used instead.
const MinCandidateProb float32 = 0.1

// BestCandidate returns the candidate with the highest probability. prob
// reports the probability of a code and whether the model knows it. Ties go to
// the earlier candidate. It returns "" when no candidate is known.
func BestCandidate(candidates []string, prob func(code string) (float32, bool)) string {
	best, bestP := "", float32(-1)
	for _, c := range candidates {
		if p, ok := prob(c); ok && p > bestP {
			best, bestP = c, p
		}
	}
	return best
}
