//go:build onnx

package main

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

type RefSeg struct {
	Start, End float64
	Spk        string
}

type LabSeg struct {
	Start, End float64
	Label      string
}

func readRTTM(path string) ([]RefSeg, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []RefSeg
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) < 8 || fl[0] != "SPEAKER" {
			continue
		}
		s, _ := strconv.ParseFloat(fl[3], 64)
		d, _ := strconv.ParseFloat(fl[4], 64)
		out = append(out, RefSeg{s, s + d, fl[7]})
	}
	return out, sc.Err()
}

const frame = 0.01

type DER struct {
	Total, Miss, FA, Conf float64
}

func (d DER) Rate() float64 { return (d.Miss + d.FA + d.Conf) / math.Max(d.Total, 1e-9) }

// computeDER: frame based, optimal one-to-one speaker mapping, collar in
// seconds around reference segment boundaries (excluded from scoring).
func computeDER(ref []RefSeg, hyp []LabSeg, collar float64, dur float64) DER {
	n := int(dur/frame) + 1
	spk := map[string]int{}
	for _, r := range ref {
		if _, ok := spk[r.Spk]; !ok {
			spk[r.Spk] = len(spk)
		}
	}
	lab := map[string]int{}
	for _, h := range hyp {
		if _, ok := lab[h.Label]; !ok {
			lab[h.Label] = len(lab)
		}
	}
	rf := make([]uint32, n)
	hf := make([]int, n)
	for i := range hf {
		hf[i] = -1
	}
	skip := make([]bool, n)
	cl := func(t float64) int { return min(max(int(t/frame), 0), n-1) }
	for _, r := range ref {
		for i := cl(r.Start); i < cl(r.End); i++ {
			rf[i] |= 1 << spk[r.Spk]
		}
		if collar > 0 {
			for _, b := range []float64{r.Start, r.End} {
				for i := cl(b - collar); i <= cl(b+collar); i++ {
					skip[i] = true
				}
			}
		}
	}
	for _, h := range hyp {
		for i := cl(h.Start); i < cl(h.End); i++ {
			hf[i] = lab[h.Label]
		}
	}
	ov := make([][]float64, len(spk))
	for i := range ov {
		ov[i] = make([]float64, len(lab))
	}
	for i := 0; i < n; i++ {
		if skip[i] || hf[i] < 0 {
			continue
		}
		for s := 0; s < len(spk); s++ {
			if rf[i]>>s&1 == 1 {
				ov[s][hf[i]]++
			}
		}
	}
	// best assignment of hyp labels to ref speakers: DP over ref speakers, mask of used labels (<= 20)
	nl := len(lab)
	mapping := make([]int, len(spk)) // ref -> label or -1
	if nl > 0 && nl <= 20 {
		best := map[[2]int]float64{}
		var rec func(s, mask int) float64
		choice := map[[2]int]int{}
		rec = func(s, mask int) float64 {
			if s == len(spk) {
				return 0
			}
			k := [2]int{s, mask}
			if v, ok := best[k]; ok {
				return v
			}
			bv, bc := rec(s+1, mask), -1
			for l := 0; l < nl; l++ {
				if mask>>l&1 == 0 {
					if v := ov[s][l] + rec(s+1, mask|1<<l); v > bv {
						bv, bc = v, l
					}
				}
			}
			best[k], choice[k] = bv, bc
			return bv
		}
		rec(0, 0)
		mask := 0
		for s := 0; s < len(spk); s++ {
			c := choice[[2]int{s, mask}]
			mapping[s] = c
			if c >= 0 {
				mask |= 1 << c
			}
		}
	} else {
		for i := range mapping {
			mapping[i] = -1
		}
	}
	var d DER
	for i := 0; i < n; i++ {
		if skip[i] {
			continue
		}
		nr := 0
		corr := 0
		for s := 0; s < len(spk); s++ {
			if rf[i]>>s&1 == 1 {
				nr++
				if hf[i] >= 0 && mapping[s] == hf[i] {
					corr = 1
				}
			}
		}
		nh := 0
		if hf[i] >= 0 {
			nh = 1
		}
		d.Total += float64(nr)
		d.Miss += float64(max(nr-nh, 0))
		d.FA += float64(max(nh-nr, 0))
		d.Conf += float64(min(nr, nh) - corr)
	}
	d.Total *= frame
	d.Miss *= frame
	d.FA *= frame
	d.Conf *= frame
	return d
}

// segment-level identification outcome per duration bucket.
var bucketEdges = []float64{0, 1, 2, 3, 5, 1e9}

type IDStat struct {
	// per bucket: seconds correct, unresolved, wrong, nonspeech
	Correct, Unres, Wrong, FA [5]float64
	// unenrolled speech labelled with an enrolled name
	Absorbed float64
	// unenrolled speech total
	UnenrolledSec float64
	EnrolledSec   float64
}

func bucketOf(d float64) int {
	for b := 0; b < 5; b++ {
		if d < bucketEdges[b+1] {
			return b
		}
	}
	return 4
}

func isUnnamed(l string) bool { return l == "?" || l == "" || strings.HasPrefix(l, "Speaker") }

// idStats: enrolledName maps reference speaker id to enrolled name.
func idStats(ref []RefSeg, hyp []LabSeg, enrolledName map[string]string) IDStat {
	var st IDStat
	for _, h := range hyp {
		ov := map[string]float64{}
		for _, r := range ref {
			a, b := math.Max(h.Start, r.Start), math.Min(h.End, r.End)
			if b > a {
				ov[r.Spk] += b - a
			}
		}
		d := h.End - h.Start
		bk := bucketOf(d)
		best, bv := "", 0.0
		for s, v := range ov {
			if v > bv {
				best, bv = s, v
			}
		}
		if bv < 0.3*d {
			st.FA[bk] += d
			continue
		}
		nm, enrolled := enrolledName[best]
		if enrolled {
			st.EnrolledSec += d
			switch {
			case h.Label == nm:
				st.Correct[bk] += d
			case isUnnamed(h.Label):
				st.Unres[bk] += d
			default:
				st.Wrong[bk] += d
			}
		} else {
			st.UnenrolledSec += d
			if isUnnamed(h.Label) {
				st.Correct[bk] += d
			} else {
				st.Wrong[bk] += d
				st.Absorbed += d
			}
		}
	}
	return st
}

func (s IDStat) String() string {
	var b strings.Builder
	var c, u, w float64
	for k := 0; k < 5; k++ {
		c += s.Correct[k]
		u += s.Unres[k]
		w += s.Wrong[k]
	}
	t := math.Max(c+u+w, 1e-9)
	fmt.Fprintf(&b, "correct %.1f%% / unresolved %.1f%% / wrong-name %.1f%% (absorbed %.1f%% of unenrolled speech)", 100*c/t, 100*u/t, 100*w/t, 100*s.Absorbed/math.Max(s.UnenrolledSec, 1e-9))
	return b.String()
}

// spkLabelMatrix: for each reference speaker (sorted), the seconds per hyp label.
func spkLabelMatrix(ref []RefSeg, hyp []LabSeg) string {
	m := map[string]map[string]float64{}
	for _, h := range hyp {
		for _, r := range ref {
			a, b := math.Max(h.Start, r.Start), math.Min(h.End, r.End)
			if b > a {
				if m[r.Spk] == nil {
					m[r.Spk] = map[string]float64{}
				}
				m[r.Spk][h.Label] += b - a
			}
		}
	}
	var spks []string
	for s := range m {
		spks = append(spks, s)
	}
	sort.Strings(spks)
	var b strings.Builder
	for i, s := range spks {
		var labs []string
		for l := range m[s] {
			labs = append(labs, l)
		}
		sort.Slice(labs, func(a, c int) bool { return m[s][labs[a]] > m[s][labs[c]] })
		var tot float64
		for _, l := range labs {
			tot += m[s][l]
		}
		fmt.Fprintf(&b, "R%d(%.1f min):", i+1, tot/60)
		for k, l := range labs {
			if k >= 3 {
				break
			}
			fmt.Fprintf(&b, " %s=%.0f%%", l, 100*m[s][l]/tot)
		}
		b.WriteString("; ")
	}
	return b.String()
}
