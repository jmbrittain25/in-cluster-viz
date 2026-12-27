package world

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

const gravity = 9.81

// Everything that moves follows a path that is worked out when it sets off: a
// smooth line over the ground with height, speed and attitude along it. Straight
// legs join over transition curves (the curvature grows linearly, as on
// railways), so that heading, bank and speed are continuous, and a mover needs
// only one evaluation a second.

// knot is one point of a path. Between two of them position and height are cubic
// (Hermite) and the rest is linear; speed squared is linear, which makes the
// acceleration constant.
type knot struct {
	lon, lat   float64
	s          float64 // metres from the start
	tlon, tlat float32 // degrees a metre along the path
	course     float32 // radians, without jumps
	bend       float32 // turn to the right in radians a metre
	z, slope   float32
	v2         float32
	off        float32 // heading minus course, as when going astern
	nose       float32 // pitch above the slope: angle of attack
	phase      phase
	dom        wire.Kind
}

type path []knot

// corner is a point where a path would turn if it could turn at once.
type corner struct {
	lon, lat float64
	r        float64 // least radius wanted; smaller where legs are short
	ramp     float64 // metres over which the curvature builds up
	v        float64 // speed on the leg that follows
	mark     int     // copied to the knots of that leg
}

type draft struct {
	path
	leg []int // of each knot: the mark of the corner before it
}

// dir is the course from a to b on the ellipsoid, clockwise from north.
func dir(lon1, lat1, lon2, lat2 float64) float64 {
	s, c := math.Sincos(geo.Bearing(lon1, lat1, lon2, lat2))
	sl := math.Sin(lat1 * geo.Deg)
	// A sphere stretches east and north alike; the ellipsoid does not.
	return math.Atan2(s, c*(1-geo.E2)/(1-geo.E2*sl*sl))
}

func wrap(a float64) float64 { return math.Remainder(a, 2*math.Pi) }

func apart(a, b *knot) float64 {
	e, _ := geo.Offset(a.lon, (a.lat+b.lat)/2, b.lon, b.lat)
	_, n := geo.Offset(a.lon, a.lat, b.lon, b.lat)
	return math.Hypot(e, n)
}

// trace joins corners into a smooth line with a knot at least every step metres.
func trace(cs []corner, step float64) draft {
	// Corners closer than a hand's breadth would have no direction.
	in := cs[:0:0]
	for i, c := range cs {
		if i > 0 {
			p := &in[len(in)-1]
			if e, n := geo.Offset(p.lon, p.lat, c.lon, c.lat); math.Hypot(e, n) < 0.3 {
				p.v, p.mark = c.v, c.mark
				continue
			}
		}
		in = append(in, c)
	}
	cs = hairpins(in)
	n := len(cs)
	var d draft
	add := func(leg int, lon, lat, s, course, bend float64) {
		d.path = append(d.path, knot{lon: lon, lat: lat, s: s, course: float32(course), bend: float32(bend)})
		d.leg = append(d.leg, leg)
	}
	if n == 1 {
		add(0, cs[0].lon, cs[0].lat, 0, 0, 0)
		return d
	}
	length := make([]float64, n)
	for i := range n - 1 {
		length[i] = legLength(cs[i], cs[i+1])
	}
	course := dir(cs[0].lon, cs[0].lat, cs[1].lon, cs[1].lat)
	add(0, cs[0].lon, cs[0].lat, 0, course, 0)
	for i := 1; i < n; i++ {
		c := cs[i]
		back := dir(c.lon, c.lat, cs[i-1].lon, cs[i-1].lat) + math.Pi
		back = course + wrap(back-course)
		turn := 0.0
		if i < n-1 {
			turn = wrap(dir(c.lon, c.lat, cs[i+1].lon, cs[i+1].lat) - back)
		}
		if i == n-1 || math.Abs(turn) < 1e-4 {
			d.straight(i-1, c.lon, c.lat, back, step)
			course = back
			continue
		}
		// Two turns share the leg between them.
		in, out := 0.48*length[i-1], 0.48*length[i]
		if i == 1 {
			in *= 1.95
		}
		if i == n-2 {
			out *= 1.95
		}
		room := min(in, out)
		b := newBend(math.Abs(turn), c.r, c.ramp)
		k := 1.0
		if b.tangent > room {
			k = room / b.tangent
		}
		sign := math.Copysign(1, turn)
		s, co := math.Sincos(back)
		place := func(x, y float64) (float64, float64) {
			x, y = (x-b.tangent)*k, y*k*sign
			return geo.Step(c.lon, c.lat, x*s+y*co, x*co-y*s)
		}
		lon, lat := place(0, 0)
		d.straight(i-1, lon, lat, back, step)
		s0 := d.path[len(d.path)-1].s
		for j := 1; j < len(b.s); j++ {
			lon, lat := place(b.x[j], b.y[j])
			leg := i - 1
			if j >= len(b.s)/2 {
				leg = i
			}
			add(leg, lon, lat, s0+b.s[j]*k, back+sign*b.a[j], sign*b.k[j]/k)
		}
		course = back + turn
	}
	for i := range d.path {
		d.path[i].tangents()
		d.leg[i] = cs[d.leg[i]].mark
	}
	return d
}

// hairpins widens turns of more than 150 degrees to a loop: a short leg across,
// so that the way back lies beside the way there.
func hairpins(in []corner) []corner {
	out := in[:0:0]
	for i, c := range in {
		out = append(out, c)
		if i == 0 || i == len(in)-1 {
			continue
		}
		p := out[len(out)-2]
		back := dir(c.lon, c.lat, p.lon, p.lat) + math.Pi
		turn := wrap(dir(c.lon, c.lat, in[i+1].lon, in[i+1].lat) - back)
		if math.Abs(turn) < 150*geo.Deg {
			continue
		}
		h := back + math.Copysign(math.Pi/2, turn)
		wide := min(2.3*c.r, 0.5*legLength(p, c), 0.5*legLength(c, in[i+1]))
		x := c
		x.lon, x.lat = geo.Step(c.lon, c.lat, wide*math.Sin(h), wide*math.Cos(h))
		out = append(out, x)
	}
	return out
}

func legLength(a, b corner) float64 {
	return geo.Distance(a.lon, a.lat, b.lon, b.lat)
}

func (k *knot) tangents() {
	e, n := geo.Offset(k.lon, k.lat, k.lon+1e-3, k.lat+1e-3)
	s, c := math.Sincos(float64(k.course))
	k.tlon, k.tlat = float32(s*1e-3/e), float32(c*1e-3/n)
}

// straight adds a great circle from the last knot to a place, which is reached
// on the given course.
func (d *draft) straight(leg int, lon, lat, course, step float64) {
	a := d.path[len(d.path)-1]
	to := knot{lon: lon, lat: lat, course: float32(course)}
	l := geo.Distance(a.lon, a.lat, lon, lat)
	n := max(1, int(math.Ceil(l/step)))
	last := a
	b0 := geo.Bearing(a.lon, a.lat, lon, lat)
	for i := 1; i <= n; i++ {
		k := to
		if i < n {
			k.lon, k.lat, _ = geo.GreatCircle(a.lon, a.lat, b0, l*float64(i)/float64(n))
			k.course = float32(course + wrap(dir(k.lon, k.lat, lon, lat)-course))
		}
		k.s = last.s + apart(&last, &k)
		if k.s-last.s < 1e-3 {
			continue
		}
		d.path, d.leg = append(d.path, k), append(d.leg, leg)
		last = k
	}
}

// bendShape is a turn in its own axes: it starts at 0,0 along x and turns to +y.
type bendShape struct {
	x, y, s, a, k []float64
	tangent       float64 // from the start to where the straight legs would meet
}

func newBend(turn, r, ramp float64) bendShape {
	r, ramp = max(r, 0.5), max(ramp, 0.2)
	peak, arc := 1/r, 0.0
	if turn > ramp/r {
		arc = (turn - ramp/r) * r
	} else {
		ramp = math.Sqrt(turn * r * ramp)
		peak = turn / ramp
	}
	total := 2*ramp + arc
	n := max(6, int(math.Ceil(turn/0.08))+4)
	n += n & 1
	b := bendShape{x: []float64{0}, y: []float64{0}, s: []float64{0}, a: []float64{0}, k: []float64{0}}
	angle := func(s float64) float64 {
		switch {
		case s < ramp:
			return peak * s * s / (2 * ramp)
		case s < ramp+arc:
			return peak*ramp/2 + peak*(s-ramp)
		}
		e := total - s
		return turn - peak*e*e/(2*ramp)
	}
	const sub = 4
	h := total / float64(n*sub)
	var x, y float64
	for i := 1; i <= n*sub; i++ {
		s, c := math.Sincos(angle((float64(i) - 0.5) * h))
		x, y = x+c*h, y+s*h
		if i%sub == 0 {
			s := float64(i) * h
			k := peak * min(1, s/ramp, (total-s)/ramp)
			b.x, b.y, b.s, b.a, b.k = append(b.x, x), append(b.y, y), append(b.s, s), append(b.a, angle(s)), append(b.k, max(0, k))
		}
	}
	b.tangent = x - y*math.Cos(turn)/math.Sin(turn)
	return b
}

func (p path) length() float64 { return p[len(p)-1].s }

// pace sets the speed from the limits in v2: it never brakes or accelerates
// harder than allowed. Ends are standing unless their own v2 says otherwise.
func (p path) pace(from, to, up, down float64) {
	p.pacePer(from, to, func(int) (float64, float64) { return up, down })
}

// pacePer is pace with limits for each stretch.
func (p path) pacePer(from, to float64, limit func(i int) (up, down float64)) {
	p[0].v2 = float32(min(float64(p[0].v2), from*from))
	n := len(p) - 1
	p[n].v2 = float32(min(float64(p[n].v2), to*to))
	for i := 1; i <= n; i++ {
		up, _ := limit(i - 1)
		p[i].v2 = float32(min(float64(p[i].v2), float64(p[i-1].v2)+2*up*(p[i].s-p[i-1].s)))
	}
	for i := n - 1; i >= 0; i-- {
		_, down := limit(i)
		p[i].v2 = float32(min(float64(p[i].v2), float64(p[i+1].v2)+2*down*(p[i+1].s-p[i].s)))
	}
}

// refine puts knots where a standing start or stop would otherwise be spread
// over a whole leg: speed can only change its trend at a knot.
func (p path) refine(at ...float64) path {
	for _, s := range at {
		if s <= 0.5 || s >= p.length()-0.5 {
			continue
		}
		i := p.find(s)
		if s-p[i].s < 0.5 || p[i+1].s-s < 0.5 {
			continue
		}
		k := p.between(i, s)
		p = append(p, knot{})
		copy(p[i+2:], p[i+1:])
		p[i+1] = k
	}
	return p
}

func (p path) find(s float64) int {
	lo, hi := 0, len(p)-1
	for hi-lo > 1 {
		if m := (lo + hi) / 2; p[m].s <= s {
			lo = m
		} else {
			hi = m
		}
	}
	return lo
}

// between makes a knot at s in the stretch after knot i.
func (p path) between(i int, s float64) knot {
	a, b := &p[i], &p[i+1]
	h := b.s - a.s
	u := (s - a.s) / h
	k := *a
	k.s = s
	h00, h10, h01, h11 := hermite(u)
	k.lon = h00*a.lon + h01*b.lon + h*(h10*float64(a.tlon)+h11*float64(b.tlon))
	k.lat = h00*a.lat + h01*b.lat + h*(h10*float64(a.tlat)+h11*float64(b.tlat))
	f := float32(u)
	k.course += (b.course - a.course) * f
	k.bend += (b.bend - a.bend) * f
	k.z += (b.z - a.z) * f
	k.v2 += (b.v2 - a.v2) * f
	k.off += (b.off - a.off) * f
	k.nose += (b.nose - a.nose) * f
	k.tangents()
	return k
}

func hermite(u float64) (h00, h10, h01, h11 float64) {
	u2, u3 := u*u, u*u*u
	return 2*u3 - 3*u2 + 1, u3 - 2*u2 + u, 3*u2 - 2*u3, u3 - u2
}

// duration is how long the path takes from s0 to s1.
func (p path) duration(s0, s1 float64) float64 {
	t := 0.0
	for i := p.find(s0); i+1 < len(p) && p[i].s < s1; i++ {
		a, b := &p[i], &p[i+1]
		h := b.s - a.s
		at := func(s float64) float64 {
			u := max(0, min(1, (s-a.s)/h))
			return math.Sqrt(max(0, float64(a.v2)+(float64(b.v2)-float64(a.v2))*u))
		}
		lo, hi := max(s0, a.s), min(s1, b.s)
		t += 2 * (hi - lo) / max(1e-3, at(lo)+at(hi))
	}
	return t
}

// put writes the state at s, in the stretch after knot i.
func (p path) put(i int, s float64, st *State) {
	a, b := &p[i], &p[i+1]
	h := b.s - a.s
	u := (s - a.s) / h
	h00, h10, h01, h11 := hermite(u)
	st.Lon = h00*a.lon + h01*b.lon + h*(h10*float64(a.tlon)+h11*float64(b.tlon))
	st.Lat = h00*a.lat + h01*b.lat + h*(h10*float64(a.tlat)+h11*float64(b.tlat))
	az, bz := float64(a.z), float64(b.z)
	sa, sb := float64(a.slope), float64(b.slope)
	st.Alt = h00*az + h01*bz + h*(h10*sa+h11*sb)
	slope := 0.0
	if az != bz || sa != 0 || sb != 0 {
		slope = 6*u*(1-u)*(bz-az)/h + (3*u*u-4*u+1)*sa + (3*u*u-2*u)*sb
	}
	course := float64(a.course) + (float64(b.course)-float64(a.course))*u
	v := math.Sqrt(max(0, float64(a.v2)+(float64(b.v2)-float64(a.v2))*u))
	sin, cos := math.Sincos(course)
	st.VE, st.VN, st.VU = v*sin, v*cos, v*slope
	off := float64(a.off) + (float64(b.off)-float64(a.off))*u
	st.Heading = course + off
	st.Pitch, st.Roll = 0, 0
	if slope != 0 {
		st.Pitch = math.Atan(slope)
		if off != 0 {
			st.Pitch = math.Atan(slope * math.Cos(off))
		}
	}
	st.Domain, st.Phase = a.dom, phaseNames[a.phase]
	if a.dom == wire.Air || a.nose != 0 || b.nose != 0 {
		st.Pitch += float64(a.nose) + (float64(b.nose)-float64(a.nose))*u
		if a.dom == wire.Air {
			// Coordinated turn: tan(bank) = v^2 / (g r).
			bend := float64(a.bend) + (float64(b.bend)-float64(a.bend))*u
			st.Roll = math.Atan(v * v * bend / gravity)
		}
	}
}

// grade sets the slopes of a path from its heights, without overshoot between
// knots (the harmonic mean of Fritsch and Carlson).
func (p path) grade() {
	n := len(p)
	sec := func(i int) float64 { return float64(p[i+1].z-p[i].z) / (p[i+1].s - p[i].s) }
	for i := range p {
		switch {
		case n < 2:
		case i == 0:
			p[i].slope = float32(sec(0))
		case i == n-1:
			p[i].slope = float32(sec(n - 2))
		default:
			a, b := sec(i-1), sec(i)
			p[i].slope = 0
			if a*b > 0 {
				p[i].slope = float32(2 * a * b / (a + b))
			}
		}
	}
}

// soften rounds off a quantity given at the knots over two steps of d metres
// either side.
func (p path) soften(z []float64, d float64) []float64 {
	n := len(p)
	out := make([]float64, n)
	at := [4]int{} // the stretches move along with the knots
	for i := range p {
		sum := 3 * z[i]
		for k, w := range [4][2]float64{{-2, 1}, {-1, 2}, {1, 2}, {2, 1}} {
			s := max(0, min(p[n-1].s, p[i].s+w[0]*d))
			for at[k]+2 < n && p[at[k]+1].s < s {
				at[k]++
			}
			j := at[k]
			sum += w[1] * (z[j] + (z[j+1]-z[j])*(s-p[j].s)/(p[j+1].s-p[j].s))
		}
		out[i] = sum / 9
	}
	return out
}
