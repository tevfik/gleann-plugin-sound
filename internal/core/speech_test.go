package core

import (
	"math"
	"testing"
)

// tone returns secs of a 220 Hz sine at the given amplitude.
func tone(secs float64, amp float64) []int16 {
	out := make([]int16, int(secs*SampleRate))
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*220*float64(i)/SampleRate))
	}
	return out
}

func TestSpeechSpan(t *testing.T) {
	cat := func(parts ...[]int16) []int16 {
		var o []int16
		for _, p := range parts {
			o = append(o, p...)
		}
		return o
	}
	sil := func(s float64) []int16 { return make([]int16, int(s*SampleRate)) }
	noise := func(s float64) []int16 { return tone(s, 30) } // room noise, far under speech

	pcm := cat(sil(20), tone(5, 8000), sil(2))
	start, end, ok := SpeechSpan(pcm)
	if !ok || start < 19*SampleRate || start > 20*SampleRate || end < 24*SampleRate || end > 25.1*SampleRate {
		t.Errorf("20 s silence + 5 s tone: %d..%d %v", start, end, ok)
	}
	if got := len(pcm[start:]); got < 5*SampleRate {
		t.Errorf("the trimmed PCM lost speech: %d samples", got)
	}
	if _, _, ok := SpeechSpan(sil(10)); ok {
		t.Error("digital silence reported as speech")
	}
	if _, _, ok := SpeechSpan(nil); ok {
		t.Error("empty PCM reported as speech")
	}
	// Quiet but real speech over low noise is found (threshold is relative).
	pcm = cat(noise(3), tone(4, 1500), noise(1))
	if s, e, ok := SpeechSpan(pcm); !ok || s < 2.5*SampleRate || e-s < 3.9*SampleRate {
		t.Errorf("quiet speech: %d..%d %v", s, e, ok)
	}
	// A very quiet recording (like real clips with a peak frame RMS of 45)
	// still has its speech found, after a silent lead-in.
	if s, e, ok := SpeechSpan(cat(sil(5), tone(5, 60), sil(1))); !ok || s < 4.5*SampleRate || e-s < 4.9*SampleRate {
		t.Errorf("very quiet speech: %d..%d %v", s, e, ok)
	}
	// A click shorter than 100 ms is not speech.
	if _, _, ok := SpeechSpan(cat(sil(3), tone(0.04, 20000), sil(3))); ok {
		t.Error("a click counted as speech")
	}
	// A 1 s word is speech but under MinDetectSpeech.
	if s, e, ok := SpeechSpan(cat(sil(2), tone(1, 8000), sil(2))); !ok || e-s >= MinDetectSpeech {
		t.Errorf("1 s word: %d..%d %v", s, e, ok)
	}
	// Quiet speech (words with pauses) first, much louder speech after it: the
	// start stays at the quiet part. Fails with a relative threshold of 5% of
	// the peak.
	var quiet []int16
	for i := 0; i < 8; i++ {
		quiet = append(quiet, cat(tone(1, 300), sil(1))...)
	}
	if s, _, ok := SpeechSpan(cat(quiet, tone(40, 20000))); !ok || s > SampleRate {
		t.Errorf("quiet then loud: start %d %v", s, ok)
	}
	// A recording that is quiet throughout over a low noise bed (peak frame
	// RMS around 45, like real clips): still read as speech, not as short.
	bed := func(secs float64) []int16 { return tone(secs, 12) }
	if s, e, ok := SpeechSpan(cat(bed(1), tone(8, 60), bed(1))); !ok || e-s < 7*SampleRate {
		t.Errorf("quiet throughout: %d..%d %v", s, e, ok)
	}
}
