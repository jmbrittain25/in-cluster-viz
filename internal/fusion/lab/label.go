package lab

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// Label names the entity of every node of an engine by the truth: the one that
// has at least four in five of its hits. Others get none.
func (r *Recording) Label(e *fusion.Engine) []fusion.Labelled {
	owner := map[string]string{}
	for i := range r.Items {
		if it := &r.Items[i]; len(it.Entities) > 0 {
			owner[it.Header().ID] = it.Entities[0]
		}
	}
	var o []fusion.Labelled
	for _, n := range e.Graph.Nodes {
		l := fusion.Labelled{Node: n}
		if n.Piece == nil {
			l.Entity = owner[n.ID]
		} else {
			c := map[string]int{}
			for _, h := range n.Piece.Hits {
				c[owner[h.ID]]++
			}
			for k, v := range c {
				if float64(v) >= 0.8*float64(len(n.Piece.Hits)) {
					l.Entity = k
				}
			}
		}
		if b := r.Beings[l.Entity]; b != nil {
			l.Class = b.Class
		} else {
			l.Entity = ""
		}
		o = append(o, l)
	}
	return o
}

// Emitters counts which classes carried what was heard, as shares by type. Each
// carrier counts once for each type.
func (r *Recording) Emitters() map[string][]float64 {
	seen := map[[2]string]bool{}
	members := map[string]float64{}
	for _, b := range r.Beings {
		members[b.Class]++
	}
	o := map[string][]float64{}
	for i := range r.Items {
		it := &r.Items[i]
		if it.Signal == nil || len(it.Entities) == 0 || len(it.Signal.Emitters) == 0 {
			continue
		}
		b, t := r.Beings[it.Entities[0]], it.Signal.Emitters[0].Name
		if k := [2]string{b.ID, t}; b != nil && !seen[k] {
			seen[k] = true
			if o[t] == nil {
				o[t] = make([]float64, len(fusion.Classes))
			}
			for c := range fusion.Classes {
				if fusion.Classes[c].ID == b.Class {
					o[t][c] += 1 / members[b.Class] // the share of the class that was heard so
				}
			}
		}
	}
	for _, v := range o {
		total := 0.0
		for _, x := range v {
			total += x
		}
		for i := range v {
			v[i] = math.Round(v[i]/total*1e4) / 1e4
		}
	}
	return o
}
