package imagery

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

const (
	fine = 2   // cells in a pixel, each way
	step = 512 // pixels a side of what is drawn at once
	// skylight is what the sky gives, compared with the sun straight above.
	skylight = 0.13
)

// surface says how uneven the brightness of a material is, as shares of it: over
// tens of metres, over metres, and from cell to cell.
type surface struct{ large, middle, grain float32 }

var looks = [materials]surface{
	water: {0, 0, 0}, foam: {0.1, 0.35, 0.3}, grass: {0.14, 0.12, 0.08}, soil: {0.06, 0.09, 0.06}, crop: {0.05, 0.08, 0.08},
	scrub: {0.10, 0.2, 0.14}, tree: {0.1, 0.1, 0.25}, asphalt: {0.09, 0.05, 0.04}, concrete: {0.08, 0.06, 0.03}, gravel: {0.08, 0.1, 0.07},
	rock: {0.1, 0.15, 0.4}, roof: {0.07, 0.06, 0.04}, metal: {0.03, 0.04, 0.03}, target: {0.02, 0.02, 0.02},
}

// wallAlb is the reflectance of upright faces; under vehicles and wings it is dark.
var wallAlb = [materials]float32{rock: 0.2, roof: 0.38, metal: 0.25, target: 0.1, tree: 0.05, concrete: 0.25}

// light says where the light of an image comes from.
type light struct {
	sx, sy, sz float32 // unit vector to the sun, x and y along the image
	cotSun     float64
	cotView    float64
	sunX, sunY float64 // unit, along the image, towards the sun
	camX, camY float64 // and towards the camera
	wallSun    float32 // how much sun a face turned to the camera gets
	glint      float32 // reflectance of water by mirrored sun
}

func (s *scene) light() light {
	along := func(b float64) (x, y float64) {
		sn, cs := math.Sincos(b)
		return sn*s.xe + cs*s.xn, sn*s.ye + cs*s.yn
	}
	var l light
	l.sunX, l.sunY = along(s.sunAz)
	l.camX, l.camY = along(s.look.bearing)
	c := math.Cos(s.sunEl)
	l.sx, l.sy, l.sz = float32(c*l.sunX), float32(c*l.sunY), float32(math.Sin(s.sunEl))
	l.cotSun, l.cotView = 1/math.Tan(s.sunEl), 1/math.Tan(s.look.elevation)
	l.wallSun = float32(max(0, c*math.Cos(s.sunAz-s.look.bearing)))
	// Sun glint: Cox and Munk (1954), slopes of a rough sea by wind speed.
	wind := math.Hypot(s.weather.WindE, s.weather.WindN)
	mss := 0.003 + 0.00512*wind
	cv := math.Cos(s.look.elevation)
	hx, hy, hz := c*math.Sin(s.sunAz)+cv*math.Sin(s.look.bearing), c*math.Cos(s.sunAz)+cv*math.Cos(s.look.bearing), math.Sin(s.sunEl)+math.Sin(s.look.elevation)
	tan2 := (hx*hx + hy*hy) / (hz * hz)
	cos4 := 1 / ((1 + tan2) * (1 + tan2))
	l.glint = float32(min(0.35, 0.021*math.Exp(-tan2/mss)/mss/(4*math.Sin(s.sunEl)*math.Sin(s.look.elevation)*cos4)))
	return l
}

// drawOptical makes the panchromatic image, 11 bits.
func (s *scene) drawOptical() []uint16 {
	l := newLayout(s.site, &s.frame)
	li := s.light()
	flying := s.populate(l)
	waves := s.waves()
	img := make([]float32, s.n*s.n)
	var c canvas
	var b buffers
	for y0 := 0; y0 < s.n; y0 += step {
		for x0 := 0; x0 < s.n; x0 += step {
			s.piece(img, &c, &b, l, flying, li, waves, x0, y0, min(step, s.n-x0), min(step, s.n-y0))
		}
	}
	return s.expose(img)
}

// populate adds the entities to the layout. What flies comes back separately.
func (s *scene) populate(l *layout) (flying []part) {
	for i := range s.things {
		a := &s.things[i]
		if !l.near(a.e, a.n, a.Length+a.above*2) {
			continue
		}
		base := a.above
		if a.above == 0 {
			base = l.floor(a.e, a.n)
		}
		b := newBody(a.e, a.n, a.Heading, base, target)
		drawEntity(b, a.Entity, a.speed)
		if a.above > 0 {
			flying = append(flying, b.parts...)
			continue
		}
		if a.speed > 1 && l.wet(a.e, a.n) {
			l.parts = append(l.parts, wake(a)...)
		}
		l.add(b)
	}
	return flying
}

// floor is the height of the paved ground at a place, such as a quay.
func (l *layout) floor(e, n float64) float64 {
	for i := len(l.st.Shapes) - 1; i >= 0; i-- {
		s := &l.st.Shapes[i]
		if !inside(s.Poly, e, n) {
			continue
		}
		if s.Kind == "quay" || s.Kind == "breakwater" {
			return s.Height
		}
		if s.Kind == "water" || s.Kind == "land" {
			break
		}
	}
	return 0
}

// wake is the track of a moving boat: broken water behind it, and the two arms
// of its bow wave at 19.5 degrees (Kelvin).
func wake(a *actor) []part {
	b := newBody(a.e, a.n, math.Atan2(a.VE, a.VN), 0, foam)
	l, w := a.Length, a.Width
	white := min(0.5, 0.12+0.04*a.speed)
	long := l * min(6, 0.6*a.speed)
	const pieces = 14
	for i := range pieces {
		t0, t1 := float64(i)/pieces, float64(i+1)/pieces
		y0, y1 := w*(0.35+0.5*math.Sqrt(t0)), w*(0.35+0.5*math.Sqrt(t1))
		x0, x1 := -l*0.48-long*t0, -l*0.48-long*t1
		b.slab(0, 0.04+white*math.Pow(1-t0, 2), [2]float64{x0, -y0}, [2]float64{x0, y0}, [2]float64{x1, y1}, [2]float64{x1, -y1})
	}
	k := math.Tan(19.5 * geo.Deg)
	for i := range pieces {
		t0, t1 := float64(i)/pieces, float64(i+1)/pieces
		x0, x1 := long*t0*0.5, long*t1*0.5
		wide := 1.5 + 0.12*w + 3*t0
		b.both(0, 0.034+0.13*white*math.Pow(1-t0, 2), [2]float64{l*0.45 - x0, w*0.2 + x0*k}, [2]float64{l*0.45 - x1, w*0.2 + x1*k},
			[2]float64{l*0.45 - x1, w*0.2 + x1*k + wide}, [2]float64{l*0.45 - x0, w*0.2 + x0*k + wide})
	}
	for i := range b.parts {
		p := &b.parts[i]
		p.profile, p.only, p.over = decal, true, water
	}
	return b.parts
}

// waves is the slope of the water along the line to the sun, from the wind.
func (s *scene) waves() texture {
	wind := math.Hypot(s.weather.WindE, s.weather.WindN)
	long := max(3, wind*wind/9.81) // metres
	we, wn := 0.7, 0.7
	if wind > 0.1 {
		we, wn = s.weather.WindE/wind, s.weather.WindN/wind
	}
	return synth(s.seed^5, func(kx, ky float64) float64 {
		k := math.Hypot(kx, ky)
		if k == 0 {
			return 0
		}
		// The Phillips spectrum, times k² for slope; a turn is 512 m.
		m := 2 * math.Pi * k / 512
		cos := (kx*we + ky*wn) / k
		return math.Exp(-1/(m*m*long*long)-m*m*0.15) / (m * m) * (0.25 + cos*cos)
	})
}

type buffers struct {
	rad     []float32 // brightness of each cell from above
	seen    []float32 // and as the camera sees it
	horizon []float32 // for the sweeps
	edge    []float32
	shade   []bool // shadow of what is held up
	offs    []int
}

func grow[T any](v []T, n int) []T {
	if cap(v) < n {
		return make([]T, n)
	}
	return v[:n]
}

// piece draws a part of the image: from above first, then the shadows, then the
// way the camera sees it from the side.
func (s *scene) piece(img []float32, c *canvas, b *buffers, l *layout, flying []part, li light, waves texture, x0, y0, w, h int) {
	// What is tall outside the piece can reach into it.
	cell := s.gsd / fine
	reach := func(p *part) float64 { return p.top() * max(li.cotSun, li.cotView) }
	var todo []*part
	most := 0.0
	cx, cy := s.ground(float64(x0)+float64(w)/2, float64(y0)+float64(h)/2)
	half := float64(max(w, h)) * s.gsd * 0.5
	if s.xn != 0 { // turned
		half *= math.Sqrt2
	}
	touches := func(p *part, more float64) bool {
		lo, hi := [2]float64{math.Inf(1), math.Inf(1)}, [2]float64{math.Inf(-1), math.Inf(-1)}
		for _, v := range p.poly {
			lo[0], hi[0], lo[1], hi[1] = min(lo[0], v[0]), max(hi[0], v[0]), min(lo[1], v[1]), max(hi[1], v[1])
		}
		more += half
		return hi[0] > cx-more && lo[0] < cx+more && hi[1] > cy-more && lo[1] < cy+more
	}
	for i := range l.parts {
		p := &l.parts[i]
		if touches(p, reach(p)) {
			most = max(most, p.top())
		}
	}
	// A rim on the sides from which shadows and leaning things come in.
	rim := func(sun, cam float64) int {
		if most == 0 {
			return 0
		}
		return int(math.Ceil(most*max(0, sun*li.cotSun, cam*li.cotView)/cell)) + 2
	}
	left, right := rim(-li.sunX, -li.camX), rim(li.sunX, li.camX)
	top, bottom := rim(-li.sunY, -li.camY), rim(li.sunY, li.camY)
	for i := range l.parts {
		if p := &l.parts[i]; touches(p, float64(max(left, right, top, bottom))*cell) {
			todo = append(todo, p)
		}
	}
	c.reset(&s.frame, x0*fine-left, y0*fine-top, w*fine+left+right, h*fine+top+bottom, fine)
	s.base(c, l)
	for _, p := range todo {
		c.draw(p)
	}
	n := c.w * c.h
	b.rad, b.seen, b.horizon = grow(b.rad, n), grow(b.seen, n), grow(b.horizon, n)
	b.edge = grow(b.edge, 2*(c.w+c.h))
	b.shade = grow(b.shade, n)
	clear(b.shade)

	// Things in the air throw a shadow far from themselves.
	aloft := func(parts []part, f func(p *part)) {
		for i := range parts {
			if touches(&parts[i], reach(&parts[i])+5) {
				f(&parts[i])
			}
		}
	}
	mark := func(p *part) {
		q := *p
		q.poly = moved(p.poly, -p.top()*li.cotSun*math.Sin(s.sunAz), -p.top()*li.cotSun*math.Cos(s.sunAz))
		c.each(&q, func(i int, _ float64) { b.shade[i] = true })
	}
	aloft(l.floats, mark)
	aloft(flying, mark)

	if most > 0 {
		sweepShadow(c, b, li.sunX, li.sunY, cell/li.cotSun)
	}
	s.shadeCells(c, b, li, waves, most > 0)
	seen := b.rad
	if most > 0 {
		s.sweepView(c, b, li)
		seen = b.seen
	}
	show := func(p *part) {
		q := *p
		e, n := s.lean(p.top())
		q.poly = moved(p.poly, e, n)
		q.o[0], q.o[1] = q.o[0]+e, q.o[1]+n
		c.each(&q, func(i int, d float64) {
			lit := li.sz + skylight
			if p.profile == tube { // darker on the side away from the sun
				side := float32(p.n[0]*math.Sin(s.sunAz)+p.n[1]*math.Cos(s.sunAz)) * float32(math.Cos(s.sunEl))
				lit = max(0, li.sz*float32(math.Sqrt(max(0, 1-d*d)))+side*float32(d)) + skylight
			}
			seen[i] = p.alb * lit
		})
	}
	aloft(l.floats, show)
	aloft(flying, show)

	for y := range h {
		o := img[(y0+y)*s.n+x0:][:w]
		r0, r1 := seen[(y*fine+top)*c.w+left:][:w*fine], seen[(y*fine+1+top)*c.w+left:][:w*fine]
		for x := range o {
			o[x] = (r0[2*x] + r0[2*x+1] + r1[2*x] + r1[2*x+1]) * 0.25
		}
	}
}

func moved(p [][2]float64, e, n float64) [][2]float64 {
	o := make([][2]float64, len(p))
	for i, v := range p {
		o[i] = [2]float64{v[0] + e, v[1] + n}
	}
	return o
}

// each calls f for every cell in a part, with the distance from its axis.
func (c *canvas) each(p *part, f func(i int, d float64)) {
	lo, hi := math.Inf(1), math.Inf(-1)
	px := make([][2]float64, len(p.poly))
	for i, v := range p.poly {
		px[i][0], px[i][1] = c.place(v[0], v[1])
		lo, hi = min(lo, px[i][1]), max(hi, px[i][1])
	}
	for y := max(0, int(math.Ceil(lo))); y <= min(c.h-1, int(math.Floor(hi))); y++ {
		var at []float64
		fy := float64(y)
		for i, a := range px {
			b := px[(i+1)%len(px)]
			if (a[1] <= fy) != (b[1] <= fy) {
				at = append(at, a[0]+(fy-a[1])/(b[1]-a[1])*(b[0]-a[0]))
			}
		}
		at = sorted(at)
		for i := 0; i+1 < len(at); i += 2 {
			for x := max(0, int(math.Ceil(at[i]))); x <= min(c.w-1, int(math.Floor(at[i+1]))); x++ {
				d := 0.0
				if p.w > 0 {
					e, n := c.te[0]+c.te[1]*float64(x)+c.te[2]*fy, c.tn[0]+c.tn[1]*float64(x)+c.tn[2]*fy
					d = ((e-p.o[0])*p.n[0] + (n-p.o[1])*p.n[1]) / p.w
				}
				f(y*c.w+x, d)
			}
		}
	}
}

// base fills the canvas with sea or open ground, for where the site has no shape.
func (s *scene) base(c *canvas, l *layout) {
	const every = 32
	gw, gh := c.w/every+2, c.h/every+2
	g := make([]float32, gw*gh)
	wet := 0
	for y := range gh {
		for x := range gw {
			fx, fy := float64(x*every), float64(y*every)
			if world.IsWater(s.lonlat(c.te[0]+c.te[1]*fx+c.te[2]*fy, c.tn[0]+c.tn[1]*fx+c.tn[2]*fy)) {
				g[y*gw+x] = 1
				wet++
			}
		}
	}
	for y := range c.h {
		row := c.mat[y*c.w:][:c.w]
		alb := c.alb[y*c.w:][:c.w]
		gy, v := y/every, float32(y%every)/every
		for x := range row {
			w := wet > 0
			if wet > 0 && wet < len(g) {
				gx, u := x/every, float32(x%every)/every
				a := g[gy*gw+gx]*(1-u) + g[gy*gw+gx+1]*u
				b := g[(gy+1)*gw+gx]*(1-u) + g[(gy+1)*gw+gx+1]*u
				w = a*(1-v)+b*v > 0.5
			}
			if w {
				row[x], alb[x] = water, 0.03
			} else {
				row[x], alb[x] = scrub, 0.17
			}
		}
	}
}

// lines walks over the canvas in straight lines away from a direction (x, y,
// towards which the first cell of each line lies). Every cell is on one line.
// f gets the first index, the step along it in cells, and must call next.
func (c *canvas) lines(b *buffers, x, y float64, f func(line []int, stride float64)) {
	n, m := c.w, c.h // along and across
	alongX := math.Abs(x) >= math.Abs(y)
	if !alongX {
		n, m, x, y = c.h, c.w, y, x
	}
	slope := y / x
	back := x > 0 // start at the far end, which is nearer to the direction
	shift := make([]int, n)
	lo, hi := 0, 0
	for i := range shift {
		j := i
		if back {
			j = n - 1 - i
		}
		shift[i] = int(math.Round(float64(j) * slope))
		lo, hi = min(lo, shift[i]), max(hi, shift[i])
	}
	stride := math.Sqrt(1 + slope*slope)
	b.offs = grow(b.offs, n)
	for k := -hi; k < m-lo; k++ {
		line := b.offs[:0]
		for i := range n {
			j := i
			if back {
				j = n - 1 - i
			}
			q := k + shift[i]
			if q < 0 || q >= m {
				if len(line) > 0 {
					break
				}
				continue
			}
			if alongX {
				line = append(line, q*c.w+j)
			} else {
				line = append(line, j*c.w+q)
			}
		}
		if len(line) > 0 {
			f(line, stride)
		}
	}
}

// sweepShadow finds the height below which each cell lies in shadow: walking
// away from the sun, the shadow's edge sinks by drop metres a cell.
func sweepShadow(c *canvas, b *buffers, x, y, drop float64) {
	c.lines(b, x, y, func(line []int, stride float64) {
		d := float32(drop * stride)
		h := float32(-1)
		for _, i := range line {
			h -= d
			b.horizon[i] = h
			h = max(h, c.z[i])
		}
	})
}

// shadeCells gives each cell its brightness: reflectance times sun and sky.
func (s *scene) shadeCells(c *canvas, b *buffers, li light, waves texture, relief bool) {
	sh := shared()
	wind := math.Hypot(s.weather.WindE, s.weather.WindN)
	rough := float32(0.10 + 0.05*min(wind, 12)) // of water, before glint
	inv := float32(1 / (2 * c.cell))
	flatSun := li.sz
	const every = 8
	var large, mid [every + 1]float32
	for y := range c.h {
		row := y * c.w
		fy := float64(y)
		e0, n0 := c.te[0]+c.te[2]*fy, c.tn[0]+c.tn[2]*fy
		for x := 0; x < c.w; x++ {
			if x%every == 0 {
				// The slow variation is read every few cells and joined by lines.
				e, n := e0+c.te[1]*float64(x), n0+c.tn[1]*float64(x)
				e2, n2 := e+c.te[1]*every, n+c.tn[1]*every
				a0, a1 := sh.fractal.at(e/4, n/4), sh.fractal.at(e2/4, n2/4)
				m0, m1 := sh.fractal.at(n/0.6, e/0.6), sh.fractal.at(n2/0.6, e2/0.6)
				for i := range every {
					t := float32(i) / every
					large[i], mid[i] = a0+(a1-a0)*t, m0+(m1-m0)*t
				}
			}
			i := row + x
			m := c.mat[i]
			e, n := e0+c.te[1]*float64(x), n0+c.tn[1]*float64(x)
			if m == water {
				w := waves[(int(n*2+1e6)&texMask)*texSide+int(e*2+1e6)&texMask]
				ref := 0.032 + li.glint
				v := ref * (1 + rough*w + 0.06*large[x%every])
				lit := li.sz + skylight
				if relief && b.horizon[i] > 0.01 || b.shade[i] {
					v, lit = 0.03, skylight+0.05
				}
				b.rad[i] = v * lit
				continue
			}
			k := &looks[m]
			g := sh.grain[(int(n*4+1e6)&texMask)*texSide+int(e*4+1e6)&texMask]
			alb := c.alb[i] * max(0.3, 1+k.large*large[x%every]+k.middle*mid[x%every]+k.grain*g)
			sun := flatSun
			if relief {
				if c.z[i] < b.horizon[i]-0.05 {
					sun = 0
				} else if x > 0 && y > 0 && x < c.w-1 && y < c.h-1 && c.z[i] > 0 {
					gx, gy := (c.z[i+1]-c.z[i-1])*inv, (c.z[i+c.w]-c.z[i-c.w])*inv
					// Steeper than this is an edge between two things, not a slope.
					if g2 := gx*gx + gy*gy; g2 > 1e-4 && g2 < 9 {
						sun = max(0, (li.sz-gx*li.sx-gy*li.sy)/float32(math.Sqrt(float64(1+g2))))
					}
				}
			}
			if b.shade[i] {
				sun = 0
			}
			b.rad[i] = alb * (sun + skylight)
		}
	}
}

// sweepView turns the view from above into the camera's: whatever is high moves
// away from it, hiding what lies behind and showing the faces in front.
func (s *scene) sweepView(c *canvas, b *buffers, li light) {
	k0 := li.cotView / c.cell
	c.lines(b, li.camX, li.camY, func(line []int, stride float64) {
		k := float32(k0 / stride)
		last := -1 // the last place of the image that is filled
		for i, at := range line {
			z := c.z[at]
			to := i
			if z > 0 {
				to = i + int(z*k+0.5)
			}
			if to <= last {
				continue
			}
			v := b.rad[at]
			if to > last+1 && i > 0 {
				// A face that is turned to the camera, from its foot to its top.
				w := wallAlb[c.mat[at]]*(li.wallSun*lit(c, b, line[i-1])+skylight*0.7) + 0.004
				if z-c.z[line[i-1]] < 0.7 { // only a slope
					w = v
				}
				for j := last + 1; j < to && j < len(line); j++ {
					b.seen[line[j]] = w
				}
			}
			if to < len(line) {
				b.seen[line[to]] = v
			}
			last = to
			if last >= len(line)-1 {
				break
			}
		}
		for j := last + 1; j < len(line); j++ {
			b.seen[line[j]] = b.rad[line[j]]
		}
	})
}

// lit is 1 where the sun reaches a cell.
func lit(c *canvas, b *buffers, i int) float32 {
	if c.z[i] < b.horizon[i]-0.05 {
		return 0
	}
	return 1
}
