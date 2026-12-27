package imagery

import "math"

// body builds the parts of one thing in its own axes: x forward, y to the
// right side, metres from its middle.
type body struct {
	e, n   float64 // where it stands
	se, sn float64 // forward
	z      float64 // of what it stands on
	mat    material
	parts  []part
}

func newBody(e, n, heading, z float64, mat material) *body {
	s, c := math.Sincos(heading)
	return &body{e: e, n: n, se: s, sn: c, z: z, mat: mat}
}

func (b *body) at(x, y float64) [2]float64 {
	return [2]float64{b.e + x*b.se + y*b.sn, b.n + x*b.sn - y*b.se}
}

func (b *body) add(p part) *part {
	p.z0 += b.z
	b.parts = append(b.parts, p)
	return &b.parts[len(b.parts)-1]
}

// slab is a flat polygon with its top at z.
func (b *body) slab(z, alb float64, pts ...[2]float64) *part {
	q := make([][2]float64, len(pts))
	for i, p := range pts {
		q[i] = b.at(p[0], p[1])
	}
	return b.add(part{poly: q, z0: 0, h: z, mat: b.mat, alb: float32(alb)})
}

func (b *body) box(x0, x1, y0, y1, z, alb float64) *part {
	return b.slab(z, alb, [2]float64{x0, y0}, [2]float64{x1, y0}, [2]float64{x1, y1}, [2]float64{x0, y1})
}

// paint colours what is there.
func (b *body) paint(x0, x1, y0, y1, alb float64) {
	p := b.box(x0, x1, y0, y1, 0, alb)
	p.profile = decal
}

// both makes a slab on each side.
func (b *body) both(z, alb float64, pts ...[2]float64) {
	b.slab(z, alb, pts...)
	q := make([][2]float64, len(pts))
	for i, p := range pts {
		q[i] = [2]float64{p[0], -p[1]}
	}
	b.slab(z, alb, q...)
}

// round is a tube along x, its half width given at some places from back to front.
func (b *body) round(y, z0, h, alb float64, xw ...[2]float64) *part {
	most := 0.0
	var q [][2]float64
	for _, p := range xw {
		q = append(q, b.at(p[0], y+p[1]))
		most = max(most, p[1])
	}
	for i := len(xw) - 1; i >= 0; i-- {
		q = append(q, b.at(xw[i][0], y-xw[i][1]))
	}
	return b.add(part{poly: q, profile: tube, z0: z0, h: h, mat: b.mat, alb: float32(alb), o: b.at(0, y), n: [2]float64{b.sn, -b.se}, w: most})
}

// disc is a flat round top.
func (b *body) disc(x, y, r, z, alb float64) *part {
	n := max(8, min(36, int(r*3)))
	pts := make([][2]float64, n)
	for i := range pts {
		s, c := math.Sincos(float64(i) * 2 * math.Pi / float64(n))
		pts[i] = [2]float64{x + r*c, y + r*s}
	}
	return b.slab(z, alb, pts...)
}

// line is a thin bar between two places.
func (b *body) line(x0, y0, x1, y1, w, z, alb float64) *part {
	l := math.Hypot(x1-x0, y1-y0)
	nx, ny := -(y1-y0)/l*w/2, (x1-x0)/l*w/2
	return b.slab(z, alb, [2]float64{x0 + nx, y0 + ny}, [2]float64{x1 + nx, y1 + ny}, [2]float64{x1 - nx, y1 - ny}, [2]float64{x0 - nx, y0 - ny})
}
