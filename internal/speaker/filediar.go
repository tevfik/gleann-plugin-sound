package speaker

import (
	"context"
	"log"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

var _ core.FileDiarizer = (*Labeler)(nil)

// nearMerge is how far below the merge threshold the centroid cosine of the
// two largest clusters may be before a warning says they were separated only
// just (they may be one voice).
const nearMerge = 0.05

// minWindowSamples is the shortest audio the embedder accepts (0.5 s).
const minWindowSamples = sampleRate / 2

// DiarizeFile implements core.FileDiarizer: it embeds sliding windows over the
// speech spans, clusters them over the whole file, names the clusters after the
// enrolled voices (one-to-one) and returns each span cut into turns of one
// speaker. Files with a single speaker and enrolled voices return nil, so the
// caller falls back to per-stretch labelling (a lone cluster says nothing about
// whom it is). It keeps no state on the Labeler.
func (l *Labeler) DiarizeFile(ctx context.Context, pcm []int16, spans [][2]int) ([][]core.SpeakerTurn, error) {
	wins, secs, err := l.embedWindows(ctx, pcm, spans)
	if err != nil || len(wins) == 0 {
		return nil, err
	}
	var voices []Voice
	if l.Reg != nil {
		voices = l.Reg.Voices()
	}
	merge := l.Merge
	if merge <= 0 {
		merge = DefaultMerge
	}
	fspans := make([][2]float64, len(spans))
	var speech float64
	for i, sp := range spans {
		fspans[i] = [2]float64{float64(sp[0]) / sampleRate, float64(sp[1]) / sampleRate}
		speech += fspans[i][1] - fspans[i][0]
	}
	minCluster := MinClusterSeconds(l.MinClusterSec, speech)
	d, err := DiarizeWindows(ctx, wins, fspans, voices, DiarizeParams{Merge: merge, MinClusterSec: minCluster, HopSec: DiarHop})
	if err != nil {
		return nil, err
	}
	log.Printf("[speaker] diarized %.0f s of speech (%d windows, %.0f s wall time embedding): %s (merge %.2f, smallest cluster %.0f s)",
		speech, len(wins), secs, d, merge, minCluster)
	if d.Clusters == 1 && len(voices) > 0 {
		log.Printf("[speaker] only one speaker found: labelling stretch by stretch instead")
		return nil, nil
	}
	if d.Clusters >= 2 && d.TopCosine >= merge-nearMerge {
		log.Printf("[speaker] warning: the two largest speakers are close (cosine %.2f, merge threshold %.2f); they may be one voice or two",
			d.TopCosine, merge)
	}
	return runsToTurns(d.Runs, fspans, len(spans)), nil
}

// embedWindows embeds 1.5 s windows (0.75 s step) inside every span; a span
// shorter than one window gets a single window when it holds at least 0.5 s.
// It returns the windows and the wall-clock seconds spent embedding.
func (l *Labeler) embedWindows(ctx context.Context, pcm []int16, spans [][2]int) ([]Window, float64, error) {
	t0 := time.Now()
	win, hop := int(DiarWindow*sampleRate), int(DiarHop*sampleRate)
	var wins []Window
	add := func(si, a, b int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b = min(b, len(pcm))
		if b-a < minWindowSamples {
			return nil
		}
		v, err := l.Emb.Embed(pcm[a:b])
		if err != nil {
			return err
		}
		wins = append(wins, Window{Start: float64(a) / sampleRate, End: float64(b) / sampleRate, Span: si, Emb: v})
		return nil
	}
	for si, sp := range spans {
		if sp[1]-sp[0] <= win+sampleRate/20 {
			if err := add(si, sp[0], sp[1]); err != nil {
				return nil, 0, err
			}
			continue
		}
		last := sp[0]
		for a := sp[0]; a+win <= sp[1]; a += hop {
			if err := add(si, a, a+win); err != nil {
				return nil, 0, err
			}
			last = a
		}
		if sp[1]-(last+win) > hop/2 {
			if err := add(si, sp[1]-win, sp[1]); err != nil {
				return nil, 0, err
			}
		}
	}
	return wins, time.Since(t0).Seconds(), nil
}

// runsToTurns groups the runs by span and expresses them as offsets inside
// their span. A span without runs (too short to embed) gets nil.
func runsToTurns(runs []Run, spans [][2]float64, n int) [][]core.SpeakerTurn {
	out := make([][]core.SpeakerTurn, n)
	dur := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	for _, r := range runs {
		t := core.SpeakerTurn{
			Start: dur(r.Start - spans[r.Span][0]), End: dur(r.End - spans[r.Span][0]),
			Name: r.Name, Score: r.NameScore,
		}
		if r.HasFit {
			f := core.RoundScore(r.Fit)
			t.Fit = &f
		}
		out[r.Span] = append(out[r.Span], t)
	}
	return out
}
