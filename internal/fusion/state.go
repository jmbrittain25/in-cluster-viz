package fusion

import (
	"math"
	"slices"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// reverse turns time around, so that the same prediction serves both ways.
func (k Kin) reverse() Kin {
	k.T = -k.T
	k.VE, k.VN = -k.VE, -k.VN
	for i := range 2 {
		for j := range 2 {
			k.P[i][j+2], k.P[j+2][i] = -k.P[i][j+2], -k.P[j+2][i]
		}
	}
	return k
}

// Back moves a state to an earlier time.
func (k Kin) Back(t float64, m Motion) Kin { return k.reverse().Predict(-t, m).reverse() }

// between is how motion is modelled from one sighting to the next when only one
// answer is wanted, not all the ways to get there.
func between(d wire.Kind, dt float64) Motion {
	u := usual[d]
	if dt < 900 {
		return Motion{3600, 0.4 * u, true}
	}
	return Motion{1800, 0.7 * u, false}
}

// At is where an entity was at a time, from what was seen before and after it.
// wait is the time to the nearest sighting; ok is false if there is none at all.
func (e *Entity) At(t float64) (k Kin, wait float64, ok bool) {
	var a, b *Kin
	var dom wire.Kind
	i := sort.Search(len(e.Nodes), func(i int) bool { return e.Nodes[i].A.T > t })
	if i < len(e.Nodes) {
		b, dom = &e.Nodes[i].A, e.Nodes[i].Dom
	}
	if i > 0 {
		n := e.Nodes[i-1]
		dom = n.Dom
		if n.B.T >= t {
			if n.Piece != nil {
				return n.Piece.At(t), 0, true
			}
			return n.B, 0, true
		}
		a = &n.B
		p := n.Piece
		for i == len(e.Nodes) && p != nil && p.next != nil && !p.next.known && p.next.Hits[0].Obs.T <= t {
			p = p.next // the tracker goes on with it, and the next round will check that
		}
		if p != nil && p.tip.T > a.T {
			// Hits since the last round. They are not smoothed yet, but newer.
			tip := p.tip
			if tip.T >= t {
				tip = tip.Back(t, within[p.Kind])
			}
			a = &tip
		}
	}
	if s := e.Stream; s != nil {
		if dom == wire.Unknown {
			dom = s.Dom
		}
		r := s.Reports
		j := sort.Search(len(r), func(i int) bool { return r[i].T > t })
		if j < len(r) && (b == nil || r[j].T < b.T) {
			b = &r[j]
		}
		if j > 0 && (a == nil || r[j-1].T > a.T) {
			a = &r[j-1]
		}
	}
	switch {
	case a == nil && b == nil:
		return k, 0, false
	case b == nil:
		return a.Predict(t, between(dom, t-a.T)), t - a.T, true
	case a == nil:
		return b.Back(t, between(dom, b.T-t)), b.T - t, true
	}
	m := between(dom, b.T-a.T)
	x, y := a.Predict(t, m), b.Back(t, m)
	// What both know of each other's end is little when the gap is long.
	return Fuse(&x, &y), min(t-a.T, b.T-t), true
}

// rough is the nearest thing that was seen of an entity around a time, and how
// far off in time that is: enough to rule most entities out at little cost.
func (e *Entity) rough(t float64) (k *Kin, wait float64) {
	wait = math.Inf(1)
	take := func(x *Kin) {
		if d := math.Abs(x.T - t); d < wait {
			k, wait = x, d
		}
	}
	i := sort.Search(len(e.Nodes), func(i int) bool { return e.Nodes[i].A.T > t })
	if i < len(e.Nodes) {
		take(&e.Nodes[i].A)
	}
	if i > 0 {
		n := e.Nodes[i-1]
		take(&n.B)
		if n.Piece != nil && n.B.T > t {
			p := n.Piece.Path
			j := sort.Search(len(p), func(j int) bool { return p[j].T >= t })
			take(&p[min(j, len(p)-1)])
			take(&p[max(j-1, 0)])
		}
	}
	if s := e.Stream; s != nil {
		r := s.Reports
		j := sort.Search(len(r), func(i int) bool { return r[i].T > t })
		if j < len(r) {
			take(&r[j])
		}
		if j > 0 {
			take(&r[j-1])
		}
	}
	return
}

// far says that an entity last seen at k can't have come within reach metres of
// a place in the time between.
func (k *Kin) far(lon, lat, wait, reach float64, d wire.Kind) bool {
	reach += topSpeed[d]*1.3*wait + 6*math.Sqrt(k.P[0][0]+k.P[1][1]) + 200
	return math.Abs(k.Lat-lat)*110e3 > reach || geo.Distance(k.Lon, k.Lat, lon, lat) > reach
}

// Domain is the domain that the newest sighting was in.
func (e *Entity) Domain() wire.Kind {
	if n := len(e.Nodes); n > 0 {
		return e.Nodes[n-1].Dom
	}
	if e.Stream != nil {
		return e.Stream.Dom
	}
	return wire.Unknown
}

// Span is the time from first to last sighting.
func (e *Entity) Span() (from, to float64) {
	from, to = math.Inf(1), math.Inf(-1)
	if n := len(e.Nodes); n > 0 {
		from, to = e.Nodes[0].A.T, e.Nodes[n-1].B.T
	}
	if s := e.Stream; s != nil && len(s.Reports) > 0 {
		from, to = min(from, s.Reports[0].T), max(to, s.Reports[len(s.Reports)-1].T)
	}
	return
}

// Loose lists the detections that no track took but that fit this entity.
func (e *Entity) Loose() (o []*Hit) {
	for _, n := range e.Nodes {
		o = append(o, n.Loose...)
	}
	if e.Stream != nil {
		o = append(o, e.Stream.Loose...)
	}
	return o
}

// nearest is the node that was seen closest to a time, and how far off that is.
func (e *Entity) nearest(t float64, pieces bool) (n *Node, near float64) {
	near = math.Inf(1)
	for _, x := range e.Nodes {
		if pieces && x.Piece == nil {
			continue
		}
		if d := max(x.A.T-t, t-x.B.T, 0); d < near {
			n, near = x, d
		}
	}
	return
}

// Beliefs is all that is known of class and size.
func (g *Graph) Beliefs(e *Entity) Beliefs { return g.Evidence(e).Beliefs(g.prior) }

// Evidence adds up everything that belongs to an entity.
func (g *Graph) Evidence(e *Entity) Evidence {
	sum := NewEvidence()
	for _, n := range e.Nodes {
		sum.Add(n.Ev, 1)
	}
	if e.Stream != nil {
		sum.Add(e.Stream.Ev, 1)
	}
	return sum
}

// Trail is the best history of an entity: all its measurements, whatever feed
// they came from and whenever they arrived, smoothed in one go.
func (e *Entity) Trail() *Piece {
	p := &Piece{ID: e.ID, Kind: e.Domain()}
	for _, n := range e.Nodes {
		if n.Piece != nil {
			p.Hits = append(p.Hits, n.Piece.Hits...)
		} else {
			p.Hits = append(p.Hits, &Hit{Obs: observed(&n.A, false)})
		}
	}
	p.Hits = append(p.Hits, e.Loose()...)
	if e.Stream != nil {
		for i := range e.Stream.Reports {
			p.Hits = append(p.Hits, &Hit{Obs: observed(&e.Stream.Reports[i], true)})
		}
	}
	if len(p.Hits) == 0 {
		return nil
	}
	slices.SortStableFunc(p.Hits, func(a, b *Hit) int {
		if a.Obs.T < b.Obs.T {
			return -1
		} else if a.Obs.T > b.Obs.T {
			return 1
		}
		return 0
	})
	p.follow()
	return p
}

func observed(k *Kin, vel bool) Obs {
	return Obs{T: k.T, Lon: k.Lon, Lat: k.Lat, R: [3]float64{k.P[0][0], k.P[0][1], k.P[1][1]}, HasVel: vel, VE: k.VE, VN: k.VN, RV: (k.P[2][2] + k.P[3][3]) / 2}
}
