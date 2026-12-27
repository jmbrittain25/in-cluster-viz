package fusion

import (
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Some data has no chain of its own: interceptions, and detections that no track
// took. It is held against where every entity was at that time, now that more is
// known than when it was collected.

const (
	sure     = 0.9      // least probability to attach something
	patience = 6 * 3600 // seconds for which something may wait for its entity
)

// again is when to try once more: what is known around a time grows ever more
// slowly.
func again(now, t float64) float64 { return now + max(1200, (now-t)/2) }

// Attached is the match of one file with one entity, for the record.
type Attached struct {
	ID     string
	Entity *Entity
	Prob   float64
}

// candidates lists entities with something seen within reach seconds of t.
func (g *Graph) candidates(t, reach float64) []*Entity {
	var o []*Entity
	for e := range g.Entities {
		from, to := e.Span()
		if from-reach <= t && t <= to+reach {
			o = append(o, e)
		}
	}
	slices.SortFunc(o, func(a, b *Entity) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return o
}

// where caches the places of entities at times that many files share.
type where struct {
	e *Entity
	k Kin
	b []float64 // shares of the classes
}

// Hear matches interceptions. Those that find no entity with enough certainty
// are returned to wait for more data.
func (g *Graph) Hear(hs []*Heard, beliefs func(*Entity) []float64) (waiting []*Heard, done []Attached) {
	const reach = 900.0
	type result struct {
		best *Entity
		prob float64
	}
	res := make([]result, len(hs))
	all := slices.Collect(func(yield func(*Entity) bool) {
		for _, e := range g.sorted() {
			if !yield(e) {
				return
			}
		}
	})
	parallel(len(hs), func(i int) {
		h := hs[i]
		if g.Now < h.next {
			return
		}
		// Emitters on things that nobody tracks: so many in the region.
		none := math.Log(150 / 1.2e12)
		total := none
		var best *Entity
		top := math.Inf(-1)
		for _, e := range all {
			near, wait := e.rough(h.t)
			if wait > reach || !math.IsInf(h.reach, 1) && near.far(h.lon, h.lat, wait, h.reach, e.Domain()) {
				continue
			}
			k, _, ok := e.At(h.t)
			if !ok {
				continue
			}
			l := h.from(&k)
			if l < none-12 {
				continue
			}
			// Does what it is fit what was heard?
			b := beliefs(e)
			p := 0.0
			for c := range b {
				p += b[c] * math.Exp(h.ev[c*len(scales)])
			}
			l += math.Log(p * float64(len(b)))
			l += g.known(e, &h.print)
			total = addLog(total, l)
			if l > top {
				top, best = l, e
			}
		}
		if best != nil {
			res[i] = result{best, math.Exp(top - total)}
		}
	})
	for i, h := range hs {
		r := res[i]
		if r.best == nil || r.prob < sure {
			if h.t > g.Now-patience {
				if g.Now >= h.next {
					h.next = again(g.Now, h.t)
				}
				waiting = append(waiting, h)
			}
			continue
		}
		done = append(done, Attached{h.s.ID, r.best, r.prob})
		h.print.Confidence = r.prob
		r.best.hear(h, r.prob, g)
	}
	return waiting, done
}

func (g *Graph) sorted() []*Entity {
	o := make([]*Entity, 0, len(g.Entities))
	for e := range g.Entities {
		o = append(o, e)
	}
	slices.SortFunc(o, func(a, b *Entity) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return o
}

// known compares a print with those that an entity showed before.
func (g *Graph) known(e *Entity, p *Print) float64 {
	x := *p
	x.Confidence = 1
	best, any := math.Inf(-1), false
	look := func(ps []Print) {
		for i := range ps {
			if ps[i].Type == x.Type {
				any = true
				best = max(best, g.prints.match(&ps[i], &x))
			}
		}
	}
	for _, n := range e.Nodes {
		look(n.Prints)
	}
	if e.Stream != nil {
		look(e.Stream.Prints)
	}
	if !any {
		return 0
	}
	return best
}

// hear leaves what was heard with the node, or else the stream, that was nearest
// in time: if the entity is taken apart later, it goes where that goes.
func (e *Entity) hear(h *Heard, prob float64, g *Graph) {
	n, near := e.nearest(h.t, true)
	e.dirty = true
	if s := e.Stream; s != nil && (n == nil || near > 0) {
		var fresh bool
		if s.Prints, fresh = keep(s.Prints, h.print); fresh {
			s.heard.Add(h.ev, prob)
			s.Ev = sum(s.said, s.heard)
			s.self = logSum(s.Ev, g.prior)
		}
		return
	}
	if n == nil {
		return
	}
	var fresh bool
	if n.Prints, fresh = keep(n.Prints, h.print); fresh {
		if n.heard == nil {
			n.heard = NewEvidence()
		}
		n.heard.Add(h.ev, prob)
		n.Ev = sum(n.own, n.heard)
		n.self = logSum(n.Ev, g.prior)
	}
}

func sum(a, b Evidence) Evidence {
	o := NewEvidence()
	o.Add(a, 1)
	if b != nil {
		o.Add(b, 1)
	}
	return o
}

// Collect gives detections that no track took to the entities that they fit.
func (g *Graph) Collect(hits []*Hit) (waiting []*Hit) {
	const reach = 1200.0
	all := g.sorted()
	best := make([]*Entity, len(hits))
	parallel(len(hits), func(i int) {
		h := hits[i]
		if g.Now < h.next {
			return
		}
		o := &h.Obs
		// What else it could be: a false alarm, or something that nobody tracks.
		none := math.Log(6e-10)
		if h.Mode == wire.Air {
			none = math.Log(3e-11)
		}
		u := usual[kindOf(h)]
		none += gauss(o.Rate, math.Hypot(u, 1)) + math.Log(g.L.Strays+h.bogus/(1-min(h.bogus, 0.999)))
		if h.bogus > 0.5 {
			return
		}
		total, top := none, math.Inf(-1)
		for _, e := range all {
			d := e.Domain()
			if d != kindOf(h) && (d == wire.Air || h.Mode == wire.Air) {
				continue
			}
			near, wait := e.rough(o.T)
			if wait > reach || near.far(o.Lon, o.Lat, wait, 6*math.Sqrt(o.R[0]+o.R[2]), d) {
				continue
			}
			k, wait, ok := e.At(o.T)
			if !ok || wait > reach || wait == 0 && len(e.Nodes) > 0 && e.sawAt(o.T, h.Dwell) {
				continue
			}
			if geo.Distance(k.Lon, k.Lat, o.Lon, o.Lat) > 6*math.Sqrt(k.P[0][0]+k.P[1][1]+o.R[0]+o.R[2]) {
				continue
			}
			l, _ := k.Update(o)
			total = addLog(total, l)
			if l > top {
				top, best[i] = l, e
			}
		}
		if best[i] != nil && math.Exp(top-total) < sure {
			best[i] = nil
		}
	})
	for i, h := range hits {
		if best[i] != nil {
			if n, _ := best[i].nearest(h.Obs.T, false); n != nil {
				n.Loose = append(n.Loose, h)
			} else {
				best[i].Stream.Loose = append(best[i].Stream.Loose, h)
			}
			h.raw = nil
		} else if h.Obs.T > g.Now-patience/2 {
			if g.Now >= h.next {
				h.next = again(g.Now, h.Obs.T)
			}
			waiting = append(waiting, h)
		}
	}
	return waiting
}

// sawAt says whether one of the hits of an entity is of the same dwell.
func (e *Entity) sawAt(t float64, dwell string) bool {
	for _, n := range e.Nodes {
		if n.Piece == nil || n.A.T > t+5 || n.B.T < t-5 {
			continue
		}
		for _, h := range n.Piece.Hits {
			if h.Dwell == dwell {
				return true
			}
		}
	}
	return false
}
