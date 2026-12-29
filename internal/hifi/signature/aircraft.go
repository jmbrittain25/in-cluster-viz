package signature

import "math"

// engine is one power plant: on the wing or on the body.
type engine struct {
	x, y, z float64 // middle of its front
	r, l    float64
	jet     bool // or a propeller
	blades  float64
}

// plane has the shape of a fixed-wing aircraft, in metres from the middle of its
// body, with a share of the length for places along it.
type plane struct {
	r            float64 // radius of the body
	nose, tail   float64 // lengths of the tapering ends, as shares of L
	wingX        float64 // where the leading edge meets the body
	wingZ        float64
	root, tip    float64 // chords
	sweep        float64 // of the leading edge, degrees
	rise         float64 // of the wings, degrees
	edgeR        float64 // radius of the leading edge
	fin          float64 // height of the fin above the body
	finChord     float64
	finSweep     float64
	tailSpan     float64
	tailUp       bool // tail plane on top of the fin
	engines      []engine
	dish         float64 // weather radar antenna, side of an equal square; 0 is none
	cockpit      float64 // area of the windows, m²
	dent         float64 // rms slope of the skin along the body, radians
	metal        float64 // share of power that skins reflect
	fittings     int
	fittingsMean float64 // m²
}

func (b *builder) plane(p plane) {
	b.airborne = true
	L := b.L
	// The body: an ellipsoid for the nose, a tube, and a cone that bends up.
	n0, t0 := L/2-p.nose*L, -L/2+p.tail*L
	b.add(part{kind: ellipsoid, p: vec{n0, 0, 0}, n: ahead, la: p.nose * L, lb: p.r, lc: p.r, gain: 0.5 * p.metal, cross: 0.002})
	pieces := max(2, int((n0-t0)/4))
	b.tube(vec{t0, 0, 0}, vec{n0, 0, 0}, p.r, pieces, p.dent, p.metal, vec{})
	b.cone(vec{t0, 0, 0}, vec{-L / 2, 0, 0.6 * p.r}, p.r, 0.2*p.r, 2, 2*p.dent, p.metal, vec{})
	b.solid(box((n0+t0)/2, 0, -0.85*p.r, n0-t0+0.3*p.nose*L, 1.7*p.r, 1.7*p.r))
	b.solid(box(-L/2+0.6*p.tail*L, 0, -0.4*p.r, 0.7*p.tail*L, p.r, p.r))

	if p.dish > 0 { // behind the radome; it stays where the last sweep left it
		s, c := math.Sincos(b.between(-1, 1))
		at := vec{L/2 - 0.4*p.nose*L, 0, 0}
		n := vec{c, s, 0}
		b.add(part{kind: plate, p: at, n: n, a: vec{-s, c, 0}, b: up, la: p.dish, lb: p.dish, sa: 0.004, sb: 0.004, gain: 0.3, cross: 0.01})
		b.hollow(at, ahead, 0.6*p.r*p.r*math.Pi, 0.5, 0.15)
	}
	b.hollow(vec{n0 + 0.3*p.nose*L, 0, 0.6 * p.r}, vec{0.8, 0, 0.6}, p.cockpit, 1.5, 0.15)

	b.wings(p)
	b.tailplanes(p)
	for _, e := range p.engines {
		b.power(e, p.metal)
	}

	k := box(0, 0, -p.r, 0.95*L, 2*p.r, 2*p.r)
	b.details(p.fittings, k, p.fittingsMean, 0)
}

// wings are thin boxes with a round leading edge and a sharp trailing edge.
func (b *builder) wings(p plane) {
	half := b.W / 2
	ts, tr := math.Tan(p.sweep*math.Pi/180), math.Tan(p.rise*math.Pi/180)
	le := func(y float64) vec { return vec{p.wingX - ts*y, y, p.wingZ + tr*y} }
	chord := func(y float64) float64 { return p.root + (p.tip-p.root)*y/half }
	for _, s := range [2]float64{-1, 1} {
		m := func(v vec) vec { return vec{v[0], s * v[1], v[2]} }
		in, out := le(0.8*p.r), le(half)
		span := out.plus(-1, in).unit()
		b.tube(m(in), m(out), p.edgeR, 3, 0.004, p.metal, m(vec{span[1], -span[0], 0}))
		back := out.plus(-p.tip, ahead)
		b.rim(m(in.plus(-chord(in[1]), ahead)), m(back), 3, 0.003, 0.7, vec{-1, 0, 0.2})
		b.rim(m(out), m(back), 1, 0, 1, vec{0, s, 0}) // tip
		const panels = 4
		for i := range panels {
			y := in[1] + (half-in[1])*(float64(i)+0.5)/panels
			c := chord(y)
			w := (half - in[1]) / panels
			mid := le(y).plus(-c/2, ahead)
			n := vec{0, -math.Sin(p.rise * math.Pi / 180), math.Cos(p.rise * math.Pi / 180)}
			b.add(part{kind: plate, p: m(mid.plus(0.06*c, up)), n: m(n), a: ahead, b: m(n.cross(ahead)),
				la: c, lb: w, sa: 0.1, sb: 0.015, gain: p.metal, cross: 0.003})
			mid[1] *= s
			b.solid(box(mid[0], mid[1], mid[2]-0.05*c, 0.85*c, w, 0.1*c))
			b.details(3, box(mid[0]-0.4*c, mid[1], mid[2]-0.02*c, 0.2*c, w, 0.08*c), 1.2*p.fittingsMean, 0) // flap tracks and vortex generators
		}
		// The corner of wing and body: the round body spreads it up and down.
		b.add(part{kind: dihedral, p: vec{p.wingX - p.root/2, s * 0.95 * p.r, p.wingZ}, n: right.times(s), a: ahead, b: up,
			la: p.root, lb: 0.7 * p.r, lc: 1.5 * p.r, sa: 0.01, sb: 0.5, gain: p.metal, cross: 0.01})
	}
}

func (b *builder) tailplanes(p plane) {
	ft := math.Tan(p.finSweep * math.Pi / 180)
	swept := 0.55 * p.tailSpan / 2 * math.Tan(p.sweep*math.Pi/180+0.09)
	// Far enough forward that a swept fin, or a tail plane on it, ends with the body.
	reach := ft*p.fin + 0.55*p.finChord
	if p.tailUp {
		reach = ft*p.fin + swept + 0.38*p.finChord
	}
	foot := vec{-b.L/2 + max(1.35*p.finChord, reach), 0, 0.7 * p.r}
	top := foot.add(vec{-ft * p.fin, 0, p.fin})
	tc := 0.55 * p.finChord
	b.tube(foot, top, 0.7*p.edgeR, 2, 0.004, p.metal, ahead)
	b.rim(foot.plus(-p.finChord, ahead), top.plus(-tc, ahead), 2, 0.003, 0.7, vec{-1, 0, 0})
	mean := (p.finChord + tc) / 2
	at := foot.add(top).times(0.5).plus(-mean/2, ahead)
	for _, s := range [2]float64{-1, 1} {
		b.face(at.plus(0.05, right.times(s)), right.times(s), ahead, up, mean, p.fin, 4, 0.02, 0.012, p.metal)
	}
	b.solid(box(at[0], 0, at[2]-p.fin/2, 0.8*mean, 0.1, p.fin))

	z := 0.5 * p.r
	x := foot[0] - 0.2*p.finChord
	floorAt := z
	if p.tailUp {
		z = top[2]
		x = top[0]
	}
	c := 0.62 * p.finChord
	for _, s := range [2]float64{-1, 1} {
		tip := vec{x - swept, s * p.tailSpan / 2, z + 0.1}
		root := vec{x, 0, z}
		d := tip.plus(-1, root).unit()
		n := vec{math.Abs(d[1]), -d[0] * s, 0}
		b.tube(root, tip, 0.6*p.edgeR, 2, 0.004, p.metal, n)
		b.rim(root.plus(-c, ahead), tip.plus(-0.6*c, ahead), 2, 0.003, 0.7, vec{-1, 0, 0.2})
		b.add(part{kind: plate, p: vec{x - c/2, s * p.tailSpan / 4, z + 0.1}, n: up, a: ahead, b: right,
			la: 0.8 * c, lb: p.tailSpan / 2, sa: 0.08, sb: 0.012, gain: p.metal, cross: 0.003})
		if !p.tailUp { // the corner of fin and tail plane
			b.add(part{kind: dihedral, p: vec{x - c/2, s * 0.1, floorAt}, n: right.times(s), a: ahead, b: up,
				la: 0.8 * c, lb: p.fin, lc: p.tailSpan / 2, sa: 0.015, sb: 0.08, gain: p.metal, cross: 0.01})
		}
	}
	b.details(8, box(at[0], 0, at[2]-p.fin/2, mean, 0.3, p.fin), p.fittingsMean, 0)
}

// power is a jet pod with a fan and a nozzle, or a propeller before a nacelle.
func (b *builder) power(e engine, metal float64) {
	front := vec{e.x, e.y, e.z}
	back := vec{e.x - e.l, e.y, e.z}
	b.tube(back, front, e.r, max(1, int(e.l/2)), 0.03, metal, vec{})
	b.solid(box(e.x-e.l/2, e.y, e.z-0.7*e.r, 0.9*e.l, 1.4*e.r, 1.4*e.r))
	area := math.Pi * e.r * e.r
	if e.jet {
		// Fan blades send back about a third of what goes down an inlet; a
		// nozzle is narrower and darker.
		b.hollow(front, ahead, 0.8*area, 0.5*e.l, 0.35)
		b.hollow(back, ahead.times(-1), 0.5*area, 0.4*e.l, 0.3)
		return
	}
	b.hollow(front.plus(-0.2, ahead), ahead, 0.25*area, 0.6, 0.3)
	b.hollow(back, ahead.times(-1), 0.1*area, 0.3, 0.3)
	b.details(4, box(e.x+0.2, e.y, e.z-0.3*e.r, 0.3, 0.6*e.r, 0.6*e.r), 0.3*e.r, 0)
	b.propeller(front.plus(0.3, ahead), ahead, 2.6*e.r, e.blades)
}

// propeller blades stand still here: how they turn is not modelled. Each is a
// twisted strip, so that its flash is wide.
func (b *builder) propeller(hub, axis vec, r, blades float64) {
	side := axis.cross(up)
	if axis == up {
		side = ahead
	}
	other := axis.cross(side)
	turn := b.between(0, 2*math.Pi)
	for i := range int(blades) {
		s, c := math.Sincos(turn + 2*math.Pi*float64(i)/blades)
		d := side.times(c).plus(s, other)
		b.rim(hub, hub.plus(r, d), 1, 0.02, 1, vec{})
		b.add(part{kind: plate, p: hub.plus(0.6*r, d), n: axis, a: d, b: axis.cross(d), la: 0.7 * r, lb: 0.09 * r, sa: 0.03, sb: 0.25, gain: 0.6, cross: 0.05})
		b.add(part{kind: plate, p: hub.plus(0.6*r, d), n: axis.times(-1), a: d, b: axis.cross(d), la: 0.7 * r, lb: 0.09 * r, sa: 0.03, sb: 0.25, gain: 0.6, cross: 0.05})
	}
}

func (b *builder) airliner() {
	b.plane(plane{r: 2, nose: 0.13, tail: 0.3, wingX: 0.16 * b.L, wingZ: -1.2, root: 7, tip: 1.6, sweep: 28, rise: 5, edgeR: 0.12,
		fin: 6.2, finChord: 5.5, finSweep: 40, tailSpan: 13, dish: 0.55, cockpit: 2, dent: 0.006, metal: 0.9, fittings: 46, fittingsMean: 1.1,
		engines: []engine{{x: 0.17 * b.L, y: -5.8, z: -2.2, r: 0.95, l: 4, jet: true}, {x: 0.17 * b.L, y: 5.8, z: -2.2, r: 0.95, l: 4, jet: true}}})
}

func (b *builder) widebody() {
	b.plane(plane{r: 3, nose: 0.11, tail: 0.27, wingX: 0.17 * b.L, wingZ: -1.8, root: 12, tip: 2.2, sweep: 34, rise: 6, edgeR: 0.2,
		fin: 9.5, finChord: 8.5, finSweep: 42, tailSpan: 21, dish: 0.7, cockpit: 2.5, dent: 0.006, metal: 0.8, fittings: 60, fittingsMean: 2.2,
		engines: []engine{{x: 0.18 * b.L, y: -9.8, z: -3.3, r: 1.6, l: 6.5, jet: true}, {x: 0.18 * b.L, y: 9.8, z: -3.3, r: 1.6, l: 6.5, jet: true}}})
}

func (b *builder) turboprop() {
	b.plane(plane{r: 1.35, nose: 0.13, tail: 0.32, wingX: 0.08 * b.L, wingZ: 1.35, root: 2.7, tip: 1.6, sweep: 3, rise: 1, edgeR: 0.08,
		fin: 4.2, finChord: 3.6, finSweep: 30, tailSpan: 8, tailUp: true, dish: 0.4, cockpit: 1.6, dent: 0.007, metal: 0.9, fittings: 36, fittingsMean: 0.6,
		engines: []engine{{x: 0.13 * b.L, y: -4.1, z: 0.9, r: 0.55, l: 4, blades: 6}, {x: 0.13 * b.L, y: 4.1, z: 0.9, r: 0.55, l: 4, blades: 6}}})
}

func (b *builder) businessJet() {
	b.plane(plane{r: 1.05, nose: 0.18, tail: 0.3, wingX: 0.05 * b.L, wingZ: -0.8, root: 4, tip: 1.2, sweep: 30, rise: 3, edgeR: 0.05,
		fin: 3, finChord: 3.2, finSweep: 48, tailSpan: 7.5, tailUp: true, dish: 0.3, cockpit: 1.2, dent: 0.007, metal: 0.9, fittings: 30, fittingsMean: 0.3,
		engines: []engine{{x: -0.17 * b.L, y: -1.7, z: 0.5, r: 0.5, l: 2.6, jet: true}, {x: -0.17 * b.L, y: 1.7, z: 0.5, r: 0.5, l: 2.6, jet: true}}})
}

func (b *builder) lightAircraft() {
	high := b.rng.Float64() < 0.6
	z := -0.4
	if high {
		z = 0.65
	}
	b.plane(plane{r: 0.6, nose: 0.12, tail: 0.5, wingX: 0.17 * b.L, wingZ: z, root: 1.6, tip: 1.2, sweep: 2, rise: 3, edgeR: 0.04,
		fin: 1.2, finChord: 1.3, finSweep: 35, tailSpan: 3.5, cockpit: 1.4, dent: 0.02, metal: 0.8, fittings: 26, fittingsMean: 0.07,
		engines: []engine{{x: b.L/2 - 0.2, r: 0.42, l: 1.1, blades: 2}}})
	for _, y := range [3]float64{-1, 0, 1} { // fixed wheels
		x := -0.3
		if y == 0 {
			x = 0.3 * b.L
		}
		b.details(2, box(x, y, -b.H/2, 0.4, 0.2, 0.5), 0.1, 0)
	}
}

func (b *builder) fighter() {
	b.plane(plane{r: 0.75, nose: 0.3, tail: 0.2, wingX: 0.1 * b.L, wingZ: 0.1, root: 5.5, tip: 1.2, sweep: 42, rise: 0, edgeR: 0.015,
		fin: 2.6, finChord: 3.2, finSweep: 48, tailSpan: 5.8, dish: 0.35, cockpit: 0.9, dent: 0.012, metal: 0.9, fittings: 34, fittingsMean: 0.12})
	// Inlets at the sides of the body, one engine at the tail, pylons with stores.
	for _, s := range [2]float64{-1, 1} {
		b.hollow(vec{0.14 * b.L, s * 0.9, 0}, vec{1, s * 0.15, 0}, 0.35, 5, 0.45)
		b.face(vec{0, s * 1.05, 0}, right.times(s), ahead, up, 4.5, 1, 1.5, 0.015, 0.05, 0.9)
		for _, y := range [2]float64{2.2, 3.4} {
			b.tube(vec{-2.4, s * y, -0.45}, vec{0.3, s * y, -0.45}, 0.12, 1, 0.004, 1, vec{})
			b.details(3, box(-1, s*y, -0.6, 2.5, 0.3, 0.6), 0.15, 0)
		}
	}
	b.hollow(vec{-b.L / 2, 0, 0}, ahead.times(-1), 0.7, 2, 0.4)
}

func (b *builder) transport() {
	var e []engine
	for _, y := range [4]float64{-10, -5, 5, 10} {
		e = append(e, engine{x: 0.21 * b.L, y: y, z: 1.6, r: 0.6, l: 4, blades: 4})
	}
	b.plane(plane{r: 2.2, nose: 0.13, tail: 0.38, wingX: 0.14 * b.L, wingZ: 2, root: 4.9, tip: 2.4, sweep: 2, rise: 2.5, edgeR: 0.15,
		fin: 6.8, finChord: 5.5, finSweep: 20, tailSpan: 16, dish: 0.6, cockpit: 3.5, dent: 0.007, metal: 0.9, fittings: 54, fittingsMean: 1.3, engines: e})
}

func (b *builder) drone() {
	b.plane(plane{r: 0.42, nose: 0.15, tail: 0.3, wingX: 0.02 * b.L, wingZ: 0.05, root: 1.2, tip: 0.6, sweep: 3, rise: 2, edgeR: 0.03,
		fin: 1, finChord: 0.9, finSweep: 25, tailSpan: 3.8, dent: 0.02, metal: 0.4, fittings: 26, fittingsMean: 0.05, cockpit: 0.05,
		engines: []engine{{x: -0.3 * b.L, r: 0.35, l: 1, z: 0.2}}})
	b.propeller(vec{-b.L / 2, 0, 0.1}, ahead.times(-1), 0.9, 3)
	b.add(part{kind: ellipsoid, p: vec{0.36 * b.L, 0, -0.45}, n: vec{0.5, 0, -0.5}.unit(), la: 0.2, lb: 0.2, lc: 0.2, cross: 0.01})                                                   // camera ball
	b.add(part{kind: plate, p: vec{0.33 * b.L, 0, 0.1}, n: vec{0.3, 0, 1}.unit(), a: vec{1, 0, -0.3}.unit(), b: right, la: 0.5, lb: 0.5, sa: 0.03, sb: 0.03, gain: 0.4, cross: 0.02}) // satellite dish
}

func (b *builder) seaplane() {
	b.plane(plane{r: 1.5, nose: 0.2, tail: 0.4, wingX: 0.13 * b.L, wingZ: 1.9, root: 3.6, tip: 3, sweep: 0, rise: 0, edgeR: 0.13,
		fin: 4.4, finChord: 3.4, finSweep: 25, tailSpan: 10, tailUp: true, dish: 0.3, cockpit: 2, dent: 0.012, metal: 0.9, fittings: 40, fittingsMean: 0.7,
		engines: []engine{{x: 0.2 * b.L, y: -3.7, z: 1.9, r: 0.55, l: 3, blades: 4}, {x: 0.2 * b.L, y: 3.7, z: 1.9, r: 0.55, l: 3, blades: 4}}})
	for _, s := range [2]float64{-1, 1} { // floats under the wing tips
		b.add(part{kind: ellipsoid, p: vec{0, s * 0.4 * b.W, -0.3}, n: up, la: 1.6, lb: 0.35, lc: 0.35, gain: 0.8, cross: 0.01})
		b.rim(vec{0, s * 0.4 * b.W, 0}, vec{0, s * 0.4 * b.W, 1.9}, 1, 0.01, 1, vec{})
	}
	// The chine: a hard edge along both sides of the hull.
	for _, s := range [2]float64{-1, 1} {
		b.rim(vec{-0.2 * b.L, s * 1.5, -0.6}, vec{0.35 * b.L, s * 1.3, -0.4}, 4, 0.01, 1, vec{0, s, 0})
	}
}

func (b *builder) helicopter() {
	b.airborne = true
	r := 1.05
	x := 0.2 * b.L
	cabin := box(x-0.2, 0, -r, 0.32*b.L, 1.8*r, 1.9*r)
	b.solid(cabin)
	b.add(part{kind: ellipsoid, p: vec{x + 0.14*b.L, 0, 0}, n: ahead, la: 0.13 * b.L, lb: r, lc: r, gain: 0.4, cross: 0.01})
	b.tube(vec{x - 0.17*b.L, 0, 0}, vec{x + 0.14*b.L, 0, 0}, r, 3, 0.03, 0.8, vec{})
	b.cone(vec{x - 0.17*b.L, 0, 0.3}, vec{-0.47 * b.L, 0, 0.7}, 0.45, 0.18, 3, 0.015, 0.8, vec{}) // boom
	b.hollow(vec{x + 0.2*b.L, 0, 0.3}, vec{1, 0, 0.5}, 2, 2, 0.12)                                // glass cockpit
	for _, s := range [2]float64{-1, 1} {
		b.hollow(vec{x, s * r, 0}, vec{0, s, 0.2}, 1.8, 1.5, 0.08)                 // doors
		b.hollow(vec{x + 0.8, s * 0.5, 1.3}, vec{1, s * 0.5, 0.2}, 0.15, 0.5, 0.4) // inlets
		b.hollow(vec{x - 2.4, s * 0.5, 1.3}, vec{-1, s * 0.6, 0.2}, 0.12, 0.5, 0.4)
	}
	engines := box(x-0.8, 0, r, 3, 1.5, 0.7)
	b.solid(engines)
	b.walls(engines, skin{tile: 1.5, along: 0.06, steep: 0.15, gain: 0.8, top: 0.08, floor: 0.4})
	// The rotor head has many small corners at all angles: the steady part of a
	// helicopter's echo from any side.
	hub := vec{x - 0.8, 0, b.H/2 - 0.15}
	b.details(16, box(hub[0], 0, hub[2]-0.6, 1.1, 1.1, 0.7), 0.7, 0)
	b.propeller(hub, up, b.W/2, 4)
	b.propeller(vec{-0.48 * b.L, 0.3, 1.5}, right, 1.3, 4)
	b.details(8, box(-0.48*b.L, 0.2, 1.3, 0.4, 0.4, 0.4), 0.3, 0)
	for _, s := range [2]float64{-1, 1} { // fin
		b.face(vec{-0.46 * b.L, s * 0.05, 1.1}, right.times(s), ahead, up, 0.9, 1.6, 2, 0.03, 0.03, 0.8)
		b.tube(vec{x - 1.5, s * 1.1, -b.H/2 + 0.1}, vec{x + 1.8, s * 1.1, -b.H/2 + 0.1}, 0.05, 1, 0.01, 1, vec{}) // skids
	}
	b.details(36, box(x-0.2, 0, -r, 0.36*b.L, 2*r, 2*r), 0.25, 0)
	b.details(10, box(-0.2*b.L, 0, 0, 0.45*b.L, 0.5, 0.7), 0.12, 0)
}
