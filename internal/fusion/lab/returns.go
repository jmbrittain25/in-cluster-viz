package lab

import (
	"cmp"
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// Return is about entities that come back after a gap of From to To hours
// without anything from them.
type Return struct {
	From, To float64
	True     int // how often it happened
	Kept     int // of these, joined again to the same entity
	Joined   int // joins over such a gap that the fusion made
	Right    int // of these, those of one true entity
}

var returnEdges = []float64{0, 0.5, 1, 2, 4, 8, 12, 18, 24, 36, 48, math.MaxFloat32}

// Returns counts them by the length of the gap.
func (r *Recording) Returns(e *fusion.Engine) []Return {
	o := make([]Return, len(returnEdges)-1)
	for i := range o {
		o[i].From, o[i].To = returnEdges[i], returnEdges[i+1]
	}
	bin := func(a, b *fusion.Node) *Return {
		h := max(0, b.A.T-a.B.T) / 3600
		for i := range o {
			if h < o[i].To {
				return &o[i]
			}
		}
		return &o[len(o)-1]
	}
	label := map[*fusion.Node]string{}
	same := map[string][]*fusion.Node{}
	for _, l := range r.Label(e) {
		if l.Entity != "" {
			label[l.Node] = l.Entity
			same[l.Entity] = append(same[l.Entity], l.Node)
		}
	}
	in := map[*fusion.Node]*fusion.Entity{}
	for x := range e.Graph.Entities {
		var last *fusion.Node
		for _, n := range x.Nodes {
			in[n] = x
			if last != nil && label[n] != "" && label[last] != "" {
				b := bin(last, n)
				b.Joined++
				if label[n] == label[last] {
					b.Right++
				}
			}
			last = n
		}
	}
	for _, ns := range same {
		slices.SortFunc(ns, func(a, b *fusion.Node) int { return cmp.Compare(a.A.T, b.A.T) })
		for i := 1; i < len(ns); i++ {
			// The piece that ends last before, since pieces can overlap.
			last := ns[i-1]
			for _, p := range ns[max(0, i-6):i] {
				if p.B.T > last.B.T {
					last = p
				}
			}
			b := bin(last, ns[i])
			b.True++
			if in[last] == in[ns[i]] {
				b.Kept++
			}
		}
	}
	return o
}

// Remembered is the mean number of entities seen within the memory of the
// fusion, sampled every hour: what has to be kept at hand.
func Remembered(e *fusion.Engine, from, to float64) float64 {
	n, sum := 0, 0
	for t := from + 3600; t <= to; t += 3600 {
		n++
		for x := range e.Graph.Entities {
			for _, a := range x.Nodes {
				if a.A.T <= t && a.B.T >= t-e.Graph.Forget {
					sum++
					break
				}
			}
		}
	}
	return float64(sum) / math.Max(1, float64(n))
}
