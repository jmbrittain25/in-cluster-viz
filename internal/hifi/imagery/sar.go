package imagery

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/signature"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// A radar image is made in the radar's own directions: rows run along the
// flight path and columns away from the radar, as distance on level ground. It
// is built in the way the radar would see it: every patch of surface that the
// beam reaches adds its power at its own distance from the radar, so what is
// high lies closer and falls over what stands before it. Speckle comes from
// adding up random fields within a resolution cell, and vehicles, ships and
// aircraft from their scattering centres.

const (
	sarFrequency = 9.65e9 // Hz
	waveLength   = 299792458 / sarFrequency
	sarLooks     = 3
	// sarScale turns the square root of backscatter per area into numbers.
	sarScale = 250
	noiseDB  = -21 // the receiver's own noise, as backscatter per area
	sarFine  = 1
)

// echo is the backscatter of a surface per square metre of ground, in dB, at
// about 35 degrees incidence in X band with HH polarisation, and how uneven it
// is over large, middle and small distances, in dB. After the statistics in
// Ulaby and Dobson, "Handbook of Radar Scattering Statistics for Terrain".
type echo struct{ db, large, middle, grain float32 }

var echoes = [materials]echo{
	foam: {-22, 0.5, 1, 1}, grass: {-12, 0.8, 0.8, 0.8}, soil: {-13.5, 1, 0.7, 0.6}, crop: {-10.5, 0.8, 0.6, 0.8}, scrub: {-10.5, 1.2, 1.4, 1.6},
	tree: {-6.5, 0.6, 0.6, 2.5}, asphalt: {-19.5, 0.8, 0.5, 0.4}, concrete: {-18, 0.7, 0.6, 0.5}, gravel: {-13, 1, 1, 1.2}, rock: {-4, 1, 1.5, 4},
	roof: {-13, 1.2, 1.5, 3}, metal: {-14, 1, 1, 2.5}, target: {-15, 0, 0, 0},
}

// seaEcho is the backscatter of open water in dB: HH in X band lies about 3 dB
// under VV, grows with the wind by about 1.7 powers and falls with incidence.
func seaEcho(wind, incidence float64) float64 {
	return max(-30, -13+17*math.Log10(max(wind, 0.5)/10)-0.4*(incidence-30))
}

// point is one bright point: its place in pixels, field and height.
type point struct {
	x, y   float64 // in the image, with displacement and layover
	re, im float32
	gx, gy float64 // on the ground, to see whether something hides it
	z      float32
	free   bool // not checked for that
}

func fromDB(v float64) float64 { return math.Pow(10, v/10) }

// impulse is the radar's response to a point along one direction: the transform
// of a Taylor window (35 dB, nbar 5), at steps of 1/fineStep pixel.
type impulse struct {
	half int
	v    []float32
}

const fineStep = 16

func newImpulse(resolution, spacing float64, half int) *impulse {
	// Taylor weights after Carrara, Goodman and Majewski, "Spotlight Synthetic
	// Aperture Radar", appendix D.
	const nbar, sll = 5, 35.0
	a := math.Acosh(math.Pow(10, sll/20)) / math.Pi
	s2 := nbar * nbar / (a*a + (nbar-0.5)*(nbar-0.5))
	var f [nbar]float64
	for m := 1; m < nbar; m++ {
		num, den := 1.0, 1.0
		for i := 1; i < nbar; i++ {
			num *= 1 - float64(m*m)/(s2*(a*a+(float64(i)-0.5)*(float64(i)-0.5)))
			if i != m {
				den *= 1 - float64(m*m)/float64(i*i)
			}
		}
		f[m] = num / (2 * den)
		if m%2 == 0 {
			f[m] = -f[m]
		}
	}
	// Width at half power is 1.19 over the bandwidth for this window.
	band := 1.19 / resolution * spacing // cycles a pixel
	sinc := func(x float64) float64 {
		if math.Abs(x) < 1e-9 {
			return 1
		}
		return math.Sin(math.Pi*x) / (math.Pi * x)
	}
	p := &impulse{half: half, v: make([]float32, 2*half*fineStep+1)}
	sum := 0.0
	for i := range p.v {
		x := band * float64(i-half*fineStep) / fineStep
		// Each cosine of the window makes a pair of shifted sincs.
		h := sinc(x)
		for m := 1; m < nbar; m++ {
			h += f[m] * (sinc(x+float64(m)) + sinc(x-float64(m)))
		}
		p.v[i] = float32(h)
		if i%fineStep == 0 {
			sum += h * h
		}
	}
	// So that white noise keeps its power.
	k := float32(1 / math.Sqrt(sum))
	for i := range p.v {
		p.v[i] *= k
	}
	return p
}

// at is the response x pixels from the point.
func (p *impulse) at(x float64) float32 {
	i := int(math.Round((x + float64(p.half)) * fineStep))
	if i < 0 || i >= len(p.v) {
		return 0
	}
	return p.v[i]
}

// drawSAR makes the detected image: the square root of power, 16 bits.
func (s *scene) drawSAR() []uint16 {
	l := newLayout(s.site, &s.frame)
	pts := s.fittings(l)
	pts = append(pts, s.targets(l)...)
	power := make([]float32, s.n*s.n)
	waves := s.waves()
	var c canvas
	const strip = 512
	seen := pts[:0]
	for x0 := 0; x0 < s.n; x0 += strip {
		seen = append(seen, s.strip(power, &c, l, pts, waves, x0, min(strip, s.n-x0))...)
	}
	return s.focus(power, seen)
}

// strip adds the power of the surfaces of some columns, and returns the points
// among pts in them that the beam reaches.
func (s *scene) strip(power []float32, c *canvas, l *layout, pts []point, waves texture, x0, w int) (seen []point) {
	most := 0.0
	var todo []*part
	for i := range l.parts {
		p := &l.parts[i]
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, v := range p.poly {
			x, _ := s.pixel(v[0], v[1])
			lo, hi = min(lo, x), max(hi, x)
		}
		if hi > float64(x0)-1 && lo < float64(x0+w)+1 {
			todo = append(todo, p)
			most = max(most, p.top())
		}
	}
	tan := math.Tan(s.look.elevation)
	rim := int(most*max(tan, 1/tan)/s.gsd) + 3
	c.reset(&s.frame, x0, -rim, w, s.n+2*rim, sarFine)
	s.base(c, l)
	for _, p := range todo {
		c.draw(p)
	}
	sh := shared()
	var lin [materials]echo
	for i := range lin {
		lin[i] = echoes[i]
	}
	lin[water] = echo{float32(seaEcho(math.Hypot(s.weather.WindE, s.weather.WindN), 90-s.look.elevation/geo.Deg)), 0.8, 0.3, 0}
	lay := float32(tan / s.gsd)
	drop := float32(tan * s.gsd)
	horizon := make([]float32, c.h)
	mine := map[int][]point{}
	for _, p := range pts {
		if x := int(math.Floor(p.gx)); x >= x0 && x < x0+w {
			mine[x-x0] = append(mine[x-x0], p)
		}
	}
	wall := float32(fromDB(-9))
	for x := range w {
		edge := float32(-1)
		before := float32(0)
		var large, mid float32
		e0, n0 := c.te[0]+c.te[1]*float64(x), c.tn[0]+c.tn[1]*float64(x)
		put := func(row float32, v float32) {
			r := row - float32(rim)
			i := int(math.Floor(float64(r)))
			f := r - float32(i)
			if i >= 0 && i < s.n {
				power[i*s.n+x0+x] += v * (1 - f)
			}
			if i+1 >= 0 && i+1 < s.n {
				power[(i+1)*s.n+x0+x] += v * f
			}
		}
		for y := range c.h {
			i := y*c.w + x
			z := c.z[i]
			edge -= drop
			horizon[y] = edge
			if z < edge-0.05 {
				before = z
				continue
			}
			e, n := e0+c.te[2]*float64(y), n0+c.tn[2]*float64(y)
			if y%8 == 0 || large == 0 {
				large, mid = sh.fractal.at(e/4, n/4), sh.fractal.at(n/0.6, e/0.6)
			}
			m := c.mat[i]
			k := &lin[m]
			db := k.db + k.large*large + k.middle*mid
			if m == water {
				db += 1.6 * waves[(int(n*2+1e6)&texMask)*texSide+int(e*2+1e6)&texMask]
			} else {
				db += k.grain * sh.grain[(int(n*4+1e6)&texMask)*texSide+int(e*4+1e6)&texMask]
			}
			v := float32(math.Exp(float64(db) * (math.Ln10 / 10)))
			if z == 0 {
				put(float32(y), v)
			} else {
				put(float32(y)-z*lay, v)
			}
			if up := z - max(before, edge); up > 0.7 && y > 0 && m != tree {
				// An upright face towards the radar, spread over its own distances.
				steps := int(up*lay) + 1
				part := v
				if m != target {
					part = wall
				}
				part *= up / float32(s.gsd) / float32(steps)
				for j := range steps {
					put(float32(y)-(z-up*(float32(j)+0.5)/float32(steps))*lay, part)
				}
			}
			before = z
			edge = max(edge, z)
		}
		for _, p := range mine[x] {
			r := int(p.gy) + rim
			if r >= 0 && r < c.h && !p.free && p.z < horizon[r]-0.3 {
				continue
			}
			seen = append(seen, p)
		}
	}
	return seen
}

// fittings are the bright points of what is built: the corners between walls
// and ground, and windows, frames and edges on the walls.
func (s *scene) fittings(l *layout) (out []point) {
	r := s.site.Num
	q := quick(uint64(r)*7919 + 5)
	unit := func() float64 { return float64(q.next()>>11) / (1 << 53) }
	sb, cb := math.Sincos(s.look.bearing)
	cos := math.Cos(s.look.elevation)
	add := func(p *part) {
		if p.profile != flat && p.profile != tube && p.profile != gable || p.top() < 2 || p.mat != roof && p.mat != metal && p.mat != concrete {
			return
		}
		h := p.top()
		if p.profile != flat {
			h = p.z0
		}
		sign := 0.0 // of the area: which side of an edge is outside
		for i, a := range p.poly {
			b := p.poly[(i+1)%len(p.poly)]
			sign += a[0]*b[1] - a[1]*b[0]
		}
		sign = math.Copysign(1, sign)
		for i, a := range p.poly {
			b := p.poly[(i+1)%len(p.poly)]
			de, dn := b[0]-a[0], b[1]-a[1]
			long := math.Hypot(de, dn)
			if long < 0.5 {
				continue
			}
			facing := sign * (dn*sb - de*cb) / long // cosine between the wall and the radar
			if facing <= 0.05 {
				continue
			}
			off := math.Acos(min(1, facing)) / geo.Deg
			// Wall and ground make a corner that shines when the wall faces the
			// radar squarely, and little otherwise.
			corner := -6 + 10*math.Log10(h/3) + 24*math.Exp(-off*off/(2*2.5*2.5)) + 6*facing
			gap := 0.7 * s.sat.Resolution
			for d := gap * unit(); d < long; d += gap {
				out = append(out, s.dot(a[0]+de*d/long, a[1]+dn*d/long, 0.3, corner+4*(unit()-0.5)+10*math.Log10(gap), unit(), 0, 0))
			}
			many := 0.12 * long * h
			if p.mat == metal {
				many = 0.05 * long * h // containers and tanks have plain walls
			}
			for range int(many + unit()) {
				d, z := unit(), h*(0.1+0.9*math.Sqrt(unit()))
				sigma := -4 + 7*facing*cos + 6*float64(normals()[q.next()&0xffff])
				out = append(out, s.dot(a[0]+de*d, a[1]+dn*d, z, sigma, unit(), 0, 0))
			}
		}
	}
	for i := range l.parts {
		add(&l.parts[i])
	}
	// Lattice arms of cranes: many joints.
	for i := range l.floats {
		p := &l.floats[i]
		g := around(p.poly)
		for range int(g.a*1.2) + 1 {
			d := (2*unit() - 1) * g.a
			out = append(out, s.dot(g.e+d*g.ae, g.n+d*g.an, p.top()-2*unit(), 5+6*float64(normals()[q.next()&0xffff]), unit(), 0, 0))
		}
	}
	return out
}

// dot makes a point from its place in local metres, its cross-section in dBsm
// and its phase in turns; de and dn move its image.
func (s *scene) dot(e, n, z, db, phase, de, dn float64) point {
	p := point{z: float32(z)}
	p.gx, p.gy = s.pixel(e, n)
	le, ln := s.lean(z)
	p.x, p.y = s.pixel(e+le+de, n+ln+dn)
	a := math.Sqrt(fromDB(db)) / s.gsd
	sn, cs := math.Sincos(2 * math.Pi * phase)
	p.re, p.im = float32(a*cs), float32(a*sn)
	return p
}

// displaced is how far a moving target's image lies from the target, in local
// metres: a radar takes the Doppler shift of its motion for a place further along
// the flight path, Δ = -v_r·R/V (Raney 1971).
func (s *scene) displaced(a *actor) (e, n float64) {
	d := s.along(a) * -s.closing(a) * s.look.dist / s.look.vel.Norm()
	return d * s.xe, d * s.xn
}

// closing is the target's own speed away from the radar.
func (s *scene) closing(a *actor) float64 {
	sb, cb := math.Sincos(s.look.bearing)
	return -(a.VE*sb+a.VN*cb)*math.Cos(s.look.elevation) - a.VU*math.Sin(s.look.elevation)
}

// along is 1 if the platform flies to the right in the image, or else -1.
func (s *scene) along(*actor) float64 {
	r := geo.ENU(s.lon0, s.lat0)
	v := s.look.vel.Mul(&r)
	return math.Copysign(1, v[0]*s.xe+v[1]*s.xn)
}

// integration is how long the radar has to look for its resolution along the path.
func (s *scene) integration() float64 {
	return waveLength * s.look.dist / (2 * s.sat.Resolution * s.look.vel.Norm())
}

// smear is how far, in local metres along the path and away from the radar, a
// moving target is spread out.
func (s *scene) smear(a *actor) (path, distance float64) {
	t := s.integration()
	sb, cb := math.Sincos(s.look.bearing)
	return 2 * math.Abs(a.VE*s.xe+a.VN*s.xn) * t, -(a.VE*sb + a.VN*cb) * t
}

// targets are the bright points of the entities, from their signatures, and adds
// their bodies to the layout for the shadows that they throw.
func (s *scene) targets(l *layout) (out []point) {
	q := quick(s.seed ^ 8)
	for i := range s.things {
		a := &s.things[i]
		if !l.near(a.e, a.n, a.Length+4000*min(1, a.speed)) {
			continue
		}
		base := a.above
		if a.above == 0 {
			base = l.floor(a.e, a.n)
		}
		wet := l.wet(a.e, a.n)
		if a.speed < 1.5 && a.above == 0 {
			b := newBody(a.e, a.n, a.Heading, base, target)
			drawEntity(b, a.Entity, a.speed)
			for _, p := range b.parts {
				if !p.aloft {
					l.parts = append(l.parts, p)
				}
			}
		} else if wet {
			l.parts = append(l.parts, wake(a)...)
		}
		if a.Class.Kind == wire.Air {
			base += 0.09 * a.Length // the reference is the middle of the body
		}
		az, el := a.Aspect(s.look.pos)
		de, dn := s.displaced(a)
		path, distance := s.smear(a)
		spread := 1
		if a.speed > 0.3 {
			spread = min(40, 1+int(max(path, math.Abs(distance))/(0.8*s.sat.Resolution)))
		}
		sb, cb := math.Sincos(s.look.bearing)
		sh, ch := math.Sincos(a.Heading)
		look := signature.Look{Az: az, El: el, Frequency: sarFrequency, Bandwidth: 299792458 / (2 * s.sat.Resolution * math.Cos(s.look.elevation)), Pol: "HH"}
		ux, uy, uz := look.Unit()
		for _, c := range signature.For(a.Class.ID, uint64(a.Entity.Num)).Scatterers(look) {
			e, n := a.e+c.X*sh+c.Y*ch, a.n+c.X*ch-c.Y*sh
			phase := c.Phase/(2*math.Pi) + math.Mod(2/waveLength*(ux*c.X+uy*c.Y+uz*c.Z), 1)
			db := 10 * math.Log10(c.Sigma/float64(spread))
			for k := range spread {
				me, mn := de, dn
				if spread > 1 {
					t := (float64(k)+0.5)/float64(spread) - 0.5
					me += t * (path*s.xe - distance*sb)
					mn += t * (path*s.xn - distance*cb)
					phase = float64(q.next()>>40) / (1 << 24)
				}
				p := s.dot(e, n, base+c.Z, db, phase, me, mn)
				p.free = a.speed > 1.5
				// The signature knows what the target's own body hides; others hide
				// it only as far as they reach over its top.
				p.z = float32(max(base+c.Z, base+0.9*a.Height))
				if p.x > -100 && p.y > -100 && p.x < float64(s.n+100) && p.y < float64(s.n+100) {
					// Points are sorted by the column of the ground below them.
					p.gx = max(0, min(float64(s.n)-0.5, p.gx))
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// focus makes the image from the mean power and the points: random fields and
// points, seen through the radar's response, in a few independent looks.
func (s *scene) focus(power []float32, pts []point) []uint16 {
	n := s.n
	wide := newImpulse(s.sat.Resolution, s.gsd, 110)
	const taps = 7
	var k [2*taps + 1]float32
	sum := float32(0)
	for i := range k {
		k[i] = wide.at(float64(i - taps))
		sum += k[i] * k[i]
	}
	for i := range k {
		k[i] /= float32(math.Sqrt(float64(sum)))
	}
	floor := float32(fromDB(noiseDB))
	for i, p := range power {
		power[i] = float32(math.Sqrt(float64(p + floor)))
	}
	out := make([]uint16, n*n)
	z := normals()
	const tile = 512
	const side = tile + 2*taps
	re, im := make([]float32, side*side), make([]float32, side*side)
	r2, i2 := make([]float32, side*side), make([]float32, side*side)
	sr, si := make([]float32, tile*tile), make([]float32, tile*tile)
	sumI := make([]float32, tile*tile)
	for y0 := 0; y0 < n; y0 += tile {
		for x0 := 0; x0 < n; x0 += tile {
			clear(sr)
			clear(si)
			clear(sumI)
			for i := range pts {
				drawPoint(&pts[i], wide, sr, si, x0, y0, tile, floor)
			}
			for look := range sarLooks {
				for y := range side {
					py := min(max(y0+y-taps, 0), n-1)
					row := power[py*n:][:n]
					base := s.seed + uint64(look+1)*0xd1342543de82ef95 + uint64((y0+y-taps+64)*(n+128))*0x9e3779b97f4a7c15
					for x := range side {
						q := quick(base + uint64(x0+x-taps+64)*0x9e3779b97f4a7c15)
						v := q.next()
						a := row[min(max(x0+x-taps, 0), n-1)] * math.Sqrt2 / 2
						re[y*side+x], im[y*side+x] = a*z[v&0xffff], a*z[v>>16&0xffff]
					}
				}
				rows(re, r2, side, &k)
				rows(im, i2, side, &k)
				for y := range tile {
					o := sumI[y*tile:][:tile]
					cr, ci := sr[y*tile:][:tile], si[y*tile:][:tile]
					var a, b [tile]float32
					for j := range k {
						u, v := r2[(y+j)*side+taps:][:tile], i2[(y+j)*side+taps:][:tile]
						w := k[j]
						for x := range a {
							a[x] += w * u[x]
							b[x] += w * v[x]
						}
					}
					for x := range o {
						p, q := a[x]+cr[x], b[x]+ci[x]
						o[x] += p*p + q*q
					}
				}
			}
			for y := range min(tile, n-y0) {
				for x := range min(tile, n-x0) {
					v := sarScale * math.Sqrt(float64(sumI[y*tile+x])/sarLooks)
					out[(y0+y)*n+x0+x] = uint16(min(65535, v+0.5))
				}
			}
		}
	}
	return out
}

// rows runs the filter along each row.
func rows(in, out []float32, side int, k *[15]float32) {
	const t = 7
	for y := range side {
		a, o := in[y*side:][:side], out[y*side:][:side]
		for x := t; x < side-t; x++ {
			w := a[x-t:][:15]
			o[x] = w[7]*k[7] + (w[6]+w[8])*k[8] + (w[5]+w[9])*k[9] + (w[4]+w[10])*k[10] + (w[3]+w[11])*k[11] + (w[2]+w[12])*k[12] + (w[1]+w[13])*k[13] + (w[0]+w[14])*k[14]
		}
	}
}

// drawPoint adds the response to a point, as far as it rises over the noise.
func drawPoint(p *point, h *impulse, re, im []float32, x0, y0, tile int, floor float32) {
	a := float32(math.Sqrt(float64(p.re*p.re + p.im*p.im)))
	least := 0.15 * float32(math.Sqrt(float64(floor)))
	reach := 4
	for reach < h.half-2 && a*0.02/float32(reach) > least*0.3 {
		reach += 4
	}
	fx, fy := p.x-0.5-float64(x0), p.y-0.5-float64(y0)
	xa, xb := max(0, int(fx)-reach), min(tile-1, int(fx)+reach)
	ya, yb := max(0, int(fy)-reach), min(tile-1, int(fy)+reach)
	if xa > xb || ya > yb {
		return
	}
	var col [256]float32
	for x := xa; x <= xb; x++ {
		col[x-xa] = h.at(float64(x) - fx)
	}
	for y := ya; y <= yb; y++ {
		v := h.at(float64(y) - fy)
		if v*a < least && v*a > -least {
			continue
		}
		r, i := re[y*tile:][:tile], im[y*tile:][:tile]
		for x := xa; x <= xb; x++ {
			r[x] += p.re * v * col[x-xa]
			i[x] += p.im * v * col[x-xa]
		}
	}
}

// judgeSAR says how much of an object the radar sees and how far it stands out.
func (s *scene) judgeSAR(o *hifi.Object, a *actor, l *layout, e, n float64) {
	top := 1.0
	area := max(2, o.Length*o.Width)
	sigma := area * 0.6 // containers and buildings: about -2 dB for each square metre
	wet := false
	if a != nil {
		top = a.middle()
		az, el := a.Aspect(s.look.pos)
		sigma = signature.For(a.Class.ID, uint64(a.Entity.Num)).RCS(signature.Look{Az: az, El: el, Frequency: sarFrequency, Bandwidth: 300e6, Pol: "HH"})
		if a.speed > 0.3 {
			path, distance := s.smear(a)
			area = (o.Length + path) * (o.Width + math.Abs(distance))
		}
		x, y := s.ground(o.X, o.Y)
		wet = l.wet(x, y)
	}
	if (a == nil || a.speed < 1.5) && l.blocked(e, n, top, s.look.bearing, s.look.elevation) {
		o.Visible *= 0.3
	}
	ground := fromDB(-16) + fromDB(noiseDB)
	if wet {
		ground = fromDB(seaEcho(math.Hypot(s.weather.WindE, s.weather.WindN), 90-s.look.elevation/geo.Deg)) + fromDB(noiseDB)
	}
	// In amplitude, which is what the image holds; speckle of three looks leaves
	// a spread of about 0.3 of the mean.
	o.Contrast = max(0, (math.Sqrt(sigma/area+ground)-math.Sqrt(ground))/(0.3*math.Sqrt(ground)))
}
