//go:build onnx

package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
	"github.com/tevfik/gleann-plugin-sound/internal/speaker"
)

// enrolNames are given to the enrolled reference speakers in order.
var enrolNames = []string{"Alice", "Bob", "Carol", "Dave"}

// cleanSamples returns up to n of the longest stretches of spk that do not
// overlap anyone else, capped at maxLen seconds.
func cleanSamples(ref []RefSeg, spk string, n int, minLen, maxLen float64) [][2]float64 {
	var cand [][2]float64
	for _, r := range ref {
		if r.Spk != spk || r.End-r.Start < minLen {
			continue
		}
		clean := true
		for _, o := range ref {
			if o.Spk != spk && o.End > r.Start-0.3 && o.Start < r.End+0.3 {
				clean = false
				break
			}
		}
		if clean {
			cand = append(cand, [2]float64{r.Start, math.Min(r.End, r.Start+maxLen)})
		}
	}
	sort.Slice(cand, func(a, b int) bool { return cand[a][1]-cand[a][0] > cand[b][1]-cand[b][0] })
	if len(cand) > n {
		cand = cand[:n]
	}
	return cand
}

// enrol builds a registry from clean, non-overlapping stretches (up to four of
// 3-8 s each) of the given reference speakers of one annotated meeting. It
// returns the registry and the reference speaker id -> enrolled name map.
func enrol(emb *speaker.Embedder, pcm []int16, ref []RefSeg, spks []string) (*speaker.Registry, map[string]string, error) {
	reg := &speaker.Registry{}
	nameOf := map[string]string{}
	for i, sp := range spks {
		if i >= len(enrolNames) {
			return nil, nil, fmt.Errorf("at most %d enrolled speakers", len(enrolNames))
		}
		samples := cleanSamples(ref, sp, 4, 3, 8)
		for ml := 2.5; len(samples) < 3 && ml >= 1.0; ml -= 0.5 {
			samples = cleanSamples(ref, sp, 4, ml, 8)
		}
		var vs [][]float32
		for _, s := range samples {
			v, err := emb.Embed(pcm[int(s[0]*16000):int(s[1]*16000)])
			if err != nil {
				return nil, nil, err
			}
			vs = append(vs, v)
		}
		if err := reg.Enroll(enrolNames[i], vs); err != nil {
			return nil, nil, fmt.Errorf("enrol %s: %w", sp, err)
		}
		nameOf[sp] = enrolNames[i]
	}
	return reg, nameOf, nil
}

// label runs the production file pipeline (VAD, speakers, a refiner that only
// returns a placeholder) and returns the labelled segments.
func label(pcm []int16, lab *speaker.Labeler, method string) ([]LabSeg, error) {
	vad, closeVAD := audio.OpenVAD()
	defer closeVAD()
	segs, err := pipeline.TranscribeFile(context.Background(), pcm, vad, nopRefiner{},
		pipeline.FileConfig{Speakers: lab, SpeakerMethod: method})
	if err != nil {
		return nil, err
	}
	out := make([]LabSeg, len(segs))
	for i, s := range segs {
		out[i] = LabSeg{s.Start.Seconds(), s.End.Seconds(), s.Speaker}
	}
	return out, nil
}

type total struct {
	der DER
	id  IDStat
}

func (t *total) add(d DER, s IDStat) {
	t.der.Total += d.Total
	t.der.Miss += d.Miss
	t.der.FA += d.FA
	t.der.Conf += d.Conf
	for i := range s.Correct {
		t.id.Correct[i] += s.Correct[i]
		t.id.Unres[i] += s.Unres[i]
		t.id.Wrong[i] += s.Wrong[i]
		t.id.FA[i] += s.FA[i]
	}
	t.id.Absorbed += s.Absorbed
	t.id.UnenrolledSec += s.UnenrolledSec
	t.id.EnrolledSec += s.EnrolledSec
}

func floats(s string) ([]float64, error) {
	var out []float64
	for _, f := range strings.Split(s, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// runAMI labels annotated meetings with the per-stretch method and with
// diarization (once per merge threshold) and scores both against the
// reference: DER with a 0.25 s collar, and how much speech got the right name.
func runAMI(args []string) error {
	fs := flag.NewFlagSet("ami", flag.ExitOnError)
	dir := fs.String("dir", "", "directory with the 16 kHz mono <meeting><suffix>.wav and <meeting>.rttm files")
	enrolMeeting := fs.String("enrol-meeting", "", "meeting the enrolled voices are taken from (a different meeting of the same speakers)")
	enrolSpks := fs.String("enrol-speakers", "", "reference speaker ids to enrol, comma separated (named Alice, Bob, ...)")
	tests := fs.String("tests", "", "meetings to label, comma separated")
	suffix := fs.String("suffix", "", "suffix of the test wav files, e.g. _mm for a degraded copy (enrolment uses the plain file)")
	model := fs.String("model", "", "speaker embedding model (TitaNet-small ONNX)")
	merges := fs.String("merge", "0.65", "diarization merge thresholds, comma separated")
	minCluster := fs.Float64("min-cluster", 60, "diarization smallest speaker in seconds (the setting; short files scale it down)")
	report := fs.String("report", "", "also write the report to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *enrolMeeting == "" || *enrolSpks == "" || *tests == "" || *model == "" {
		fs.Usage()
		return fmt.Errorf("-dir, -enrol-meeting, -enrol-speakers, -tests and -model are required")
	}
	mergeList, err := floats(*merges)
	if err != nil {
		return fmt.Errorf("-merge: %w", err)
	}
	emb, err := speaker.NewEmbedder(*model)
	if err != nil {
		return err
	}
	defer emb.Close()

	var w strings.Builder
	pf := func(f string, a ...any) { fmt.Fprintf(&w, f, a...); fmt.Fprintf(os.Stderr, f, a...) }

	epcm, err := readWav(filepath.Join(*dir, *enrolMeeting+".wav"))
	if err != nil {
		return err
	}
	eref, err := readRTTM(filepath.Join(*dir, *enrolMeeting+".rttm"))
	if err != nil {
		return err
	}
	reg, nameOf, err := enrol(emb, epcm, eref, strings.Split(*enrolSpks, ","))
	if err != nil {
		return err
	}
	pf("# Enrolment: %s from meeting %s (up to 4 clean samples of 3-8 s each)\n\n", *enrolSpks, *enrolMeeting)

	var order []string
	totals := map[string]*total{}
	for _, m := range strings.Split(*tests, ",") {
		pcm, err := readWav(filepath.Join(*dir, m+*suffix+".wav"))
		if err != nil {
			return err
		}
		ref, err := readRTTM(filepath.Join(*dir, m+".rttm"))
		if err != nil {
			return err
		}
		dur := float64(len(pcm)) / 16000
		spks := map[string]bool{}
		for _, r := range ref {
			spks[r.Spk] = true
		}
		pf("\n## Meeting %s (%.1f min, %d reference speakers)\n\n", m, dur/60, len(spks))

		score := func(key string, hyp []LabSeg) {
			d := computeDER(ref, hyp, 0.25, dur)
			st := idStats(ref, hyp, nameOf)
			if totals[key] == nil {
				totals[key] = &total{}
				order = append(order, key)
			}
			totals[key].add(d, st)
			pf("- %s: DER %.1f%% (miss %.1f fa %.1f conf %.1f); %s\n  - %s\n", key, 100*d.Rate(),
				100*d.Miss/d.Total, 100*d.FA/d.Total, 100*d.Conf/d.Total, st.String(), spkLabelMatrix(ref, hyp))
		}
		lab := &speaker.Labeler{Emb: emb, Reg: reg, MinClusterSec: *minCluster}
		hyp, err := label(pcm, lab, core.SpeakerMethodPerStretch)
		if err != nil {
			return err
		}
		score("per-stretch", hyp)
		for _, mg := range mergeList {
			lab.Merge = mg
			hyp, err := label(pcm, lab, core.SpeakerMethodDiarize)
			if err != nil {
				return err
			}
			score(fmt.Sprintf("diarize merge %.2f", mg), hyp)
		}
	}
	pf("\n## Pooled over the meetings\n\n| method | DER | identification |\n|---|---|---|\n")
	for _, k := range order {
		pf("| %s | %.1f%% | %s |\n", k, 100*totals[k].der.Rate(), totals[k].id.String())
	}
	if *report != "" {
		return os.WriteFile(*report, []byte(w.String()), 0o600)
	}
	return nil
}
