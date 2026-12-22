package pipeline

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// FileConfig tunes TranscribeFile.
type FileConfig struct {
	// EndpointSilence merges speech separated by shorter pauses. Default 0.7 s.
	EndpointSilence time.Duration
	// MaxSegment splits longer stretches at the quietest nearby moment; very
	// long inputs hurt accuracy and latency of the refiner. Default 25 s.
	MaxSegment time.Duration
	// Pad is silence kept around each stretch so edges are not clipped. Default 0.25 s.
	Pad time.Duration
	// Corrector is applied to every segment's text.
	Corrector *core.Corrector
	// Speakers, if set, labels each stretch (and splits it at speaker changes
	// when it implements core.TurnSplitter).
	Speakers core.SpeakerLabeler
	// SpeakerMethod is core.SpeakerMethodDiarize (the default, also ""): when
	// Speakers implements core.FileDiarizer the whole file is diarized first
	// and the stretches take their turns from it; core.SpeakerMethodPerStretch
	// (or a labeler without it) labels every stretch on its own.
	SpeakerMethod string
	// Progress, if set, is told how much audio has been transcribed so far.
	Progress func(done, total time.Duration)
}

// PCMFileTranscriber is an engine that can run TranscribeFile on decoded audio
// with the caller's FileConfig (speakers, corrections, progress). The remote
// engine implements it; /convert and `transcribe` use it so a remote server
// gets the same speaker naming as the local refine path.
type PCMFileTranscriber interface {
	TranscribePCMWith(ctx context.Context, pcm []int16, cfg FileConfig) ([]core.Segment, error)
}

// LangFileTranscriber is a PCMFileTranscriber that takes the language per call
// ("" or "auto" leaves it to the server, a code forces it, "tr,en" lists
// candidates) and returns the language actually used. /convert uses it for the
// request's language field.
type LangFileTranscriber interface {
	PCMFileTranscriber
	TranscribePCMLang(ctx context.Context, pcm []int16, cfg FileConfig, lang string) ([]core.Segment, string, error)
}

type span struct{ start, end int }

// TranscribeFile transcribes a whole recording offline: the VAD finds the
// speech, the speakers are decided (over the whole file with a
// core.FileDiarizer, else stretch by stretch, splitting each at speaker
// changes), and the (accurate but slow) refiner transcribes every piece. It does not need a streaming model, which
// makes it both faster and more accurate than replaying the file through the
// live path.
func TranscribeFile(ctx context.Context, pcm []int16, vad core.VADProvider, ref core.Refiner, cfg FileConfig) ([]core.Segment, error) {
	if ref == nil {
		return nil, fmt.Errorf("TranscribeFile needs a refiner")
	}
	if cfg.EndpointSilence <= 0 {
		cfg.EndpointSilence = 700 * time.Millisecond
	}
	if cfg.MaxSegment <= 0 {
		cfg.MaxSegment = 25 * time.Second
	}
	if cfg.Pad <= 0 {
		cfg.Pad = 250 * time.Millisecond
	}
	samples := func(d time.Duration) int { return int(d * SampleRate / time.Second) }
	dur := func(n int) time.Duration { return time.Duration(n) * time.Second / SampleRate }

	spans := detectSpans(pcm, vad, samples(cfg.EndpointSilence), samples(cfg.Pad), samples(cfg.MaxSegment))
	total := dur(len(pcm))
	diar, err := diarizeSpans(ctx, pcm, spans, cfg)
	if err != nil {
		return nil, err
	}
	var out []core.Segment
	for si, sp := range spans {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		piece := pcm[sp.start:sp.end]
		turns := []core.SpeakerTurn{{End: dur(len(piece))}}
		if t := diar[si]; len(t) > 0 {
			turns = mergeShortTurns(snapTurns(piece, t))
		} else if cfg.Speakers != nil {
			m := core.LabelPCM(cfg.Speakers, piece)
			turns[0].Name, turns[0].Score, turns[0].Best = m.Name, m.Score, m.Best
			if ts, ok := cfg.Speakers.(core.TurnSplitter); ok {
				if t := ts.Turns(piece); len(t) > 1 {
					turns = t
				}
			}
		}
		for _, tn := range turns {
			a, b := samples(tn.Start), min(samples(tn.End), len(piece))
			if b-a < SampleRate/2 {
				continue
			}
			text, err := ref.Refine(ctx, piece[a:b])
			if err != nil {
				return out, fmt.Errorf("refine %v: %w", dur(sp.start+a), err)
			}
			text = strings.TrimSpace(cfg.Corrector.Apply(text))
			if text == "" {
				continue
			}
			out = append(out, core.Segment{
				Start: dur(sp.start + a), End: dur(sp.start + b), Text: text, Speaker: tn.Name,
				SpeakerScore: core.ScorePtr(tn.Name, tn.Score), SpeakerBest: tn.Best, SpeakerFit: tn.Fit,
			})
		}
		if cfg.Progress != nil {
			cfg.Progress(dur(sp.end), total)
		}
	}
	return out, nil
}

// diarizeSpans decides the speakers of the whole file when the method and the
// labeler allow it. The result has one entry per span (nil entries and a nil
// slice's entries both mean: label that stretch on its own). A failed
// diarization is logged and falls back; only a cancelled context is an error.
func diarizeSpans(ctx context.Context, pcm []int16, spans []span, cfg FileConfig) ([][]core.SpeakerTurn, error) {
	none := make([][]core.SpeakerTurn, len(spans))
	method, err := core.ParseSpeakerMethod(cfg.SpeakerMethod)
	if err != nil {
		return nil, err
	}
	fd, ok := cfg.Speakers.(core.FileDiarizer)
	if !ok || method != core.SpeakerMethodDiarize || len(spans) == 0 {
		return none, nil
	}
	ranges := make([][2]int, len(spans))
	for i, sp := range spans {
		ranges[i] = [2]int{sp.start, sp.end}
	}
	turns, err := fd.DiarizeFile(ctx, pcm, ranges)
	if cerr := ctx.Err(); cerr != nil {
		return nil, cerr
	}
	if err != nil {
		log.Printf("[speaker] diarization failed, labelling stretch by stretch: %v", err)
		return none, nil
	}
	if len(turns) != len(spans) {
		return none, nil
	}
	return turns, nil
}

// snapTurns moves the cuts between a stretch's diarized turns to the quietest
// moment within 0.4 s so a word is not cut in two. Turns are at least 1 s long,
// so the cuts keep their order.
func snapTurns(piece []int16, turns []core.SpeakerTurn) []core.SpeakerTurn {
	out := append([]core.SpeakerTurn(nil), turns...)
	const radius = SampleRate * 4 / 10
	const keep = SampleRate / 2 // every turn keeps at least this much
	at := func(d time.Duration) int { return int(d * SampleRate / time.Second) }
	for i := 1; i < len(out); i++ {
		pos := at(out[i].Start)
		next := len(piece)
		if i+1 < len(out) {
			next = at(out[i+1].Start)
		}
		lo, hi := max(pos-radius, at(out[i-1].Start)+keep), min(pos+radius, next-keep)
		cut := pos
		if lo <= hi {
			cut = quietest(piece, lo, hi)
			cut = min(max(cut, lo), hi)
		}
		out[i].Start = time.Duration(cut) * time.Second / SampleRate
		out[i-1].End = out[i].Start
	}
	return out
}

// mergeShortTurns folds a turn shorter than 0.5 s (the recogniser's minimum)
// into its neighbour so its speech is not lost: the previous turn, or the next
// one for the first turn.
func mergeShortTurns(turns []core.SpeakerTurn) []core.SpeakerTurn {
	const minTurn = 500 * time.Millisecond
	out := append([]core.SpeakerTurn(nil), turns...)
	for i := 0; i < len(out) && len(out) > 1; {
		if out[i].End-out[i].Start >= minTurn {
			i++
			continue
		}
		if i > 0 {
			out[i-1].End = out[i].End
			out = append(out[:i], out[i+1:]...)
		} else {
			out[1].Start = out[0].Start
			out = out[1:]
		}
	}
	return out
}

// detectSpans finds stretches of speech: pauses shorter than gap are bridged,
// pad is added on both sides and stretches longer than maxLen are cut at the
// quietest moment near the limit.
func detectSpans(pcm []int16, vad core.VADProvider, gap, pad, maxLen int) []span {
	const chunk = 480 // 30 ms, like the capture callback
	vad.Reset()
	var raw []span
	cur := span{-1, 0}
	lastSpeech := -1
	for i := 0; i+chunk <= len(pcm); i += chunk {
		if vad.IsSpeech(pcm[i : i+chunk]) {
			if cur.start < 0 {
				cur.start = i
			}
			lastSpeech = i + chunk
		} else if cur.start >= 0 && i-lastSpeech >= gap {
			cur.end = lastSpeech
			raw = append(raw, cur)
			cur = span{-1, 0}
		}
	}
	if cur.start >= 0 {
		cur.end = lastSpeech
		raw = append(raw, cur)
	}

	var out []span
	for _, s := range raw {
		s.start = max(0, s.start-pad)
		s.end = min(len(pcm), s.end+pad)
		if n := len(out); n > 0 && s.start <= out[n-1].end { // padding made them touch
			out[n-1].end = s.end
			continue
		}
		out = append(out, s)
	}
	// Cut long stretches.
	var final []span
	maxLen = max(maxLen, SampleRate)
	for _, s := range out {
		for s.end-s.start > maxLen {
			// Search the last 6 s, but not the first half of a short limit, and
			// leave a rest long enough to be kept (see below).
			lo := s.start + max(maxLen/2, maxLen-6*SampleRate)
			hi := min(s.start+maxLen, s.end-SampleRate/2)
			cut := quietest(pcm, lo, hi)
			final = append(final, span{s.start, cut})
			s.start = cut
		}
		if s.end-s.start >= SampleRate/4 {
			final = append(final, s)
		}
	}
	return final
}

// quietest returns the centre of the lowest-energy 20 ms frame in [lo, hi).
func quietest(pcm []int16, lo, hi int) int {
	const frame = SampleRate / 50
	lo = max(0, lo)
	hi = min(len(pcm)-frame, hi)
	best, bestE := hi, math.MaxFloat64
	for s := lo; s <= hi; s += frame / 2 {
		var e float64
		for _, v := range pcm[s : s+frame] {
			e += float64(v) * float64(v)
		}
		if e < bestE {
			bestE, best = e, s+frame/2
		}
	}
	return best
}
