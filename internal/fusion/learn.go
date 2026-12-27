package fusion

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Labelled is a node whose entity is known: from the truth of a simulation, or,
// in service, from an entity that reported itself all along.
type Labelled struct {
	*Node
	Entity string
	Class  string
}

const window = 9 * 3600 // seconds of each run that the weights are learned from: more only takes longer

// Learn fits what the kinematics, the waiting times and the weights of the
// evidence should be. Each run is a set of nodes over one time span that ended
// at end. It starts from l and says what it found.
func Learn(l *Learned, runs [][]Labelled, ends []float64, say func(string, ...any)) *Learned {
	o := *l
	type pair struct{ a, b *Node }
	pairs := [4][gapBins][]pair{}
	var events, exposure [4][gapBins]float64
	var first, all [4]float64
	classes := make([]float64, len(Classes))
	overlaps, links := 0, 0
	next := map[*Node]*Node{}
	for r, run := range runs {
		by := map[string][]*Node{}
		start := math.Inf(1)
		for _, n := range run {
			start = min(start, n.A.T)
			if n.Entity != "" {
				by[n.Entity] = append(by[n.Entity], n.Node)
				if n.Piece != nil {
					classes[classIdx[n.Class]]++
				}
			}
		}
		for _, id := range sortedKeys(by) {
			ns := by[id]
			slices.SortFunc(ns, func(a, b *Node) int { return cmp.Compare(a.A.T, b.A.T) })
			for i, n := range ns {
				if n.Piece == nil {
					continue
				}
				if n.A.T > start+3*3600 {
					all[n.Dom]++
					if i == 0 {
						first[n.Dom]++
					}
				}
				gap, ended := ends[r]-n.B.T, false
				if i+1 < len(ns) {
					m := ns[i+1]
					links++
					if m.A.T < n.B.T-touch {
						overlaps++
						continue
					}
					next[n] = m
					gap, ended = max(0, m.A.T-n.B.T), true
					if m.Dom == n.Dom && m.Piece != nil {
						b := gapBin(gap)
						pairs[n.Dom][b] = append(pairs[n.Dom][b], pair{n, m})
					}
				}
				for b := range gapBins {
					lo, hi := gapSpan(b)
					exposure[n.Dom][b] += clamp(gap-lo, 0, hi-lo)
					if ended && gapBin(gap) == b {
						events[n.Dom][b]++
					}
				}
			}
		}
	}
	say("%d links between pieces of one entity, %d of them overlap", links, overlaps)
	for d := wire.Ground; d <= wire.Air; d++ {
		for b := range gapBins {
			ps := pairs[d][b]
			prior := slices.Clone(l.Ways[d][b])
			if b > 0 { // little data leans on the shorter gap
				prior = slices.Clone(o.Ways[d][b-1])
			}
			w := slices.Clone(prior)
			ll := make([][]float64, len(ps))
			for i, p := range ps {
				ll[i] = make([]float64, len(ways))
				x := p.b.A
				x.T = max(x.T, p.a.B.T)
				for k := range ways {
					ll[i][k] = wayDensity(&ways[k], &p.a.B, &x, d)
				}
			}
			const strength = 5
			for range 40 {
				c := make([]float64, len(w))
				for k := range c {
					c[k] = strength * prior[k]
				}
				for i := range ll {
					t := math.Inf(-1)
					for k := range w {
						t = addLog(t, math.Log(w[k]+1e-12)+ll[i][k])
					}
					// A share of pairs is wrong or strange: do not chase them.
					t = addLog(t, math.Log(0.02)-2*math.Log(200*usual[d]*4)-2*math.Log(6*usual[d]))
					for k := range w {
						c[k] += math.Exp(math.Log(w[k]+1e-12) + ll[i][k] - t)
					}
				}
				t := 0.0
				for _, v := range c {
					t += v
				}
				for k := range w {
					w[k] = math.Round(c[k]/t*1e4) / 1e4
				}
			}
			o.Ways[d][b] = w
			o.Resume[d][b] = (events[d][b] + 2*l.Resume[d][b]*1000) / (exposure[d][b] + 2000)
			say("%-8s gap %d: %4d links, ways %v, resumes after %.0f s", d, b, len(ps), w, 1/o.Resume[d][b])
		}
		o.Fresh[d] = clamp((first[d]+1)/(all[d]+10), 0.02, 0.8)
		say("%-8s %.0f of %.0f pieces after three hours are of new entities", d, first[d], all[d])
	}
	o.Ways[0], o.Resume[0], o.Fresh[0] = o.Ways[1], o.Resume[1], o.Fresh[1]
	total := 0.0
	for _, v := range classes {
		total += v + 2
	}
	o.ClassPrior = make([]float64, len(classes))
	for i, v := range classes {
		o.ClassPrior[i] = math.Round((v+2)/total*1e4) / 1e4
	}

	// The weights: which of the possible predecessors, or none, is the true one?
	o.Kinematic, o.Feature = 1, 1
	hint := o.Hint
	o.Hint, o.Join = 0, 0
	type choice struct {
		base, dens, feat, hint []float64 // the first is "none"
		right                  int
	}
	var cs []choice
	for _, run := range runs {
		g := NewGraph(&o, Uses{Features: true})
		var ns []*Node
		truth := map[*Node]string{}
		begin := math.Inf(1)
		for _, n := range run {
			begin = min(begin, n.A.T)
		}
		run = slices.DeleteFunc(slices.Clone(run), func(n Labelled) bool { return n.A.T > begin+window })
		for _, n := range run {
			m := *n.Node // a fresh copy: other graphs hold the original
			m.preds, m.succs, m.ent = nil, nil, nil
			ns = append(ns, &m)
			truth[&m] = n.Entity
			next[&m] = next[n.Node]
		}
		same := map[*Node]*Node{}
		for i, n := range run {
			same[n.Node] = ns[i]
		}
		for i, n := range run {
			ns[i].hint = same[n.hint]
			g.Add(ns[i])
		}
		g.Connect(ns)
		for _, n := range ns {
			if truth[n] == "" || len(n.preds) == 0 || n.A.T < g.first+3600 {
				continue
			}
			c := choice{base: []float64{0}, dens: []float64{0}, feat: []float64{0}, hint: []float64{0}}
			for i, p := range n.preds {
				again, _ := o.Waits(n.A.T-p.from.B.T, p.from.Dom)
				base := again - n.rate
				c.base, c.dens = append(c.base, base), append(c.dens, p.kin-base)
				c.feat = append(c.feat, Same(p.from.Ev, n.Ev, g.prior))
				h := 0.0
				if n.hint == p.from {
					h = 1
				}
				c.hint = append(c.hint, h)
				if truth[p.from] == truth[n] && same[next[p.from]] == n {
					c.right = i + 1
				}
			}
			cs = append(cs, c)
		}
	}
	score := func(k, f, h, j float64) float64 {
		s := 0.0
		for _, c := range cs {
			t, r := math.Inf(-1), 0.0
			for i := range c.base {
				v := c.base[i] + k*c.dens[i] + f*c.feat[i] + h*c.hint[i] + j
				if i == 0 {
					v = 0
				}
				if i == c.right {
					r = v
				}
				t = addLog(t, v)
			}
			s += r - t
		}
		return s / float64(max(1, len(cs)))
	}
	k, f, h, j := 1.0, 1.0, hint, 0.0
	best := score(k, f, h, j)
	say("%d choices; log score %.4f without weights, %.4f without features", len(cs), best, score(k, 0, h, j))
	for step := 0.4; step > 0.02; step /= 2 {
		for moved := true; moved; {
			moved = false
			for _, d := range [][4]float64{{step}, {-step}, {0, step}, {0, -step}, {0, 0, 2 * step}, {0, 0, -2 * step}, {0, 0, 0, 2 * step}, {0, 0, 0, -2 * step}} {
				if k+d[0] < 0.05 || f+d[1] < 0 {
					continue
				}
				if s := score(k+d[0], f+d[1], h+d[2], j+d[3]); s > best+1e-6 {
					best, k, f, h, j, moved = s, k+d[0], f+d[1], h+d[2], j+d[3], true
				}
			}
		}
	}
	o.Kinematic, o.Feature, o.Hint, o.Join = k, f, h, j
	nof := math.Inf(-1)
	for kk := 0.1; kk < 1.6; kk += 0.1 {
		for hh := -1.0; hh < 7; hh += 1 {
			for jj := -4.0; jj <= 4; jj++ {
				nof = max(nof, score(kk, 0, hh, jj))
			}
		}
	}
	say("log score %.4f with kinematics %.2f, features %.2f, hint %.2f, join %.2f; %.4f with the best weights but no features", best, k, f, h, j, nof)
	o.Note = fmt.Sprintf("learned from %d links and %d choices", links, len(cs))
	return &o
}
