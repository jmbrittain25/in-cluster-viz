package imagery

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// thing is something on the site that is no entity but could be taken for one.
type thing struct {
	kind                   string
	e, n                   float64
	heading, length, width float64 // heading in radians
	h                      float64
	alb                    float64
}

// layout draws a site. It is the same in every image of the site: chance comes
// from the site's number and from the place on the ground only.
type layout struct {
	st *world.Site
	f  *frame
	// reach is how far from the image's middle something can matter.
	reach  float64
	parts  []part
	floats []part // held up in the air, such as the arm of a crane
	things []thing
	covers []*outline   // where people have built
	ground []*outline   // water, land and quays, the topmost first
	tall   []*outline   // parts that can hide or shade others, made when first needed
	fence  [][2]float64 // around an airfield or a ground site
}

// outline is a shape with the square around it, to pass over it quickly.
type outline struct {
	*world.Shape
	lo, hi [2]float64
}

func outlineOf(s *world.Shape) *outline {
	o := &outline{s, [2]float64{math.Inf(1), math.Inf(1)}, [2]float64{math.Inf(-1), math.Inf(-1)}}
	for _, v := range s.Poly {
		o.lo[0], o.hi[0], o.lo[1], o.hi[1] = min(o.lo[0], v[0]), max(o.hi[0], v[0]), min(o.lo[1], v[1]), max(o.hi[1], v[1])
	}
	return o
}

func (o *outline) holds(e, n float64) bool {
	return e >= o.lo[0] && e <= o.hi[0] && n >= o.lo[1] && n <= o.hi[1] && inside(o.Poly, e, n)
}

// box2 is a rectangle on the ground: middle, unit vector along, half sizes.
type box2 struct{ e, n, ae, an, a, b float64 }

// around finds the rectangle with the direction of the polygon's longest edge.
func around(p [][2]float64) box2 {
	var o box2
	most := 0.0
	for i, a := range p {
		b := p[(i+1)%len(p)]
		if l := math.Hypot(b[0]-a[0], b[1]-a[1]); l > most {
			most, o.ae, o.an = l, (b[0]-a[0])/l, (b[1]-a[1])/l
		}
	}
	lo, hi := [2]float64{math.Inf(1), math.Inf(1)}, [2]float64{math.Inf(-1), math.Inf(-1)}
	for _, a := range p {
		u, v := a[0]*o.ae+a[1]*o.an, -a[0]*o.an+a[1]*o.ae
		lo[0], hi[0], lo[1], hi[1] = min(lo[0], u), max(hi[0], u), min(lo[1], v), max(hi[1], v)
	}
	u, v := (lo[0]+hi[0])/2, (lo[1]+hi[1])/2
	o.e, o.n = u*o.ae-v*o.an, u*o.an+v*o.ae
	o.a, o.b = (hi[0]-lo[0])/2, (hi[1]-lo[1])/2
	return o
}

func (b *box2) body(z float64, m material) *body {
	return newBody(b.e, b.n, math.Atan2(b.ae, b.an), z, m)
}

// inside tells whether a place is in a polygon.
func inside(p [][2]float64, e, n float64) bool {
	in := false
	for i, a := range p {
		b := p[(i+1)%len(p)]
		if (a[1] <= n) != (b[1] <= n) && e < a[0]+(n-a[1])/(b[1]-a[1])*(b[0]-a[0]) {
			in = !in
		}
	}
	return in
}

func (l *layout) near(e, n, size float64) bool {
	return math.Abs(e-l.f.ce) < l.reach+size && math.Abs(n-l.f.cn) < l.reach+size
}

func newLayout(st *world.Site, f *frame) *layout {
	l := &layout{st: st, f: f, reach: float64(f.n) * f.gsd * 0.72}
	for i := range st.Shapes {
		s := &st.Shapes[i]
		o := outlineOf(s)
		if o.lo[0] > f.ce+l.reach || o.hi[0] < f.ce-l.reach || o.lo[1] > f.cn+l.reach || o.hi[1] < f.cn-l.reach {
			continue // out of the picture
		}
		switch s.Kind {
		case "water", "land", "quay", "breakwater":
			l.ground = append(l.ground, o)
		}
		if s.Kind != "land" && s.Kind != "water" && s.Kind != "field" {
			l.covers = append(l.covers, o)
		}
		if s.Kind == "field" && st.Kind == world.Airfield {
			l.fence = s.Poly
		}
	}
	slices.Reverse(l.ground)
	// Sea and natural ground first, then the fields, then what people built.
	for _, s := range st.Shapes {
		switch s.Kind {
		case "land":
			l.parts = append(l.parts, part{poly: s.Poly, h: s.Height, mat: scrub, alb: 0.17, solid: true})
		case "water":
			l.parts = append(l.parts, part{poly: s.Poly, mat: water, alb: 0.03, solid: true})
		}
	}
	// Within the fence there are no fields: mown grass on an airfield, bare
	// ground elsewhere.
	m, alb := grass, float32(0.155)
	if st.Kind == world.Ground {
		l.fence = hull(l.covers, 15)
		m, alb = soil, 0.2
	}
	if len(l.fence) > 2 {
		l.parts = append(l.parts, part{poly: l.fence, profile: decal, mat: m, alb: alb, only: true, over: scrub})
	}
	l.fields()
	for i, s := range st.Shapes {
		if s.Kind != "land" && s.Kind != "water" && len(s.Poly) > 2 {
			l.shape(s, rand.New(rand.NewPCG(uint64(st.Num)<<16|uint64(i), 21)))
		}
	}
	return l
}

// hull is the convex outline of everything but roads and trees, moved outwards.
func hull(shapes []*outline, out float64) [][2]float64 {
	var p [][2]float64
	for _, s := range shapes {
		if s.Kind == "road" || s.Kind == "trees" {
			continue
		}
		for _, v := range s.Poly {
			for _, d := range [4][2]float64{{out, out}, {out, -out}, {-out, out}, {-out, -out}} {
				p = append(p, [2]float64{v[0] + d[0], v[1] + d[1]})
			}
		}
	}
	slices.SortFunc(p, func(a, b [2]float64) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	var o [][2]float64
	for range 2 { // the lower side from left to right, then the upper one back
		from := len(o)
		for _, v := range p {
			for len(o) > from+1 {
				a, b := o[len(o)-2], o[len(o)-1]
				if (b[0]-a[0])*(v[1]-a[1])-(b[1]-a[1])*(v[0]-a[0]) > 0 {
					break
				}
				o = o[:len(o)-1]
			}
			o = append(o, v)
		}
		if len(o) > 0 {
			o = o[:len(o)-1]
		}
		slices.Reverse(p)
	}
	return o
}

func (l *layout) add(b *body) {
	for _, p := range b.parts {
		if p.aloft {
			l.floats = append(l.floats, p)
		} else {
			l.parts = append(l.parts, p)
		}
	}
}

// fields divides the country around into plots, by splitting a large square
// again and again.
func (l *layout) fields() {
	r := rand.New(rand.NewPCG(uint64(l.st.Num), 20))
	turn := r.Float64() * math.Pi / 2
	s, c := math.Sincos(turn)
	town := 0.08 + 0.2*r.Float64() // share of plots with houses
	var split func(x0, x1, y0, y1 float64, seed uint64)
	split = func(x0, x1, y0, y1 float64, seed uint64) {
		w, h := x1-x0, y1-y0
		e, n := (x0+x1)/2*c-(y0+y1)/2*s, (x0+x1)/2*s+(y0+y1)/2*c
		if !l.near(e, n, math.Hypot(w, h)/2) {
			return
		}
		r := rand.New(rand.NewPCG(seed, uint64(l.st.Num)))
		if most := 110 + 230*r.Float64(); w > most || h > most {
			k := 0.35 + 0.3*r.Float64()
			if w > h {
				split(x0, x0+w*k, y0, y1, seed*2)
				split(x0+w*k, x1, y0, y1, seed*2+1)
			} else {
				split(x0, x1, y0, y0+h*k, seed*2)
				split(x0, x1, y0+h*k, y1, seed*2+1)
			}
			return
		}
		l.plot(newBody(e, n, math.Pi/2-turn, 0, crop), w, h, r, town)
	}
	const far = 4096
	split(-far, far, -far, far, 1)
}

func (l *layout) plot(b *body, w, h float64, r *rand.Rand, town float64) {
	edge := 1 + 2.5*r.Float64() // tracks and strips between plots
	paint := func(m material, alb, rows, every float64) {
		b.mat = m
		p := b.box(-w/2+edge, w/2-edge, -h/2+edge, h/2-edge, 0, alb)
		p.profile, p.only, p.over = decal, true, scrub
		if rows > 0 {
			p.rows, p.o, p.w = float32(rows), b.at(0, 0), every
			p.n = [2]float64{b.sn, -b.se}
			if h > w {
				p.n = [2]float64{b.se, b.sn}
			}
		}
		l.add(b)
	}
	k := r.Float64()
	if near := l.built(b.e, b.n); near < 0.3*math.Hypot(w, h)+70 {
		// Between buildings, quays and aprons nothing is farmed.
		switch {
		case l.st.Kind == world.Airfield:
			paint(grass, 0.14+0.03*r.Float64(), 0, 0)
		case k < 0.4:
			paint(gravel, 0.16+0.08*r.Float64(), 0, 0)
		case k < 0.6:
			paint(asphalt, 0.13+0.05*r.Float64(), 0, 0)
		default:
			paint(soil, 0.17+0.07*r.Float64(), 0, 0)
			if k > 0.85 {
				l.houses(b, w, h, r)
			}
		}
		return
	}
	switch {
	case k < town:
		paint(soil, 0.17+0.08*r.Float64(), 0, 0)
		l.houses(b, w, h, r)
	case k < town+0.25:
		paint(crop, 0.11+0.08*r.Float64(), 0.05+0.1*r.Float64(), 2+4*r.Float64())
	case k < town+0.5:
		paint(soil, 0.17+0.14*r.Float64(), 0.03+0.08*r.Float64(), 1.5+4*r.Float64())
	case k < town+0.62:
		// An orchard, such as olives: trees in rows.
		paint(soil, 0.2+0.08*r.Float64(), 0, 0)
		gap := 6 + 4*r.Float64()
		for x := -w/2 + 5; x < w/2-4; x += gap {
			for y := -h/2 + 5; y < h/2-4; y += gap {
				if r.Float64() < 0.9 {
					l.tree(b.at(x+1.6*r.Float64(), y+1.6*r.Float64()), 1.6+0.9*r.Float64(), 3+1.5*r.Float64())
				}
			}
		}
	default: // rough ground
		for range int(w * h / 900 * r.Float64() * 2) {
			l.tree(b.at((r.Float64()-0.5)*w, (r.Float64()-0.5)*h), 0.8+2.4*r.Float64()*r.Float64(), 1+4*r.Float64())
		}
	}
}

// built is the distance to the nearest place that people have built on.
func (l *layout) built(e, n float64) float64 {
	least := math.Inf(1)
	for _, s := range l.covers {
		if s.Kind == "road" || s.Kind == "trees" || s.Kind == "wall" || s.Kind == "breakwater" {
			continue
		}
		least = min(least, math.Hypot(max(s.lo[0]-e, e-s.hi[0], 0), max(s.lo[1]-n, n-s.hi[1], 0)))
	}
	return least
}

// natural tells whether a place is open ground: not built on, not under water.
func (l *layout) natural(e, n, margin float64) bool {
	if inside(l.fence, e, n) {
		return false
	}
	for _, s := range l.covers {
		if e < s.lo[0]-margin || e > s.hi[0]+margin || n < s.lo[1]-margin || n > s.hi[1]+margin {
			continue
		}
		for _, d := range [5][2]float64{{0, 0}, {margin, 0}, {-margin, 0}, {0, margin}, {0, -margin}} {
			if s.holds(e+d[0], n+d[1]) {
				return false
			}
		}
	}
	return !l.wet(e, n)
}

// floor is the height of the ground at a place: that of the quays of a port, or 0.
func (l *layout) floor(e, n float64) float64 {
	for _, s := range l.ground {
		if s.holds(e, n) {
			return s.Height
		}
	}
	return 0
}

// wet tells whether a place is water, by the site's shapes and else by the map.
func (l *layout) wet(e, n float64) bool {
	for _, s := range l.ground {
		if s.holds(e, n) {
			return s.Kind == "water"
		}
	}
	return world.IsWater(l.f.lonlat(e, n))
}

func (l *layout) tree(at [2]float64, r, h float64) {
	if !l.near(at[0], at[1], 10) || !l.natural(at[0], at[1], r) {
		return
	}
	b := newBody(at[0], at[1], 0, l.floor(at[0], at[1]), tree)
	b.z += h * 0.2
	p := b.disc(0, 0, r, h, 0.07)
	p.profile, p.o, p.w, p.h = dome, at, r*1.05, h
	l.add(b)
}

func (l *layout) houses(b *body, w, h float64, r *rand.Rand) {
	for x := -w/2 + 14; x < w/2-12; x += 22 + 8*r.Float64() {
		for y := -h/2 + 14; y < h/2-12; y += 20 + 8*r.Float64() {
			if r.Float64() < 0.3 {
				continue
			}
			at := b.at(x+3*r.Float64(), y+3*r.Float64())
			if !l.near(at[0], at[1], 20) || !l.natural(at[0], at[1], 14) {
				continue
			}
			hd := math.Atan2(b.se, b.sn) + float64(r.IntN(2))*math.Pi/2
			hb := newBody(at[0], at[1], hd, l.floor(at[0], at[1]), roof)
			a, c, z := 9+7*r.Float64(), 8+4*r.Float64(), 3.2+3.1*float64(r.IntN(3))
			l.building(hb, a, c, z, r, r.Float64() < 0.35)
			if r.Float64() < 0.6 {
				l.tree(hb.at(a/2+4, c/2+2), 1.5+2*r.Float64(), 3+3*r.Float64())
			}
		}
	}
}

// building draws one building of length a and width c.
func (l *layout) building(b *body, a, c, z float64, r *rand.Rand, pitched bool) {
	b.mat = roof
	if pitched {
		p := b.box(-a/2, a/2, -c/2, c/2, 0, pick(r, 0.22, 0.27, 0.18))
		p.profile, p.z0, p.h, p.o, p.w, p.solid = gable, b.z+z*0.8, c*0.18, b.at(0, 0), c/2, true
		p.n = [2]float64{b.sn, -b.se}
		l.add(b)
		return
	}
	alb := pick(r, 0.3, 0.42, 0.5, 0.36, 0.24)
	b.box(-a/2, a/2, -c/2, c/2, z+0.5, alb*0.9).solid = true // the parapet
	b.box(-a/2+0.4, a/2-0.4, -c/2+0.4, c/2-0.4, z, alb).solid = true
	for range 1 + int(a*c/160*r.Float64()) {
		x, y := (r.Float64()-0.5)*(a-4), (r.Float64()-0.5)*(c-4)
		q, v := 0.8+1.5*r.Float64(), 0.8+1.2*r.Float64()
		b.box(x-q, x+q, y-v, y+v, z+1+1.5*r.Float64(), pick(r, 0.45, 0.6, 0.25))
	}
	l.add(b)
}

func (l *layout) shape(s world.Shape, r *rand.Rand) {
	g := around(s.Poly)
	if !l.near(g.e, g.n, math.Hypot(g.a, g.b)) {
		return
	}
	base := 0.0
	switch s.Kind {
	case "quay", "breakwater":
	default:
		base = l.floor(g.e, g.n)
	}
	area := func(m material, alb, h float64) {
		l.parts = append(l.parts, part{poly: s.Poly, z0: base, h: h, mat: m, alb: float32(alb), solid: true})
	}
	b := g.body(base, asphalt)
	line := func(x0, x1, y0, y1, alb float64) { b.paint(x0, x1, y0, y1, alb) }
	switch s.Kind {
	case "quay":
		area(concrete, 0.27, s.Height)
		b.mat = concrete
		line(-g.a, g.a, g.b-1.2, g.b-0.6, 0.4)
	case "breakwater":
		area(rock, 0.27, max(s.Height, 2))
	case "runway":
		area(asphalt, 0.13, 0)
		l.runway(b, &g, r)
	case "taxiway":
		area(asphalt, 0.16, 0)
		line(-g.a, g.a, -0.2, 0.2, 0.33)
	case "apron":
		area(concrete, 0.26, 0)
		b.mat = concrete
		slab := 7.5
		for x := -g.a + slab; x < g.a; x += slab {
			line(x-0.15, x+0.15, -g.b, g.b, 0.232)
		}
		for y := -g.b + slab; y < g.b; y += slab {
			line(-g.a, g.a, y-0.15, y+0.15, 0.232)
		}
		// Patches of newer concrete and stains of oil and rubber.
		for range int(g.a * g.b / 500) {
			x, y := (2*r.Float64()-1)*g.a, (2*r.Float64()-1)*g.b
			x, y = math.Floor(x/slab)*slab, math.Floor(y/slab)*slab
			line(x, x+slab*float64(1+r.IntN(3)), y, y+slab, 0.22+0.09*r.Float64())
		}
		for range int(g.a * g.b / 900) {
			x, y, q := (2*r.Float64()-1)*g.a, (2*r.Float64()-1)*g.b, 0.4+1.1*r.Float64()*r.Float64()
			b.slab(0, 0.2+0.04*r.Float64(), [2]float64{x - q, y}, [2]float64{x - q*r.Float64(), y + q}, [2]float64{x + 2*q*r.Float64(), y + q*r.Float64()}, [2]float64{x + q, y - q}).profile = decal
		}
	case "road":
		area(asphalt, 0.12, 0)
		if g.b > 2.5 {
			line(-g.a, g.a, -g.b+0.3, -g.b+0.5, 0.35)
			line(-g.a, g.a, g.b-0.5, g.b-0.3, 0.35)
		}
	case "yard":
		area(gravel, 0.2, 0)
		for range int(g.a * g.b / 1500) {
			x, y, q := (2*r.Float64()-1)*g.a, (2*r.Float64()-1)*g.b, 2+9*r.Float64()
			line(x, x+q*2, y, y+q, 0.15+0.1*r.Float64())
		}
	case "building":
		if len(s.Poly) != 4 {
			area(roof, 0.35, s.Height)
			break
		}
		l.building(b, 2*g.a, 2*g.b, max(s.Height, 3), r, g.b < 9 && r.IntN(2) == 0)
		l.thing("building", &g, s.Height, 0.35)
	case "hangar":
		b.mat = metal
		p := b.box(-g.a, g.a, -g.b, g.b, 0, pick(r, 0.45, 0.38, 0.55))
		p.profile, p.z0, p.h, p.o, p.w, p.solid = tube, base+s.Height*0.6, s.Height*0.4, b.at(0, 0), g.b*1.15, true
		p.n = [2]float64{b.sn, -b.se}
		p.rows = 0.04
		l.thing("hangar", &g, s.Height, 0.45)
	case "tank":
		b.mat = metal
		rad := min(g.a, g.b)
		alb := pick(r, 0.6, 0.7, 0.45)
		b.disc(0, 0, rad, s.Height, alb*0.85).solid = true
		p := b.disc(0, 0, rad*0.96, s.Height*0.97, alb)
		p.solid = true
		if r.IntN(2) == 0 { // a roof that floats on what is inside
			p.h, p.alb = s.Height*(0.4+0.5*r.Float64()), float32(alb*0.8)
		}
		b.line(-rad*0.9, 0, -rad*0.2, 0, 0.6, s.Height+0.3, 0.4)
		l.thing("tank", &box2{g.e, g.n, g.ae, g.an, rad, rad}, s.Height, alb)
	case "containers":
		area(asphalt, 0.17, 0)
		l.containers(b, &g, s, r)
	case "crane":
		l.crane(&g, base, s.Height)
	case "trees":
		l.parts = append(l.parts, part{poly: s.Poly, profile: canopy, z0: base, h: max(s.Height, 5), mat: tree, alb: 0.075})
	case "field":
		if l.st.Kind == world.Airfield {
			return // the grass within the fence
		}
		area(crop, 0.12+0.12*r.Float64(), 0)
		p := &l.parts[len(l.parts)-1]
		p.rows, p.o, p.w = 0.08, b.at(0, 0), 3
		p.n = [2]float64{b.sn, -b.se}
	case "wall":
		area(concrete, 0.35, max(s.Height, 2))
	default:
		area(soil, 0.2, s.Height)
	}
	l.add(b)
}

func (l *layout) thing(kind string, g *box2, h, alb float64) {
	l.things = append(l.things, thing{kind, g.e, g.n, math.Atan2(g.ae, g.an), 2 * g.a, 2 * g.b, h, alb})
}

func (l *layout) runway(b *body, g *box2, r *rand.Rand) {
	w := g.b
	b.mat = asphalt
	b.paint(-g.a, g.a, -w*0.75, w*0.75, 0.12)
	for _, k := range []float64{-1, 1} {
		at := func(x float64) float64 { return k * (g.a - x) }
		band := func(x0, x1, y0, y1, alb float64) {
			b.paint(min(at(x0), at(x1)), max(at(x0), at(x1)), y0, y1, alb)
		}
		// Rubber where wheels touch down.
		for i := range 10 {
			band(150+float64(i)*70, 150+float64(i)*70+120, -w*0.3+r.Float64()*3, w*0.3-r.Float64()*3, 0.10-0.02*r.Float64())
		}
		for i := range 6 { // threshold bars
			y := 2 + float64(i)*w*0.15
			band(8, 38, y, y+w*0.075, 0.5)
			band(8, 38, -y-w*0.075, -y, 0.5)
		}
		for _, x := range []float64{150, 300, 450} {
			long := 22.5
			wide := 3.0
			if x == 300 {
				long, wide = 45, 6
			}
			band(x, x+long, w*0.3, w*0.3+wide, 0.45)
			band(x, x+long, -w*0.3-wide, -w*0.3, 0.45)
		}
	}
	for x := -g.a + 60; x < g.a-60; x += 50 {
		b.paint(x, x+30, -0.45, 0.45, 0.45)
	}
	b.paint(-g.a, g.a, w-1.6, w-0.7, 0.42)
	b.paint(-g.a, g.a, -w+0.7, -w+1.6, 0.42)
}

// containers fills a yard with blocks of stacks and lanes between them.
func (l *layout) containers(b *body, g *box2, s world.Shape, r *rand.Rand) {
	b.mat = metal
	const long, wide = 12.2, 2.44
	rows := 6
	block := float64(rows)*2.7 + 9
	tiers := max(1, int(s.Height/2.6))
	for y := -g.b + 3; y+float64(rows)*2.7 < g.b; y += block {
		for x := -g.a + 3; x+long < g.a; x += long + 0.5 {
			if int((x+g.a)/160) != int((x+g.a+long)/160) { // a lane across
				x += 14
				continue
			}
			high := 1 + r.IntN(tiers)
			for i := range rows {
				t := min(tiers, max(0, high+r.IntN(3)-1))
				yy := y + float64(i)*2.7
				at := b.at(x+long/2, yy+wide/2)
				if t == 0 || !inside(s.Poly, at[0], at[1]) || !l.near(at[0], at[1], 10) {
					continue
				}
				alb := pick(r, 0.12, 0.18, 0.25, 0.35, 0.55, 0.75, 0.15, 0.3)
				if r.IntN(5) == 0 { // two short ones
					b.box(x, x+6, yy, yy+wide, 2.6*float64(t), alb)
					b.box(x+6.2, x+long, yy, yy+wide, 2.6*float64(t), pick(r, 0.2, 0.4, 0.6))
				} else {
					b.box(x, x+long, yy, yy+wide, 2.6*float64(t), alb)
				}
				if r.IntN(6) == 0 {
					l.things = append(l.things, thing{"container", at[0], at[1], math.Atan2(b.se, b.sn), long, wide, 2.6 * float64(t), alb})
				}
			}
		}
	}
}

// crane draws a gantry crane: legs, a frame, and an arm high above the water.
func (l *layout) crane(g *box2, base, h float64) {
	b := g.body(base, metal)
	alb := 0.4
	high := max(h*0.62, 10)
	gauge := min(g.a*0.8, 15)
	half := min(max(g.b*0.8, 6), 13)
	// The arm reaches out over the water, whichever side that is.
	back, front := -g.a-14, g.a+2.2*(high-10)
	if g.a > 40 {
		back, front = -g.a, g.a
	}
	if p := b.at(g.a+25, 0); !l.wet(p[0], p[1]) {
		if p = b.at(-g.a-25, 0); l.wet(p[0], p[1]) {
			g = &box2{g.e, g.n, -g.ae, -g.an, g.a, g.b}
			b = g.body(base, metal)
		}
	}
	for _, x := range []float64{-gauge, gauge} {
		for _, y := range []float64{-half, half} {
			b.box(x-0.9, x+0.9, y-0.9, y+0.9, high, alb)
		}
		b.box(x-0.8, x+0.8, -half, half, 4, alb)
	}
	l.add(b)
	air := g.body(base, metal)
	for _, y := range []float64{-3.2, 3.2} {
		air.box(back, front, y-0.7, y+0.7, high, alb*1.2)
	}
	for x := back; x <= front; x += 8 {
		air.box(x-0.3, x+0.3, -3, 3, high, alb*1.1)
	}
	for _, x := range []float64{-gauge, gauge} {
		air.box(x-0.8, x+0.8, -half, half, high-1, alb)
	}
	air.box(-gauge-8, -gauge+2, -4, 4, high+4, 0.6)      // machinery
	air.box(gauge-0.8, gauge+0.8, -3.5, 3.5, h, alb*1.1) // top of the frame
	air.line(gauge, 0, front*0.95, 0, 0.5, high+(h-high)/2, alb)
	air.line(gauge, 0, -gauge, 0, 0.5, high+(h-high)/2, alb)
	l.floats = append(l.floats, air.parts...)
}
