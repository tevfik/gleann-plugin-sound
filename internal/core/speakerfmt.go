package core

import (
	"fmt"
	"math"
)

// SpeakerMatch is the verdict of a SpeakerLabeler for one stretch of audio.
type SpeakerMatch struct {
	// Name is the enrolled name, "?" for an unmatched stretch, "Speaker N" in
	// the unnumbered mode and "" when the audio was too short to tell.
	Name string
	// Score is the cosine similarity behind Name: to the named voice, or, for
	// "?", to the closest enrolled voice. 0 in the unnumbered "Speaker N" mode.
	Score float64
	// Best is the closest enrolled name of an unmatched ("?") stretch; "" when
	// the stretch was matched or no voice is enrolled.
	Best string
}

// SpeakerDetailLabeler is a SpeakerLabeler that also reports the closest
// enrolled voice of an unmatched stretch. Labelers that only implement
// SpeakerLabeler are handled by LabelPCM.
type SpeakerDetailLabeler interface {
	SpeakerLabeler
	LabelDetail(pcm []int16) SpeakerMatch
}

// LabelPCM labels pcm with l, using LabelDetail when l has it.
func LabelPCM(l SpeakerLabeler, pcm []int16) SpeakerMatch {
	if d, ok := l.(SpeakerDetailLabeler); ok {
		return d.LabelDetail(pcm)
	}
	name, score := l.Label(pcm)
	return SpeakerMatch{Name: name, Score: score}
}

// RoundScore rounds a cosine score to the two decimals that are reported.
// A negative zero (a tiny negative cosine) is reported as 0.
func RoundScore(s float64) float64 {
	r := math.Round(s*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

// ScorePtr is the reported score of a labelled stretch, for the JSON fields:
// the rounded raw score, present even when it rounds to 0, and nil when there
// is none to report: no name, or the unnumbered "Speaker N" mode, whose score
// is exactly 0.
func ScorePtr(name string, raw float64) *float64 {
	if name == "" || raw == 0 {
		return nil
	}
	r := RoundScore(raw)
	return &r
}

// FormatSpeaker renders a speaker name for human-readable text. With show off
// it is the name unchanged. With show on a matched name carries its score
// ("Tevfik (0.82)"), an unmatched stretch the closest candidate ("? (Savas
// 0.41)", or "?" alone without one) and a name without a score (the
// unnumbered "Speaker N" mode) stays as it is, and a score that rounds to 0 is
// still shown. An empty name stays empty.
func FormatSpeaker(name string, score *float64, best string, show bool) string {
	if !show || name == "" {
		return name
	}
	if score == nil {
		return name
	}
	if name == "?" {
		if best == "" {
			return name
		}
		return fmt.Sprintf("? (%s %.2f)", best, *score)
	}
	return fmt.Sprintf("%s (%.2f)", name, *score)
}

// SpeakerText is FormatSpeaker for a segment.
func (s Segment) SpeakerText(show bool) string {
	return FormatSpeaker(s.Speaker, s.SpeakerScore, s.SpeakerBest, show)
}
