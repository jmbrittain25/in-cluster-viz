package signature

import (
	"math"
	"math/rand/v2"
)

// builder puts a shape together from parts.
type builder struct {
	L, W, H  float64
	rng      *rand.Rand
	parts    []part
	blocks   []block
	airborne bool // the reference point is the middle of the body
	// fit is a factor on the power of details and corners. What a class has of
	// them and how large they are is not known from its shape, so this one number
	// is set to bring the median RCS to what open sources give for the class.
	fit float64
}

var (
	ahead = vec{1, 0, 0}
	right = vec{0, 1, 0}
	up    = vec{0, 0, 1}
)

func (b *builder) add(q part) {
	if q.gain == 0 {
		q.gain = 1
	}
	b.parts = append(b.parts, q)
}

func (b *builder) between(lo, hi float64) float64 { return lo + (hi-lo)*b.rng.Float64() }

// within is a random place in a box.
func (b *builder) within(k block) vec {
	return vec{b.between(k.lo[0], k.hi[0]), b.between(k.lo[1], k.hi[1]), b.between(k.lo[2], k.hi[2])}
}

// box is the box around a middle at the height of its foot.
func box(x, y, z, l, w, h float64) block {
	return block{vec{x - l/2, y - w/2, z}, vec{x + l/2, y + w/2, z + h}}
}

// solid makes a block hide what is behind it.
func (b *builder) solid(k block) { b.blocks = append(b.blocks, k) }

// skin says how the walls of a block reflect.
type skin struct {
	tile   float64 // largest side of a plate, m
	along  float64 // rms slope along the horizontal, radians
	steep  float64 // the same up the wall
	gain   float64
	top    float64 // rms slope of the top both ways; 0 is no top
	corner surface // what the walls stand on
	floor  float64 // width of what they stand on, m
}

// walls covers the sides of a block with plates, and with the corners that they
// make with what they stand on.
func (b *builder) walls(k block, s skin) {
	mid := k.lo.add(k.hi).times(0.5)
	size := k.hi.plus(-1, k.lo)
	for i, n := range [4]vec{ahead, ahead.times(-1), right, right.times(-1)} {
		axis, long, deep := right, size[1], size[0]
		if i >= 2 {
			axis, long, deep = ahead, size[0], size[1]
		}
		at := mid.plus(deep/2, n)
		b.face(at, n, axis, up, long, size[2], s.tile, s.along, s.steep, s.gain)
		if s.floor > 0 {
			at[2] = k.lo[2]
			if s.corner != none {
				at[2] = 0
			}
			m := max(1, int(math.Ceil(long/(2*s.tile))))
			for j := range m {
				d := long * ((float64(j)+0.5)/float64(m) - 0.5)
				b.add(part{kind: dihedral, on: s.corner, p: at.plus(d, axis), n: n, a: axis, b: up,
					la: long / float64(m), lb: size[2], lc: s.floor, sa: s.along, sb: 1.5 * s.steep, gain: s.gain, cross: 0.01})
			}
		}
	}
	if s.top > 0 {
		at := mid
		at[2] = k.hi[2]
		b.face(at, up, ahead, right, size[0], size[1], s.tile, s.top, s.top, s.gain)
	}
}

// face is a plate cut in tiles, each with a phase of its own, as its dents and
// frames make the parts of a large wall lose step with each other.
func (b *builder) face(at, n, a, c vec, la, lc, tile, sa, sc, gain float64) {
	i, j := max(1, int(math.Ceil(la/tile))), max(1, int(math.Ceil(lc/tile)))
	for x := range i {
		for y := range j {
			p := at.plus(la*((float64(x)+0.5)/float64(i)-0.5), a).plus(lc*((float64(y)+0.5)/float64(j)-0.5), c)
			b.add(part{kind: plate, p: p, n: n, a: a, b: c, la: la / float64(i), lb: lc / float64(j),
				sa: sa, sb: sc, gain: gain, cross: 0.003})
		}
	}
}

// details scatters many small things over a block: brackets, rails, steps,
// mirrors, lamps, pipes. Their RCS has an exponential spread about mean and each
// is seen from about half of all directions: outwards from the middle and up.
func (b *builder) details(n int, k block, mean, grow float64) {
	mid := k.lo.add(k.hi).times(0.5)
	size := k.hi.plus(-1, k.lo)
	for range n {
		p := b.within(k)
		out := vec{(p[0] - mid[0]) / (size[0] + 0.1), (p[1] - mid[1]) / (size[1] + 0.1), 0}
		turn := b.between(0, 2*math.Pi)
		out = out.add(vec{0.35 * math.Cos(turn), 0.35 * math.Sin(turn), b.between(0.1, 0.6)}).unit()
		b.add(part{kind: detail, p: p, n: out, gain: b.fit * mean * b.rng.ExpFloat64(), cross: 0.15, grow: grow})
	}
}

// surface brings details and corners that ended up inside a solid block, where
// nothing could see them, to the nearest of its walls or its top.
func (b *builder) surface() {
	for i := range b.parts {
		q := &b.parts[i]
		if q.kind != detail && q.kind != trihedral {
			continue
		}
		for range 4 { // blocks may overlap
			n, d := vec{}, 0.0
			for _, k := range b.blocks {
				if d == 0 {
					n, d = k.wayOut(q.p)
				}
			}
			if d == 0 {
				break
			}
			q.p = q.p.plus(d+0.02, n)
			if q.kind == detail {
				q.n = n.plus(0.6, q.n).unit()
			} else if n[2] == 0 { // open to the outside
				turn := math.Atan2(n[1], n[0]) + b.between(-0.5, 0.5) - math.Pi/4
				s, c := math.Sincos(turn)
				q.n, q.a = vec{c, s, 0}, vec{-s, c, 0}
			}
		}
	}
}

// wayOut is the direction and distance to the nearest side or the top from a
// place inside a block, or zero from outside.
func (k *block) wayOut(p vec) (n vec, d float64) {
	d = math.Inf(1)
	for i := range 3 {
		if p[i] <= k.lo[i] || p[i] >= k.hi[i] {
			return vec{}, 0
		}
		if x := k.hi[i] - p[i]; x < d {
			n, d = vec{}, x
			n[i] = 1
		}
		if x := p[i] - k.lo[i]; x < d && i < 2 {
			n, d = vec{}, x
			n[i] = -1
		}
	}
	return n, d
}

// corners are three-sided corners that open upwards, turned at random, as deck
// fittings, frames and brackets make them. side is their mean size in metres.
func (b *builder) corners(n int, k block, side float64) {
	side *= math.Sqrt(math.Sqrt(b.fit)) // RCS grows as the fourth power
	for range n {
		b.corner(b.within(k), b.between(0, 2*math.Pi), side*b.between(0.6, 1.4))
	}
}

// corner opens towards turn, radians from the nose to the right.
func (b *builder) corner(p vec, turn, side float64) {
	s, c := math.Sincos(turn - math.Pi/4)
	b.add(part{kind: trihedral, p: p, n: vec{c, s, 0}, a: vec{-s, c, 0}, b: up, la: side, sa: 0.009, gain: 0.5, cross: 0.06})
}

// hollow is an opening such as an inlet or a cargo hold. Of the power that goes
// in, the share back comes out again over a wide angle, from several depths.
func (b *builder) hollow(p, n vec, area, depth, back float64) {
	const paths = 5
	n = n.unit()
	for i := range paths {
		// A lobe of cos³ over a hemisphere has 4 times the mean of a sphere's
		// share: σ = 4 area · back · cos³, with one cos for the opening.
		d := depth * (float64(i) + b.rng.Float64()) / paths
		b.add(part{kind: cavity, p: p, n: n, lc: d, gain: 4 * area * back / paths, cross: 0.2})
	}
}

// tube is a cylinder between two points, cut in pieces. bent is its rms slope.
func (b *builder) tube(from, to vec, r float64, pieces int, bent, gain float64, face vec) {
	b.cone(from, to, r, r, pieces, bent, gain, face)
}

// cone is a tube that goes from radius r0 to r1.
func (b *builder) cone(from, to vec, r0, r1 float64, pieces int, bent, gain float64, face vec) {
	d := to.plus(-1, from)
	l := math.Sqrt(d.dot(d))
	a := d.times(1 / l)
	for i := range pieces {
		f := (float64(i) + 0.5) / float64(pieces)
		b.add(part{kind: cylinder, p: from.plus(f*l, a), a: a, n: face, la: l / float64(pieces), lb: r0 + (r1-r0)*f,
			sa: bent, off: math.Sin(math.Atan2(r0-r1, l)), gain: gain, cross: 0.003})
	}
}

// rim is a thin straight edge between two points.
func (b *builder) rim(from, to vec, pieces int, bent, gain float64, face vec) {
	d := to.plus(-1, from)
	l := math.Sqrt(d.dot(d))
	a := d.times(1 / l)
	for i := range pieces {
		b.add(part{kind: edge, p: from.plus((float64(i)+0.5)/float64(pieces)*l, a), a: a, n: face,
			la: l / float64(pieces), sa: bent, gain: gain})
	}
}

// wheels are discs with rims and hubs on both sides, half hidden in their wells.
func (b *builder) wheels(r float64, axles ...float64) {
	for _, x := range axles {
		for _, side := range [2]float64{-1, 1} {
			n := right.times(side)
			b.hollow(vec{x, side * b.W / 2, r}, n.add(up.times(0.2)), math.Pi*r*r, 0.3, 0.08)
			b.add(part{kind: plate, p: vec{x, side * b.W / 2, r}, n: n, a: ahead, b: up, la: r, lb: r, sa: 0.08, sb: 0.08, gain: 0.5, cross: 0.02})
		}
	}
}
