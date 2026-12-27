package signature

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
)

// shape is one arrangement of a class, at nominal size.
type shape struct {
	parts  []part
	blocks []block
	lo, hi vec // the box around it
	// shade has, for each of the directions of the table below and then for each
	// part, how much of the part's field gets past the rest of the body: 0 to 255.
	shade []uint8
}

// block is a solid part of the body, which hides what is behind it.
type block struct{ lo, hi vec }

// The directions for which the shadows are worked out.
const (
	azSteps = 48 // every 7.5 degrees
	elSteps = 11 // -30 to 90, every 12 degrees
	elLow   = -30.0
	elStep  = 12.0
)

func newShape(c *class.Class, layout int) *shape {
	b := &builder{
		L: c.Length, W: c.Width, H: c.Height,
		rng: rand.New(rand.NewPCG(hash(c.ID), uint64(layout))),
	}
	b.fit = fits[c.ID]
	builders[c.ID](b)
	b.surface()
	s := &shape{parts: b.parts, blocks: b.blocks}
	half := vec{c.Length / 2, c.Width / 2, 0}
	s.lo, s.hi = half.times(-1), half
	s.hi[2] = c.Height
	if b.airborne {
		s.lo[2], s.hi[2] = -c.Height/2, c.Height/2
	}
	// Fins stand higher over the body than half the height, and some fittings
	// stick out: the box must hold every part, as profiles are laid out by it.
	for _, q := range s.parts {
		r := 0.0
		switch q.kind {
		case cavity:
			q.p = q.p.plus(-q.lc, q.n)
		case cylinder:
			r = q.lb
		case ellipsoid:
			r = max(q.lb, q.lc) // the long way lies within the length
		}
		for i, x := range q.p {
			s.lo[i], s.hi[i] = min(s.lo[i], x-r), max(s.hi[i], x+r)
		}
	}
	s.castShadows()
	return s
}

// castShadows fills the table of what each part shows to each direction.
func (s *shape) castShadows() {
	s.shade = make([]uint8, azSteps*elSteps*len(s.parts))
	var rows sync.WaitGroup
	for e := range elSteps {
		rows.Go(func() {
			for a := range azSteps {
				// Two rays about the direction of this entry soften the edge.
				var rays [2]vec
				for i, d := range [2][2]float64{{-2, -3}, {2, 3}} {
					x, y, z := Look{Az: float64(a)*360/azSteps + d[0], El: elLow + float64(e)*elStep + d[1]}.Unit()
					rays[i] = vec{x, y, z}
				}
				row := s.shade[(e*azSteps+a)*len(s.parts):][:len(s.parts)]
				for i := range s.parts {
					open := 0
					for _, u := range rays {
						if s.parts[i].faces(u) && s.clear(&s.parts[i], u) {
							open++
						}
					}
					row[i] = uint8(open * 255 / 2)
				}
			}
		})
	}
	rows.Wait()
}

// faces is false for what a part cannot show by its own shape, to save the rays.
func (q *part) faces(u vec) bool {
	switch q.kind {
	case plate, cavity:
		return u.dot(q.n) > -0.15 // a little behind, as the table is coarse
	case dihedral:
		return u.dot(q.n) > -0.15 && u.dot(q.b) > -0.15
	case trihedral:
		return u.dot(q.n) > -0.15 && u.dot(q.a) > -0.15 && u.dot(q.b) > -0.15
	case detail:
		return u.dot(q.n) > -0.3
	}
	return true
}

// clear tells whether a ray from a part towards u leaves the body.
func (s *shape) clear(q *part, u vec) bool {
	from := q.p
	switch q.kind {
	case dihedral:
		from = from.plus(q.lb/2, q.b).plus(0.05, q.n) // half way up the wall
	case cylinder:
		side := u.plus(-u.dot(q.a), q.a)
		if d := side.dot(side); d > 1e-9 {
			from = from.plus((q.lb+0.02)/math.Sqrt(d), side)
		}
	default:
		from = from.plus(0.02, q.n)
	}
	for i := range s.blocks {
		if s.blocks[i].hides(from, u) {
			return false
		}
	}
	return true
}

func (b *block) hides(p, u vec) bool {
	in, out := 0.0, 1e9
	for i := range 3 {
		d := u[i]
		if d < 1e-9 && d > -1e-9 {
			d = 1e-9
		}
		t, v := (b.lo[i]-p[i])/d, (b.hi[i]-p[i])/d
		if t > v {
			t, v = v, t
		}
		if t > in {
			in = t
		}
		if v < out {
			out = v
		}
		if out-in <= 0.05 { // a graze along a face hides nothing
			return false
		}
	}
	return true
}

// view is the shadow table between its directions for one look.
type view struct {
	rows   [4][]uint8
	weight [4]float64
}

func (s *shape) view(az, el float64) view {
	a := math.Mod(az, 360) * azSteps / 360
	if a < 0 {
		a += azSteps
	}
	e := max(0, min(elSteps-1, (el-elLow)/elStep))
	a0, e0 := math.Floor(a), min(math.Floor(e), elSteps-2)
	fa, fe := a-a0, e-e0
	n := len(s.parts)
	row := func(i, j int) []uint8 { return s.shade[(j*azSteps+i%azSteps)*n:][:n] }
	i, j := int(a0), int(e0)
	return view{
		[4][]uint8{row(i, j), row(i+1, j), row(i, j+1), row(i+1, j+1)},
		[4]float64{(1 - fa) * (1 - fe) / 255, fa * (1 - fe) / 255, (1 - fa) * fe / 255, fa * fe / 255},
	}
}

// of is the share of a part's field that gets out, 0 to 1.
func (v *view) of(i int) float64 {
	return float64(v.rows[0][i])*v.weight[0] + float64(v.rows[1][i])*v.weight[1] +
		float64(v.rows[2][i])*v.weight[2] + float64(v.rows[3][i])*v.weight[3]
}
