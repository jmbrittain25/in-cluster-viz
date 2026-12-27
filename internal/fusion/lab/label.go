package lab

import (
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
