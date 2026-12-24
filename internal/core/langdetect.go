package core

import "context"

// LanguageTranscriber is implemented by engines that take the language per
// call, without touching state shared with other callers (whisper.cpp builds
// its parameters for every call). Only such engines honour the per-request
// "language" of /convert. Engines that fix the language when a helper or a
// session starts (tc, nemotron, onnx) do not implement it: /convert ignores the
// field for them and uses the server's language. The openai backend takes it per
// request through pipeline.LangFileTranscriber instead.
type LanguageTranscriber interface {
	// PerRequestLanguage reports whether the language can be chosen per call.
	// It must not wait for a running transcription: /convert asks before it
	// queues, where a caller that left is noticed.
	PerRequestLanguage() bool
	// ResolveLanguage returns the canonical code the engine uses for code
	// (a region form such as "pt-br" gives "pt"), or false when the model
	// does not know the language.
	ResolveLanguage(code string) (string, bool)
	// TranscribeSegmentsLang transcribes 16 kHz mono PCM in lang ("" = detect).
	// It names the language used with NoteLanguage.
	TranscribeSegmentsLang(ctx context.Context, pcm []int16, lang string) ([]Segment, error)
}

// LanguageDetector is implemented by engines that can tell which language is
// spoken (whisper.cpp). DetectLanguage returns the most probable of the
// candidate codes for the audio, or "" when no candidate passes the guards of
// ChooseCandidate (MinCandidateProb and RelativeCandidateProb).
type LanguageDetector interface {
	DetectLanguage(ctx context.Context, pcm []int16, candidates []string) (string, error)
}

// MinCandidateProb is the probability a candidate language needs to be picked
// by detection. It is an absolute probability over all languages the model
// knows, not a share among the candidates: clear speech in a candidate
// language scores above 0.9, and below this no candidate stands out, so the
// first listed one is used instead. A heuristic tuned on short clips.
const MinCandidateProb float32 = 0.1

// BestCandidate returns the candidate with the highest probability. prob
// reports the probability of a code and whether the model knows it. Ties go to
// the earlier candidate. It returns "" when no candidate is known.
func BestCandidate(candidates []string, prob func(code string) (float32, bool)) string {
	best, _ := bestCandidateProb(candidates, prob)
	return best
}

func bestCandidateProb(candidates []string, prob func(code string) (float32, bool)) (string, float32) {
	best, bestP := "", float32(-1)
	for _, c := range candidates {
		if p, ok := prob(c); ok && p > bestP {
			best, bestP = c, p
		}
	}
	return best, bestP
}

// RelativeCandidateProb is the share of the most probable language overall
// that the best candidate must reach. When another language dominates (ro 0.7
// while tr 0.07 and en 0.09), a candidate that merely clears the absolute floor
// is noise, and the first listed language is the better answer.
const RelativeCandidateProb float32 = 0.5

// ChooseCandidate is BestCandidate with two guards: the best candidate needs
// an absolute probability of at least MinCandidateProb and at least
// RelativeCandidateProb of top, the probability of the most probable language
// overall (any language, not only the candidates). It returns "" otherwise
// (the caller then uses the first candidate).
func ChooseCandidate(candidates []string, prob func(code string) (float32, bool), top float32) string {
	best, p := bestCandidateProb(candidates, prob)
	if best == "" || p < MinCandidateProb || p < RelativeCandidateProb*top {
		return ""
	}
	return best
}
