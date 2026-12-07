package core

import "math"

const (
	// MinDetectSpeech is the speech duration below which language detection
	// is skipped: on a clip this short whisper's guess is unreliable (a
	// single word heard as English at 0.7), so the first listed language is
	// used.
	MinDetectSpeech = 3 * SampleRate
	// SampleRate is the rate of the PCM the plugin decodes to.
	SampleRate = 16000

	speechFrame    = SampleRate / 50 // 20 ms
	speechRunMin   = 5               // frames in a row that make speech (100 ms)
	speechPadding  = 10              // frames kept before the first speech (200 ms)
	speechAbsFloor = 100.0           // frame RMS never counted as speech
	speechRelative = 0.05            // of the loudest frame's RMS
)

// SpeechSpan returns the sample range [start, end) from the first to the last
// stretch of audio that is clearly louder than the background, found with a
// cheap per-frame energy threshold relative to the loudest frame. It is not a
// VAD: it only has to tell digital or room silence from sound. ok is false when
// no such stretch exists.
func SpeechSpan(pcm []int16) (start, end int, ok bool) {
	n := len(pcm) / speechFrame
	if n == 0 {
		return 0, 0, false
	}
	rms := make([]float64, n)
	peak := 0.0
	for f := 0; f < n; f++ {
		var sum float64
		for _, v := range pcm[f*speechFrame : (f+1)*speechFrame] {
			sum += float64(v) * float64(v)
		}
		rms[f] = math.Sqrt(sum / speechFrame)
		if rms[f] > peak {
			peak = rms[f]
		}
	}
	thr := math.Max(speechAbsFloor, peak*speechRelative)
	first, last, run := -1, -1, 0
	for f, r := range rms {
		if r > thr {
			run++
			if run >= speechRunMin {
				if first < 0 {
					first = f - run + 1
				}
				last = f
			}
		} else {
			run = 0
		}
	}
	if first < 0 {
		return 0, 0, false
	}
	first -= speechPadding
	if first < 0 {
		first = 0
	}
	return first * speechFrame, (last + 1) * speechFrame, true
}
