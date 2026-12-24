package speaker

import (
	"context"
	"fmt"
	"math"
	"sort"
)

// Diarization constants. They are the values measured in
// docs/SPEAKER-ID-EXPERIMENTS-2026-12.md; only the merge threshold and the
// smallest cluster are settings.
const (
	// DefaultMerge is the centroid cosine below which two clusters stay apart.
	DefaultMerge = 0.65
	// DefaultMinClusterSec is the speech a cluster needs to survive (see
	// MinClusterSeconds for how short files scale it down).
	DefaultMinClusterSec = 60.0
	// NameFloor is the lowest cluster-to-voice cosine that takes an enrolled name.
	NameFloor = 0.45

	// DiarWindow and DiarHop are the sliding embedding window and its step.
	DiarWindow = 1.5
	DiarHop    = 0.75

	switchPenalty = 3.0  // Viterbi cost of a speaker change per window step
	emissionBeta  = 10.0 // sharpness of the window-to-centroid posteriors
	smoothRounds  = 2    // Viterbi / centroid re-estimation rounds
	minRunSec     = 1.0  // shorter label runs are absorbed by a neighbour
	longPauseSec  = 2.0  // a change across a longer pause costs half
	frameSec      = 0.1  // resolution of the label timeline
	microClusters = 400  // upper bound of the k-means pre-clustering
	kmeansIters   = 8
	// minClusterFloorSec keeps the scaled minimum cluster from shrinking to a
	// few windows on a very short file.
	minClusterFloorSec = 5.0
)

// Window is one embedded stretch of speech.
type Window struct {
	Start, End float64 // seconds
	Span       int     // index of the speech stretch it lies in
	Emb        []float32
}

// Voice is an enrolled voice.
type Voice struct {
	Name string
	Vec  []float32
}

// DiarizeParams tunes DiarizeWindows.
type DiarizeParams struct {
	// Merge stops the agglomeration: clusters whose centroids are less
	// similar than this stay separate.
	Merge float64
	// MinClusterSec folds clusters with less speech into the nearest one.
	MinClusterSec float64
	// HopSec is the window step; a window stands for this much speech.
	HopSec float64
}

// Run is a stretch of one speaker inside one speech span (seconds, absolute).
type Run struct {
	Span       int
	Start, End float64
	Cluster    int
	Name       string
	// NameScore is the cosine between the cluster and its enrolled voice; 0
	// for a cluster that took no name.
	NameScore float64
	// Fit is the mean over the run's windows of the cosine to the run's own
	// cluster minus the cosine to the closest other cluster. Only meaningful
	// when HasFit (at least two clusters and one window inside the run).
	Fit    float64
	HasFit bool
}

// Diarization is the result of DiarizeWindows.
type Diarization struct {
	Runs     []Run
	Clusters int
	Names    []string  // per cluster
	Secs     []float64 // speech per cluster
	// TopCosine is the centroid cosine of the two clusters with the most
	// speech; only set when Clusters >= 2. A value close to Merge means the
	// two voices were nearly merged.
	TopCosine float64
}

// MinClusterSeconds is the cluster size below which a cluster is folded into
// the nearest one. The setting (default 60 s) is a cap: a file with less than
// ten times that much speech scales it to a tenth of its speech, but never
// below 5 s, so a five-minute recording still separates two speakers.
func MinClusterSeconds(setting, speechSec float64) float64 {
	if setting <= 0 {
		setting = DefaultMinClusterSec
	}
	return math.Max(math.Min(setting, speechSec/10), math.Min(minClusterFloorSec, setting))
}

// SpeakerLetter names the i-th (from 0) unmatched cluster: "Speaker A" ...
// "Speaker Z", then "Speaker AA", "Speaker AB", ...
func SpeakerLetter(i int) string {
	s := ""
	for n := i + 1; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return "Speaker " + s
}

func cos32(a, b []float32) float64 {
	var d float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
	}
	return d
}

// DiarizeWindows clusters the windows into speakers over the whole file
// (without looking at the enrolled voices), smooths the labels with a Viterbi
// pass, names the clusters one-to-one after the enrolled voices and cuts the
// speech spans (seconds) into runs of one speaker. Windows must be in time
// order; it returns an empty result for none, and the context's error when cancelled while clustering.
func DiarizeWindows(ctx context.Context, wins []Window, spans [][2]float64, voices []Voice, p DiarizeParams) (*Diarization, error) {
	res := &Diarization{}
	if len(wins) == 0 {
		return res, nil
	}
	if p.Merge <= 0 {
		p.Merge = DefaultMerge
	}
	if p.HopSec <= 0 {
		p.HopSec = DiarHop
	}
	lab, k, err := clusterWindows(ctx, wins, p)
	if err != nil {
		return nil, err
	}
	if k == 0 { // no window has a usable embedding
		return res, nil
	}
	cent := centroids(wins, lab, k)
	for range smoothRounds {
		lab = viterbi(wins, cent)
		cent = centroids(wins, lab, k)
	}

	// Drop clusters smoothing emptied; number the rest by first appearance.
	used := map[int]int{}
	for _, l := range lab {
		if _, ok := used[l]; !ok {
			used[l] = len(used)
		}
	}
	nk := len(used)
	for i := range lab {
		lab[i] = used[lab[i]]
	}
	cent = centroids(wins, lab, nk)
	res.Clusters = nk
	res.Secs = make([]float64, nk)
	for i, w := range wins {
		res.Secs[lab[i]] += math.Min(w.End-w.Start, p.HopSec)
	}

	// Letters go by speech time, so the main speaker is A.
	order := make([]int, nk)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return res.Secs[order[a]] > res.Secs[order[b]] })
	if nk >= 2 {
		res.TopCosine = cos32(cent[order[0]], cent[order[1]])
	}
	res.Names = make([]string, nk)
	nameScore := make([]float64, nk)
	nameClusters(res.Names, nameScore, cent, voices)
	letter := 0
	for _, c := range order {
		if res.Names[c] == "" {
			res.Names[c] = SpeakerLetter(letter)
			letter++
		}
	}

	res.Runs = cutRuns(wins, spans, lab, cent, res.Names, nameScore)
	return res, nil
}

// kmeans groups the embeddings into at most k micro-clusters (deterministic:
// evenly spaced seeds) and returns the vector sums and the assignment.
func kmeans(ctx context.Context, x [][]float32, k, iters int) ([][]float64, []int, error) {
	n := len(x)
	k = min(k, n)
	cent := make([][]float32, k)
	for i := range cent {
		cent[i] = x[i*n/k]
	}
	asg := make([]int, n)
	sums := make([][]float64, k)
	for range iters {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		for i := range sums {
			sums[i] = make([]float64, len(x[0]))
		}
		for i, v := range x {
			best, bs := 0, -2.0
			for c := range cent {
				if s := cos32(v, cent[c]); s > bs {
					best, bs = c, s
				}
			}
			asg[i] = best
			for j, e := range v {
				sums[best][j] += float64(e)
			}
		}
		for c := range cent {
			if hasMass(sums[c]) {
				cent[c] = normalizeVec(sums[c])
			}
		}
	}
	return sums, asg, nil
}

func hasMass(v []float64) bool {
	for _, x := range v {
		if x != 0 {
			return true
		}
	}
	return false
}

func dot64(a, b []float64) float64 {
	var d float64
	for i := range a {
		d += a[i] * b[i]
	}
	return d
}

// clusterWindows groups the windows by centroid-linkage agglomeration on
// cosine (after k-means micro-clusters keep it fast on long files): the two
// closest centroids merge while they are at least p.Merge similar, then
// clusters with less than p.MinClusterSec of speech fold into their nearest.
// It returns the cluster of every window and the cluster count.
func clusterWindows(ctx context.Context, wins []Window, p DiarizeParams) ([]int, int, error) {
	x := make([][]float32, len(wins))
	for i, w := range wins {
		x[i] = w.Emb
	}
	sums, asg, err := kmeans(ctx, x, min(microClusters, max(8, len(x)/6)), kmeansIters)
	if err != nil {
		return nil, 0, err
	}

	idmap := make([]int, len(sums))
	var live [][]float64
	for c := range sums {
		if !hasMass(sums[c]) {
			idmap[c] = -1
			continue
		}
		idmap[c] = len(live)
		live = append(live, sums[c])
	}
	n := len(live)
	cnt := make([]float64, n)
	for _, a := range asg {
		if idmap[a] >= 0 {
			cnt[idmap[a]]++
		}
	}
	members := make([][]int, n)
	alive := make([]bool, n)
	sq := make([]float64, n)
	for i := range members {
		members[i] = []int{i}
		alive[i] = true
		sq[i] = dot64(live[i], live[i])
	}
	sim := make([][]float64, n)
	for i := range sim {
		sim[i] = make([]float64, n)
	}
	similarity := func(i, j int) float64 {
		return dot64(live[i], live[j]) / math.Sqrt(sq[i]*sq[j]+1e-12)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			sim[i][j] = similarity(i, j)
			sim[j][i] = sim[i][j]
		}
	}
	// merge folds cluster b into a and refreshes a's similarities.
	merge := func(a, b int) {
		for j := range live[a] {
			live[a][j] += live[b][j]
		}
		cnt[a] += cnt[b]
		members[a] = append(members[a], members[b]...)
		alive[b] = false
		sq[a] = dot64(live[a], live[a])
		for j := 0; j < n; j++ {
			if alive[j] && j != a {
				sim[a][j] = similarity(a, j)
				sim[j][a] = sim[a][j]
			}
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		bi, bj, bs := -1, -1, p.Merge
		for i := 0; i < n; i++ {
			if !alive[i] {
				continue
			}
			for j := i + 1; j < n; j++ {
				if alive[j] && sim[i][j] >= bs {
					bi, bj, bs = i, j, sim[i][j]
				}
			}
		}
		if bi < 0 {
			break
		}
		merge(bi, bj)
	}
	secs := func(i int) float64 { return cnt[i] * p.HopSec }
	for {
		small, sv, nAlive := -1, math.MaxFloat64, 0
		for i := 0; i < n; i++ {
			if alive[i] {
				nAlive++
				if secs(i) < p.MinClusterSec && secs(i) < sv {
					small, sv = i, secs(i)
				}
			}
		}
		if small < 0 || nAlive < 2 {
			break
		}
		tgt, ts := -1, -2.0
		for j := 0; j < n; j++ {
			if alive[j] && j != small && sim[small][j] > ts {
				tgt, ts = j, sim[small][j]
			}
		}
		if tgt < 0 {
			break
		}
		merge(tgt, small)
	}
	final := map[int]int{}
	k := 0
	for i := 0; i < n; i++ {
		if alive[i] {
			for _, m := range members[i] {
				final[m] = k
			}
			k++
		}
	}
	lab := make([]int, len(x))
	for i, a := range asg {
		if idmap[a] >= 0 {
			lab[i] = final[idmap[a]]
		}
	}
	return lab, k, nil
}

// centroids are the unit-length mean embeddings of the k clusters; a cluster
// without windows gets the zero vector.
func centroids(wins []Window, lab []int, k int) [][]float32 {
	sums := make([][]float64, k)
	for i := range sums {
		sums[i] = make([]float64, len(wins[0].Emb))
	}
	for i, w := range wins {
		for j, v := range w.Emb {
			sums[lab[i]][j] += float64(v)
		}
	}
	out := make([][]float32, k)
	for i := range out {
		out[i] = normalizeVec(sums[i])
	}
	return out
}

func logSumExp(v []float64) float64 {
	m := v[0]
	for _, x := range v {
		m = math.Max(m, x)
	}
	var s float64
	for _, x := range v {
		s += math.Exp(x - m)
	}
	return m + math.Log(s)
}

// viterbi relabels every window: the emission is the softmax of its cosine to
// each centroid, a speaker change costs switchPenalty (half across a pause
// longer than longPauseSec).
func viterbi(wins []Window, cent [][]float32) []int {
	n, k := len(wins), len(cent)
	em := make([][]float64, n)
	for i, w := range wins {
		e := make([]float64, k)
		for c := range cent {
			e[c] = emissionBeta * cos32(w.Emb, cent[c])
		}
		l := logSumExp(e)
		for c := range e {
			e[c] -= l
		}
		em[i] = e
	}
	score := make([]float64, k)
	copy(score, em[0])
	bp := make([][]int, n)
	for i := 1; i < n; i++ {
		bp[i] = make([]int, k)
		best, bi := -math.MaxFloat64, 0
		for c := range score {
			if score[c] > best {
				best, bi = score[c], c
			}
		}
		pen := switchPenalty
		if wins[i].Start-wins[i-1].End > longPauseSec {
			pen /= 2
		}
		ns := make([]float64, k)
		for c := range score {
			stay, sw := score[c], best-pen
			if stay >= sw {
				ns[c], bp[i][c] = stay, c
			} else {
				ns[c], bp[i][c] = sw, bi
			}
			ns[c] += em[i][c]
		}
		score = ns
	}
	out := make([]int, n)
	best, bi := -math.MaxFloat64, 0
	for c := range score {
		if score[c] > best {
			best, bi = score[c], c
		}
	}
	out[n-1] = bi
	for i := n - 1; i > 0; i-- {
		bi = bp[i][bi]
		out[i-1] = bi
	}
	return out
}

// nameClusters gives each cluster at most one enrolled name and each voice to
// at most one cluster: pairs go by highest cosine first while it reaches
// NameFloor. Two clusters near the same voice never both take its name.
func nameClusters(names []string, scores []float64, cent [][]float32, voices []Voice) {
	type pair struct {
		c, v int
		s    float64
	}
	var prs []pair
	for c := range cent {
		for v := range voices {
			if len(voices[v].Vec) == len(cent[c]) {
				prs = append(prs, pair{c, v, cos32(cent[c], voices[v].Vec)})
			}
		}
	}
	sort.SliceStable(prs, func(a, b int) bool { return prs[a].s > prs[b].s })
	usedC, usedV := map[int]bool{}, map[int]bool{}
	for _, q := range prs {
		if q.s < NameFloor || usedC[q.c] || usedV[q.v] {
			continue
		}
		names[q.c], scores[q.c] = voices[q.v].Name, q.s
		usedC[q.c], usedV[q.v] = true, true
	}
}

// cutRuns turns the window labels into runs of one speaker inside each span:
// every 0.1 s frame takes the label of the window whose centre is nearest,
// runs shorter than minRunSec are absorbed by the longer neighbour.
func cutRuns(wins []Window, spans [][2]float64, lab []int, cent [][]float32, names []string, nameScore []float64) []Run {
	bySpan := map[int][]int{}
	for i, w := range wins {
		bySpan[w.Span] = append(bySpan[w.Span], i)
	}
	centre := func(i int) float64 { return (wins[i].Start + wins[i].End) / 2 }
	type run struct{ a, b, c int } // frames [a,b), cluster c
	var out []Run
	for si, sp := range spans {
		ws := bySpan[si]
		if len(ws) == 0 {
			continue
		}
		nf := int(math.Ceil((sp[1]-sp[0])/frameSec - 1e-9))
		var rs []run
		for f := 0; f < nf; f++ {
			tc := sp[0] + float64(f)*frameSec + frameSec/2
			bi, bd := ws[0], math.MaxFloat64
			for _, i := range ws {
				if d := math.Abs(centre(i) - tc); d < bd {
					bi, bd = i, d
				}
			}
			if n := len(rs); n > 0 && rs[n-1].c == lab[bi] {
				rs[n-1].b = f + 1
			} else {
				rs = append(rs, run{f, f + 1, lab[bi]})
			}
		}
		minF := int(minRunSec / frameSec)
		for changed := true; changed && len(rs) > 1; {
			changed = false
			for i := range rs {
				if rs[i].b-rs[i].a >= minF {
					continue
				}
				j := i - 1
				if j < 0 || (i+1 < len(rs) && rs[i+1].b-rs[i+1].a > rs[j].b-rs[j].a) {
					j = i + 1
				}
				a, b := min(i, j), max(i, j)
				m := run{rs[a].a, rs[b].b, rs[j].c}
				rs = append(rs[:a], append([]run{m}, rs[b+1:]...)...)
				changed = true
				break
			}
		}
		for i := 1; i < len(rs); {
			if rs[i].c == rs[i-1].c {
				rs[i-1].b = rs[i].b
				rs = append(rs[:i], rs[i+1:]...)
				continue
			}
			i++
		}
		for _, r := range rs {
			s0 := sp[0] + float64(r.a)*frameSec
			e0 := math.Min(sp[0]+float64(r.b)*frameSec, sp[1])
			h := Run{Span: si, Start: s0, End: e0, Cluster: r.c, Name: names[r.c], NameScore: nameScore[r.c]}
			var fit float64
			var n int
			for _, i := range ws {
				if c := centre(i); c < s0 || c >= e0 || len(cent) < 2 {
					continue
				}
				own, other := cos32(wins[i].Emb, cent[r.c]), -2.0
				for q := range cent {
					if q != r.c {
						other = math.Max(other, cos32(wins[i].Emb, cent[q]))
					}
				}
				fit += own - other
				n++
			}
			if n > 0 {
				h.Fit, h.HasFit = fit/float64(n), true
			}
			out = append(out, h)
		}
	}
	return out
}

// String summarises a diarization for logs.
func (d *Diarization) String() string {
	s := fmt.Sprintf("%d speakers", d.Clusters)
	for c, name := range d.Names {
		s += fmt.Sprintf(", %s %.0f s", name, d.Secs[c])
	}
	return s
}
