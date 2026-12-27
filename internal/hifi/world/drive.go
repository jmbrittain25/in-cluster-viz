package world

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var far = math.Inf(1)

// move is an act that follows a path, away from any site.
func move(p path) act {
	return act{path: p, begin: p[0].s, site: -1, to: -1, arrive: far, free: 60}
}

func stay(sec float64, ph phase, dom wire.Kind, site int) act {
	return act{dur: math.Ceil(sec), phase: ph, dom: dom, site: site}
}

// driver holds how one road vehicle is driven.
type driver struct {
	factor float64 // of the usual speed on a road
	top    float64 // m/s
	side   float64 // sideways acceleration accepted in bends, m/s2
	up     float64 // m/s2
	down   float64
	tight  float64 // least radius in yards and at street corners, metres
	calm   bool    // no stops in traffic, as in a convoy under escort
}

// trip builds up the corners of a way by road.
type trip struct {
	w  *World
	d  *driver
	cs []corner
	// stops are indices of corners at which it waits in traffic.
	stops []int
}

const (
	markYard = iota
	markRoad
	markBridge
	markField
	markRamp
	markWater
)

func (t *trip) add(lon, lat, r, v float64, mark int) {
	t.cs = append(t.cs, corner{lon: lon, lat: lat, r: r, ramp: min(40, r/2), v: v, mark: mark})
}

// inside adds a way within a site, given as pairs of local metres.
func (t *trip) inside(p *place, way []float64) {
	for k := 0; k+1 < len(way); k += 2 {
		lon, lat := p.ll(way[k], way[k+1])
		t.add(lon, lat, t.d.tight, min(roadSpeed[yard], t.d.top)*(0.8+0.2*t.d.factor), markYard)
	}
}

func lane(k uint8) float64 {
	if k <= motorway {
		return 5.4
	}
	return 1.9 + 0.1*float64(k&1)
}

// roads adds the way through nodes, on the right-hand side.
func (t *trip) roads(nodes []int32, r *rand.Rand) {
	n := t.w.geo.roads
	for i, k := range nodes {
		var before, after arc
		var in, out float64
		if i > 0 {
			before = n.arc(nodes[i-1], k)
			in = dir(n.lon[nodes[i-1]], n.lat[nodes[i-1]], n.lon[k], n.lat[k])
		}
		if i+1 < len(nodes) {
			after = n.arc(k, nodes[i+1])
			out = dir(n.lon[k], n.lat[k], n.lon[nodes[i+1]], n.lat[nodes[i+1]])
		}
		if i == 0 {
			before, in = after, out
		}
		if i+1 == len(nodes) {
			after, out = before, in
		}
		half := wrap(out-in) / 2
		side := min(lane(before.kind), lane(after.kind)) * min(1.6, 1/max(0.4, math.Cos(half)))
		s, c := math.Sincos(in + half + math.Pi/2)
		lon, lat := geo.Step(n.lon[k], n.lat[k], side*s, side*c)
		v := min(roadSpeed[after.kind]*t.d.factor, t.d.top)
		radius := [...]float64{700, 450, 250, 60, 9, t.d.tight}[max(before.kind, after.kind)]
		mark := markRoad
		if after.bridge {
			mark = markBridge
		}
		if !t.d.calm && before.kind == street && after.kind == street && i > 0 && i+1 < len(nodes) && r.Float64() < 0.22 {
			// Wait before the crossing, not on it.
			sb, cb := math.Sincos(in)
			lo, la := geo.Step(lon, lat, -14*sb, -14*cb)
			t.add(lo, la, 9, v, markRoad)
			t.stops = append(t.stops, len(t.cs)-1)
		}
		t.add(lon, lat, max(radius, t.d.tight), v, mark)
	}
}

// kerbAt is a parking place at a kerb: where, which way, and the street's ends.
func (w *World) kerbAt(s spot) (lon, lat, head float64, a, b int32) {
	n := w.geo.roads
	st := &n.stops[s.town]
	e := s.kerb / kerbSpots
	a, b = st.kerb[2*e], st.kerb[2*e+1]
	k := s.kerb % kerbSpots
	if k >= kerbSpots/2 {
		a, b, k = b, a, k-kerbSpots/2
	}
	head = dir(n.lon[a], n.lat[a], n.lon[b], n.lat[b])
	sin, cos := math.Sincos(head)
	along := 34 + 18*float64(k)
	lon, lat = geo.Step(n.lon[a], n.lat[a], along*sin+4.7*cos, along*cos-4.7*sin)
	return
}

// leave adds the way from a spot to the network. It returns the node reached and
// the one that must not come next.
func (t *trip) leave(s spot) (node, not int32) {
	if s.site >= 0 {
		p := t.w.geo.Sites[s.site]
		o := p.Slots[s.slot].O
		t.inside(p, o[:len(o)-2]) // the last point is the gate, a node of the network
		return p.node, -1
	}
	lon, lat, head, a, b := t.w.kerbAt(s)
	sin, cos := math.Sincos(head)
	t.add(lon, lat, 12, 4, markRoad)
	lo, la := geo.Step(lon, lat, 5*sin, 5*cos)
	t.add(lo, la, 12, 5, markRoad)
	lo, la = geo.Step(lon, lat, 15*sin-2.8*cos, 15*cos+2.8*sin)
	t.add(lo, la, 12, 8, markRoad)
	return b, a
}

// enter adds the way from the network to a spot.
func (t *trip) enter(s spot) {
	if s.site >= 0 {
		p := t.w.geo.Sites[s.site]
		t.inside(p, p.Slots[s.slot].I[2:])
		return
	}
	lon, lat, head, _, _ := t.w.kerbAt(s)
	sin, cos := math.Sincos(head)
	lo, la := geo.Step(lon, lat, -15*sin-2.8*cos, -15*cos+2.8*sin)
	t.add(lo, la, 12, 6, markRoad)
	lo, la = geo.Step(lon, lat, -5*sin, -5*cos)
	t.add(lo, la, 12, 3, markRoad)
	t.add(lon, lat, 12, 3, markRoad)
}

// door is the node by which a spot is entered, and the one after it.
func (w *World) door(s spot) (node, next int32) {
	if s.site >= 0 {
		return w.geo.Sites[s.site].node, -1
	}
	_, _, _, a, b := w.kerbAt(s)
	return a, b
}

// finish turns the corners into acts.
func (t *trip) finish(from, to int, r *rand.Rand) []act {
	at := make([]int, len(t.cs)) // knots of the stops come from the marks
	for i := range t.cs {
		at[i] = t.cs[i].mark
		t.cs[i].mark = i
	}
	d := trace(t.cs, 125)
	p := d.path
	lay(p, func(i int) bool { return at[d.leg[i]] == markBridge })
	beach(p, func(i int) int { return at[d.leg[i]] })
	wait := map[int]bool{}
	for _, k := range t.stops {
		wait[k] = true
	}
	first, last := len(p), 0 // knots outside sites
	for i := range p {
		k := &p[i]
		leg := d.leg[i]
		v := t.cs[leg].v
		k.v2 = float32(v * v)
		if b := math.Abs(float64(k.bend)); b > 1e-6 {
			k.v2 = min(k.v2, float32(t.d.side/b), float32(0.45*0.45/(b*b))) // and at most 26 degrees a second
		}
		// Steep ground slows heavy vehicles down.
		k.v2 *= float32(max(0.3, 1-3*math.Abs(float64(k.slope))))
		k.phase, k.dom = driving, wire.Ground
		switch at[leg] {
		case markField:
			k.phase = offRoad
		case markRamp:
			k.phase = ramp
		case markWater:
			k.phase, k.dom = swimming, wire.Maritime
		}
		if at[leg] != markYard {
			first, last = min(first, i), i
		}
	}
	leave, arrive := 0.0, far
	if from >= 0 && first < len(p) {
		leave = p[first].s
	}
	if to >= 0 {
		arrive = p[min(last+1, len(p)-1)].s
	}
	var cut []int
	for i := 1; i+1 < len(p); i++ {
		if wait[d.leg[i]] && !wait[d.leg[i-1]] {
			p[i].v2 = 0
			cut = append(cut, i)
		}
	}
	p.pace(0, 0, t.d.up, t.d.down)
	var out []act
	begin := 0
	part := func(a, b int) {
		m := move(p[a : b+1])
		m.site, m.to, m.leave, m.arrive = from, to, leave, arrive
		out = append(out, m)
	}
	for _, c := range cut {
		part(begin, c)
		out = append(out, stay(7+30*r.Float64(), stopped, wire.Ground, -1))
		begin = c
	}
	part(begin, len(p)-1)
	return out
}

// lay puts a path on the ground, and on a gentle arch across bridges.
func lay(p path, bridge func(int) bool) {
	s := ground()
	n := len(p)
	z := make([]float64, n)
	for i := range p {
		z[i] = s.relief(p[i].lon, p[i].lat)
		if z[i] > -1 && z[i] < 1 {
			z[i] = 1
		}
	}
	if bridge != nil {
		for i := 0; i < n; i++ {
			if !bridge(i) {
				continue
			}
			j := i
			for j+1 < n && bridge(j) {
				j++
			}
			a, b := z[i], z[j]
			for k := i; k <= j; k++ {
				u := (p[k].s - p[i].s) / max(1, p[j].s-p[i].s)
				z[k] = a + (b-a)*u + 40*u*(1-u) // a gentle arch
			}
			i = j
		}
	}
	// Roads cut through humps and fill hollows: no steeper than one in six, half
	// way between the least that lies above such ground and the most below it.
	const steep = 0.17
	first, final := z[0], z[n-1]
	hi, lo := append([]float64{}, z...), append([]float64{}, z...)
	for i := 1; i < n; i++ {
		d := steep * (p[i].s - p[i-1].s)
		hi[i], lo[i] = max(hi[i], hi[i-1]-d), min(lo[i], lo[i-1]+d)
	}
	for i := n - 2; i >= 0; i-- {
		d := steep * (p[i+1].s - p[i].s)
		hi[i], lo[i] = max(hi[i], hi[i+1]-d), min(lo[i], lo[i+1]+d)
	}
	for i := range z {
		z[i] = (hi[i] + lo[i]) / 2
	}
	z = p.soften(z, 60)
	// Both ends stand on the ground as it is.
	total := p.length()
	a, b := first-z[0], final-z[n-1]
	for i := range p {
		s := p[i].s
		p[i].z = float32(z[i] + a*(1-smooth(s/400)) + b*(1-smooth((total-s)/400)))
	}
	p.grade()
}
