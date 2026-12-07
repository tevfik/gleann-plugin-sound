package core

import (
	"math"
	"sort"
)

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
	speechAbsFloor = 2.0             // frame RMS never counted as speech (digital silence)
	speechRelative = 0.01            // of the loudest frame's RMS
	speechNoiseMul = 3.0             // times the quiet end (10th percentile) of the frame RMS
)

// speechStatFrames bounds the frames (60 s) the loudness statistics are taken
// from (counted from the first sound), so a loud event late in a long recording
// cannot lift the threshold for its opening.
const speechStatFrames = 60 * 50

// SpeechSpan returns the sample range [start, end) from the first to the last
// stretch of audio that is clearly louder than the background (pauses between
// them and a 200 ms lead-in are included), found with a cheap per-frame energy
// threshold relative to the clip's loud frames and its background level. It is
// not a VAD: it only has to tell silence from sound.
//
// ok is false only for a clip that is truly silent. When the clip has sound
// but no stretch stands out clearly (noise throughout, one transient), the
// whole clip is returned: in doubt the audio counts as speech and detection
// simply runs.
func SpeechSpan(pcm []int16) (start, end int, ok bool) {
	n := len(pcm) / speechFrame
	if n == 0 {
		return 0, 0, false
	}
	rms := make([]float64, n)
	for f := 0; f < n; f++ {
		fr := pcm[f*speechFrame : (f+1)*speechFrame]
		var mean float64
		for _, v := range fr {
			mean += float64(v)
		}
		mean /= speechFrame
		var sum float64
		for _, v := range fr {
			d := float64(v) - mean // a DC offset is not sound
			sum += d * d
		}
		rms[f] = math.Sqrt(sum / speechFrame)
	}
	// The statistics window starts at the first frame above the floor, so a
	// long digital-silence lead-in (over 60 s) does not fill it.
	lead, loud := n, 0
	for f, r := range rms {
		if r > speechAbsFloor {
			if lead == n {
				lead = f
			}
			loud++
		}
	}
	if loud < speechRunMin { // silent, or only a click
		return 0, 0, false
	}
	stat := rms[lead:]
	if len(stat) > speechStatFrames {
		stat = stat[:speechStatFrames]
	}
	sorted := append([]float64(nil), stat...)
	sort.Float64s(sorted)
	// The loud reference is the 99th percentile, not the maximum: one
	// transient must not move the thresholds. Real recordings can be very
	// quiet (a whole clip with a peak frame RMS of 45), so no fixed level is
	// safe: the threshold follows the clip's own loud frames and background.
	peak := sorted[len(sorted)*99/100]
	if peak <= speechAbsFloor {
		return 0, 0, false
	}
	// The background term is capped at 15% of the peak so a clip that is noisy
	// throughout (an old radio recording) still has frames above it.
	noise := math.Min(speechNoiseMul*sorted[len(sorted)/10], 0.15*peak)
	thr := math.Max(speechAbsFloor, math.Max(peak*speechRelative, noise))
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
		return 0, n * speechFrame, true
	}
	first -= speechPadding
	if first < 0 {
		first = 0
	}
	return first * speechFrame, (last + 1) * speechFrame, true
}
