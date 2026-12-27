package signature

import (
	"math"
	"math/cmplx"
)

type vec [3]float64

func (a vec) dot(b vec) float64         { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a vec) add(b vec) vec             { return vec{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a vec) times(s float64) vec       { return vec{a[0] * s, a[1] * s, a[2] * s} }
func (a vec) plus(s float64, b vec) vec { return vec{a[0] + s*b[0], a[1] + s*b[1], a[2] + s*b[2]} }
func (a vec) unit() vec                 { return a.times(1 / math.Sqrt(a.dot(a))) }
func (a vec) cross(b vec) vec {
	return vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

type kind uint8

const (
	plate kind = iota
	dihedral
	trihedral
	cylinder
	ellipsoid
	edge
	cavity
	detail
)

// The surface that a part makes a corner with, if any.
type surface uint8

const (
	none surface = iota
	land
	sea
)

// part is one scattering centre with its pattern. What the fields mean depends
// on the kind; lengths are in metres and directions are unit vectors.
type part struct {
	kind kind
	on   surface // for a dihedral whose lower face is the ground or the sea
	flat bool    // the phase is that of its place, not random: an ideal shape
	p    vec     // place
	n    vec     // outward normal; the wall's for a dihedral
	a, b vec     // axes in the surface: a along an edge or cylinder
	la   float64 // size along a
	lb   float64 // size along b; radius of a cylinder; height of a dihedral's wall
	lc   float64 // width of a dihedral's floor; depth of an echo in a cavity
	sa   float64 // rms slope along a, radians: how bent or dented the surface is
	sb   float64 // the same along b
	off  float64 // sine of the half-angle of a cone, for a cylinder that tapers
	// gain is the share of power reflected; for a cavity and a detail the RCS in
	// m² at its best angle (at 10 GHz).
	gain  float64
	cross float64 // cross-polarised power as a share of gain
	grow  float64 // power of frequency by which a detail's RCS grows
}

// lobe is the pattern of one side of a surface, as power, against t, the sine of
// the angle off its best direction. An ideal side of length l has sinc²(k l t).
// Real sheet metal is bent and dented, with a spread of slopes s: the same power
// then goes into a wider and lower lobe. With s0 = λ/(√(8π) l) a Gaussian of
// width s0 has the peak and the area of the sinc², so that widths add as
// squares and a plate much rougher than its lobe has the geometric-optics value
// A/(2 sa sb) for any frequency (Barrick 1968). The second term is what remains
// far off: the mean of the sidelobes, which is the echo of the two ends.
func lobe(t, l, s, lambda float64) (power, sign float64) {
	if s == 0 {
		x := 2 * math.Pi / lambda * l * t
		if math.Abs(x) < 1e-6 {
			return 1, 1
		}
		y := math.Sin(x) / x
		return y * y, y
	}
	s0 := lambda / (5.0132565 * l)
	v := s0*s0 + s*s
	far := t*t + 2*v
	power = s0 * s0 * t * t / (math.Pi * far * far)
	if q := t * t / (2 * v); q < 14 {
		power += s0 / math.Sqrt(v) * math.Exp(-q)
	}
	return power, 1
}

// scene is what all parts share in one look.
type scene struct {
	u         vec
	lambda    float64
	h, v      vec // unit vectors of the electric field, horizontal and vertical
	pol       byte
	landR     float64 // power reflected by ground and sea at this angle
	seaR      float64
	ghz10     float64 // frequency / 10 GHz
	seedShift uint64
}

func newScene(l Look) scene {
	x, y, z := l.Unit()
	s := scene{u: vec{x, y, z}, lambda: c0 / l.Frequency, ghz10: l.Frequency / 10e9, pol: 'H'}
	if math.Abs(z) > 0.9999 {
		s.h = vec{0, 1, 0}
	} else {
		s.h = vec{-y, x, 0}.unit()
	}
	s.v = s.u.cross(s.h)
	switch l.Pol {
	case "VV":
		s.pol = 'V'
	case "HV", "VH":
		s.pol = 'X'
		s.seedShift = 0x5bd1e995 // the cross-polarised echo has its own phases
	}
	if z > 0 {
		// Dry asphalt or hard soil (Ulaby and Long 2014: relative permittivity
		// near 5) with 2 mm rms height, and sea water at X band.
		rough := 4 * math.Pi * 0.002 * z / s.lambda
		s.landR = s.fresnel(z, 5-0.2i) * math.Exp(-rough*rough)
		s.seaR = s.fresnel(z, 53-38i)
	}
	return s
}

func (s *scene) fresnel(sin float64, eps complex128) float64 {
	root := cmplx.Sqrt(eps - complex(1-sin*sin, 0))
	c := complex(sin, 0)
	h, v := (c-root)/(c+root), (eps*c-root)/(eps*c+root)
	switch s.pol {
	case 'V':
		return real(v)*real(v) + imag(v)*imag(v)
	case 'X':
		return cmplx.Abs(h) * cmplx.Abs(v)
	}
	return real(h)*real(h) + imag(h)*imag(h)
}

// thin is the strength of a thin edge along a: full for a field along the edge
// and little for one across it (Knott et al., on leading and trailing edges).
func (s *scene) thin(a vec) float64 {
	const across = 0.35 // of the field along the edge
	h, v := a.dot(s.h), a.dot(s.v)
	n := h*h + v*v
	if n < 1e-9 {
		return 0
	}
	h, v = h*h/n, v*v/n
	var e float64
	switch s.pol {
	case 'H':
		e = h + across*v
	case 'V':
		e = v + across*h
	default:
		e = (1 - across) * math.Sqrt(h*v)
	}
	return e * e
}

// echo is the RCS of a part in m², the sign of its field and where the echo
// comes from.
func (q *part) echo(s *scene) (sigma, sign float64, at vec) {
	u, k := s.u, 0.0
	at, sign = q.p, 1
	co := q.gain
	if s.pol == 'X' {
		co *= q.cross
	}
	switch q.kind {
	case plate:
		// 4πA²cos²θ/λ² with the pattern of both sides.
		c := u.dot(q.n)
		if c <= 0 {
			return 0, 1, at
		}
		pa, ga := lobe(u.dot(q.a), q.la, q.sa, s.lambda)
		pb, gb := lobe(u.dot(q.b), q.lb, q.sb, s.lambda)
		k = q.la * q.lb * c / s.lambda
		sigma, sign = 4*math.Pi*k*k*pa*pb*co, ga*gb
	case dihedral:
		// The opening that sends rays back is twice the smaller of what the two
		// faces show, times the length: 8πa²b²/λ² at best for equal faces.
		wall, floor := q.lb*u.dot(q.n), q.lc*u.dot(q.b)
		w := 2 * min(wall, floor)
		if w <= 0 {
			return 0, 1, at
		}
		switch q.on {
		case land:
			co *= s.landR
		case sea:
			co *= s.seaR
		}
		pa, ga := lobe(u.dot(q.a), q.la, q.sa, s.lambda)
		k = q.la * w / s.lambda
		sigma, sign = 4*math.Pi*k*k*pa*co, ga
		if q.sb > 0 { // faces that are bent or not quite square
			s0 := s.lambda / (5.0132565 * w)
			sigma *= s0 / math.Sqrt(s0*s0+q.sb*q.sb)
		}
		// A corner whose edge is at an angle γ to the field turns it: cos²2γ
		// stays and sin²2γ is cross-polarised.
		h, v := q.a.dot(s.h), q.a.dot(s.v)
		if n := h*h + v*v; n > 1e-9 {
			turn := (h*h - v*v) / n
			if s.pol == 'X' {
				sigma *= (1 - turn*turn) / max(q.cross, 1e-9)
				sigma += 4 * math.Pi * k * k * pa * co * 0.1
			} else {
				sigma *= turn * turn
			}
		}
	case trihedral:
		// Triangular faces of side la: Siegel et al. 1955, in Knott ch. 6;
		// 4πl⁴/(3λ²) at best.
		x, y, z := u.dot(q.n), u.dot(q.a), u.dot(q.b)
		if x <= 0 || y <= 0 || z <= 0 {
			return 0, 1, at
		}
		sum, big := x+y+z, max(x, y, z)
		area := sum - 2/sum
		if sum-big < big {
			area = 4 * (x * y * z / big) / sum
		}
		k = q.la * q.la * area / s.lambda
		// Faces that are out of square by sa lose 3 dB when that makes a sixth
		// of a wavelength over the side (Knott ch. 6: 1° for a side of 10 λ), so
		// that the RCS of large welded corners hardly grows with frequency.
		out := q.la * q.sa / (0.17 * s.lambda)
		sigma = 4 * math.Pi * k * k * co / (1 + out*out)
	case cylinder:
		// 2πrL²/λ, from the line of the surface that faces the radar.
		t := u.dot(q.a)
		side := u.plus(-t, q.a)
		c := math.Sqrt(side.dot(side))
		if c < 1e-6 {
			return 0, 1, at
		}
		side = side.times(1 / c)
		if q.n != (vec{}) {
			// Only part of the round is there, as on a leading edge.
			co *= ramp(side.dot(q.n), 0.1, 0.5)
			if co == 0 {
				return 0, 1, at
			}
		}
		pa, ga := lobe(t-q.off, q.la, q.sa, s.lambda)
		sigma, sign = 2*math.Pi*q.lb*q.la*q.la*c/s.lambda*pa*co, ga
		at = q.p.plus(q.lb, side)
	case ellipsoid:
		// πa²b²c²/(Σ a²u²)², from the point whose normal faces the radar.
		x, y, z := q.la*u[0], q.lb*u[1], q.lc*u[2]
		d := x*x + y*y + z*z
		r := 1 / math.Sqrt(d)
		at = q.p.add(vec{q.la * x * r, q.lb * y * r, q.lc * z * r})
		g := q.la * q.lb * q.lc / d
		if q.n != (vec{}) {
			co *= ramp(u.dot(q.n), 0, 0.2)
		}
		sigma = math.Pi * g * g * co
	case edge:
		// L²/π for a straight edge across the line of sight (Knott ch. 5).
		if q.n != (vec{}) {
			co = q.gain * ramp(u.dot(q.n), -0.1, 0.2)
		} else {
			co = q.gain
		}
		pa, ga := lobe(u.dot(q.a), q.la, q.sa, s.lambda)
		sigma, sign = q.la*q.la/math.Pi*pa*co*s.thin(q.a), ga
	case cavity:
		if c := u.dot(q.n); c > 0 {
			sigma = co * c * c * c
			at = q.p.plus(-q.lc, q.n) // the way inside delays the echo
		}
	case detail:
		sigma = co * ramp(u.dot(q.n), -0.15, 0.25)
		switch q.grow {
		case 1:
			sigma *= s.ghz10
		case 2:
			sigma *= s.ghz10 * s.ghz10
		}
	}
	return sigma, sign, at
}

// ramp goes smoothly from 0 at lo to 1 at hi.
func ramp(x, lo, hi float64) float64 {
	x = (x - lo) / (hi - lo)
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	return x * x * (3 - 2*x)
}
