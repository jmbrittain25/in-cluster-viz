// Package raster is a small anti-aliased software renderer: filled polygons,
// stroked and dashed lines, discs and text, tuned for many small marks.
package raster

import (
	"image"
	"image/color"
	"math"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// RGB is an opaque colour; opacity is passed to each drawing call.
type RGB struct{ R, G, B uint8 }

func Hex(v uint32) RGB { return RGB{uint8(v >> 16), uint8(v >> 8), uint8(v)} }

type Canvas struct {
	// W and H are the size in the units that all drawing calls use.
	W, H int
	// Pix is premultiplied RGBA, 4 bytes a pixel, in rows of PW pixels.
	Pix     []uint8
	PW, PH  int
	k       float64 // pixels per unit
	cov     []uint8 // coverage of the stroke being drawn
	touched []int32
	vec     *vector.Rasterizer
	mask    *image.Alpha
	shade   []uint8 // fills waiting for Tint
}

func New(w, h int) *Canvas {
	return NewSharp(w, h, 1)
}

// BytesPerPixel is about what a canvas takes at most until it is sent: colour,
// two masks, and the palette index of its PNG.
const BytesPerPixel = 7

// NewSharp makes a canvas with k pixels to the unit, for screens that pack
// their pixels closer.
func NewSharp(w, h, k int) *Canvas {
	return &Canvas{W: w, H: h, PW: w * k, PH: h * k, k: float64(k), Pix: make([]uint8, w*h*k*k*4)}
}

func (c *Canvas) scaled(pts []Point) []Point {
	if c.k == 1 {
		return pts
	}
	out := make([]Point, len(pts))
	for i, p := range pts {
		out[i] = Point{p.X * c.k, p.Y * c.k}
	}
	return out
}

// Fill paints the whole canvas opaque.
func (c *Canvas) Fill(col RGB) {
	for i := 0; i < len(c.Pix); i += 4 {
		c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = col.R, col.G, col.B, 255
	}
}

// blend draws col at opacity a (0..255) over pixel i.
func (c *Canvas) blend(i int, col RGB, a uint32) {
	p := c.Pix[i*4 : i*4+4 : i*4+4]
	if a >= 255 {
		p[0], p[1], p[2], p[3] = col.R, col.G, col.B, 255
		return
	}
	na := 255 - a
	p[0] = uint8((uint32(col.R)*a + uint32(p[0])*na + 127) / 255)
	p[1] = uint8((uint32(col.G)*a + uint32(p[1])*na + 127) / 255)
	p[2] = uint8((uint32(col.B)*a + uint32(p[2])*na + 127) / 255)
	p[3] = uint8((255*a + uint32(p[3])*na + 127) / 255)
}

// Disc draws a filled circle.
func (c *Canvas) Disc(x, y, r float64, col RGB, alpha float64) {
	x, y, r = x*c.k, y*c.k, r*c.k
	x0, x1 := max(0, int(x-r-1)), min(c.PW-1, int(x+r+1))
	y0, y1 := max(0, int(y-r-1)), min(c.PH-1, int(y+r+1))
	in, out := (r-0.5)*(r-0.5), (r+0.5)*(r+0.5)
	if r < 0.5 {
		in = 0
	}
	for j := y0; j <= y1; j++ {
		dy := float64(j) + 0.5 - y
		for i := x0; i <= x1; i++ {
			dx := float64(i) + 0.5 - x
			d := dx*dx + dy*dy
			if d >= out {
				continue
			}
			a := alpha
			if d > in {
				a *= r + 0.5 - math.Sqrt(d)
			}
			c.blend(j*c.PW+i, col, uint32(math.Max(0, a)*255+0.5))
		}
	}
}

// Point is a position in canvas pixels.
type Point struct{ X, Y float64 }

// Stroke describes a line style. A nil Dash is solid.
type Stroke struct {
	Width float64
	Color RGB
	Alpha float64
	Dash  []float64
}

// Line strokes a polyline. A path never blends over itself, so translucent
// lines have no dots at their joints.
func (c *Canvas) Line(pts []Point, s Stroke) {
	if len(pts) < 2 {
		return
	}
	pts = c.scaled(pts)
	s.Width *= c.k
	if c.k != 1 && len(s.Dash) > 0 {
		dash := make([]float64, len(s.Dash))
		for i, d := range s.Dash {
			dash[i] = d * c.k
		}
		s.Dash = dash
	}
	if c.cov == nil {
		c.cov = make([]uint8, c.PW*c.PH)
	}
	c.touched = c.touched[:0]
	phase, idx := 0.0, 0
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		if len(s.Dash) == 0 {
			c.segment(a, b, s.Width/2)
			continue
		}
		l := math.Hypot(b.X-a.X, b.Y-a.Y)
		if l == 0 || l > 1e5*c.k {
			continue
		}
		for d := 0.0; d < l; {
			step := math.Min(s.Dash[idx]-phase, l-d)
			if idx%2 == 0 {
				t0, t1 := d/l, (d+step)/l
				c.segment(Point{a.X + (b.X-a.X)*t0, a.Y + (b.Y-a.Y)*t0},
					Point{a.X + (b.X-a.X)*t1, a.Y + (b.Y-a.Y)*t1}, s.Width/2)
			}
			d += step
			phase += step
			if phase >= s.Dash[idx]-1e-9 {
				phase, idx = 0, (idx+1)%len(s.Dash)
			}
		}
	}
	al := uint32(s.Alpha*256 + 0.5)
	for _, i := range c.touched {
		c.blend(int(i), s.Color, uint32(c.cov[i])*al>>8)
		c.cov[i] = 0
	}
}

// Ring draws a small circle's outline.
func (c *Canvas) Ring(x, y, r, width float64, col RGB, alpha float64) {
	x, y, r, hw := x*c.k, y*c.k, r*c.k, width*c.k/2
	al, far := alpha*255, r+hw+0.5
	for j := max(0, int(y-far)); j <= min(c.PH-1, int(y+far)); j++ {
		for i := max(0, int(x-far)); i <= min(c.PW-1, int(x+far)); i++ {
			dx, dy := float64(i)+0.5-x, float64(j)+0.5-y
			if q := hw + 0.5 - math.Abs(math.Sqrt(dx*dx+dy*dy)-r); q > 0 {
				c.blend(j*c.PW+i, col, uint32(min(1, q)*min(1, 2*hw)*al+0.5))
			}
		}
	}
}

func (c *Canvas) segment(a, b Point, hw float64) {
	pad := hw + 1
	a, b, ok := clip(a, b, -pad, -pad, float64(c.PW)+pad, float64(c.PH)+pad)
	if !ok {
		return
	}
	dx, dy := b.X-a.X, b.Y-a.Y
	l2 := dx*dx + dy*dy
	inv := 1 / math.Sqrt(l2) // only used if there is a length
	steep := math.Abs(dy) > math.Abs(dx)
	// Walk the long axis and touch only the pixels near the line.
	lo, hi, lim := min(a.X, b.X), max(a.X, b.X), c.PW
	if steep {
		lo, hi, lim = min(a.Y, b.Y), max(a.Y, b.Y), c.PH
	}
	slope := 0.0
	if steep && dy != 0 {
		slope = dx / dy
	} else if dx != 0 {
		slope = dy / dx
	}
	half := pad * math.Sqrt(1+slope*slope)
	for u := max(0, int(lo-pad)); u <= min(lim-1, int(hi+pad)); u++ {
		cu := float64(u) + 0.5
		var mid float64
		if steep {
			mid = a.X + (max(lo, min(hi, cu))-a.Y)*slope
		} else {
			mid = a.Y + (max(lo, min(hi, cu))-a.X)*slope
		}
		vmax := c.PH - 1
		if steep {
			vmax = c.PW - 1
		}
		for v := max(0, int(math.Floor(mid-half))); v <= min(vmax, int(mid+half)); v++ {
			px, py, i := cu, float64(v)+0.5, v*c.PW+u
			if steep {
				px, py, i = float64(v)+0.5, cu, u*c.PW+v
			}
			ex, ey := px-a.X, py-a.Y
			var q float64
			if along := ex*dx + ey*dy; along > 0 && along < l2 {
				q = hw + 0.5 - math.Abs(ex*dy-ey*dx)*inv // beside the line
			} else { // past one of its ends
				if along > 0 {
					ex, ey = px-b.X, py-b.Y
				}
				q = hw + 0.5 - math.Sqrt(ex*ex+ey*ey)
			}
			if q <= 0 {
				continue
			}
			k := uint8(min(1, q)*min(1, 2*hw)*255 + 0.5)
			if k > c.cov[i] {
				if c.cov[i] == 0 {
					c.touched = append(c.touched, int32(i))
				}
				c.cov[i] = k
			}
		}
	}
}

// clip cuts a segment to a box (Liang-Barsky).
func clip(a, b Point, x0, y0, x1, y1 float64) (Point, Point, bool) {
	t0, t1 := 0.0, 1.0
	dx, dy := b.X-a.X, b.Y-a.Y
	for _, e := range [4][2]float64{{-dx, a.X - x0}, {dx, x1 - a.X}, {-dy, a.Y - y0}, {dy, y1 - a.Y}} {
		if e[0] == 0 {
			if e[1] < 0 {
				return a, b, false
			}
			continue
		}
		r := e[1] / e[0]
		if e[0] < 0 {
			t0 = math.Max(t0, r)
		} else {
			t1 = math.Min(t1, r)
		}
	}
	if t0 > t1 {
		return a, b, false
	}
	return Point{a.X + t0*dx, a.Y + t0*dy}, Point{a.X + t1*dx, a.Y + t1*dy}, true
}

// Polygon fills rings together; holes must wind the other way.
func (c *Canvas) Polygon(rings [][]Point, col RGB, alpha float64) {
	c.polygon(rings, func(i int, v uint32) { c.blend(i, col, v*uint32(alpha*256+0.5)>>8) })
}

// Shade fills rings into a layer that Tint puts on the canvas. However many
// overlap, together they never get stronger than Tint's limit, where part is
// the share of it that one fill has.
func (c *Canvas) Shade(rings [][]Point, part float64) {
	if c.shade == nil {
		c.shade = make([]uint8, c.PW*c.PH)
	}
	al := uint32(part*256 + 0.5)
	c.polygon(rings, func(i int, v uint32) {
		s := uint32(c.shade[i])
		c.shade[i] = uint8(s + ((255-s)*(v*al>>8)+127)/255)
	})
}

// Tint paints the shaded areas in one colour and starts a new layer.
func (c *Canvas) Tint(col RGB, limit float64) {
	al := uint32(limit*256 + 0.5)
	for i, v := range c.shade {
		if v != 0 {
			c.blend(i, col, uint32(v)*al>>8)
			c.shade[i] = 0
		}
	}
}

func (c *Canvas) polygon(rings [][]Point, put func(i int, v uint32)) {
	if c.k != 1 {
		out := make([][]Point, len(rings))
		for i, r := range rings {
			out[i] = c.scaled(r)
		}
		rings = out
	}
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, r := range rings {
		for _, p := range r {
			x0, x1 = math.Min(x0, p.X), math.Max(x1, p.X)
			y0, y1 = math.Min(y0, p.Y), math.Max(y1, p.Y)
		}
	}
	x0, y0 = math.Max(0, math.Floor(x0)), math.Max(0, math.Floor(y0))
	x1, y1 = math.Min(float64(c.PW), math.Ceil(x1)), math.Min(float64(c.PH), math.Ceil(y1))
	if !(x1 > x0 && y1 > y0) {
		return
	}
	w, h := int(x1-x0), int(y1-y0)
	if c.vec == nil {
		c.vec = vector.NewRasterizer(w, h)
		c.mask = image.NewAlpha(image.Rect(0, 0, c.PW, c.PH))
	} else {
		c.vec.Reset(w, h)
	}
	for _, r := range rings {
		// The rasterizer needs coordinates clamped to a sane range; clipping to
		// the box edge keeps the fill inside it exact.
		cl := clipRing(r, x0-1, y0-1, x1+1, y1+1)
		for i, p := range cl {
			if i == 0 {
				c.vec.MoveTo(float32(p.X-x0), float32(p.Y-y0))
			} else {
				c.vec.LineTo(float32(p.X-x0), float32(p.Y-y0))
			}
		}
		if len(cl) > 0 {
			c.vec.ClosePath()
		}
	}
	m := &image.Alpha{Pix: c.mask.Pix[:w*h], Stride: w, Rect: image.Rect(0, 0, w, h)}
	clear(m.Pix)
	c.vec.Draw(m, m.Rect, image.Opaque, image.Point{})
	for j := 0; j < h; j++ {
		row := m.Pix[j*w : j*w+w]
		base := (j+int(y0))*c.PW + int(x0)
		for i, v := range row {
			if v != 0 {
				put(base+i, uint32(v))
			}
		}
	}
}

// clipRing cuts a ring to a box (Sutherland-Hodgman).
func clipRing(r []Point, x0, y0, x1, y1 float64) []Point {
	inside := true
	for _, p := range r {
		if p.X < x0 || p.X > x1 || p.Y < y0 || p.Y > y1 {
			inside = false
			break
		}
	}
	if inside {
		return r
	}
	for e := 0; e < 4 && len(r) > 0; e++ {
		dist := func(p Point) float64 {
			switch e {
			case 0:
				return p.X - x0
			case 1:
				return x1 - p.X
			case 2:
				return p.Y - y0
			}
			return y1 - p.Y
		}
		out := make([]Point, 0, len(r)+4)
		prev := r[len(r)-1]
		dp := dist(prev)
		for _, p := range r {
			d := dist(p)
			if (d >= 0) != (dp >= 0) {
				t := dp / (dp - d)
				out = append(out, Point{prev.X + t*(p.X-prev.X), prev.Y + t*(p.Y-prev.Y)})
			}
			if d >= 0 {
				out = append(out, p)
			}
			prev, dp = p, d
		}
		r = out
	}
	return r
}

var parsedFont = sync.OnceValue(func() *opentype.Font {
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	return f
})

// faces pools font faces by size; a face is not safe for concurrent use.
var faces sync.Map

// Text draws a label with a halo so it stays readable over any layer. x is the
// left edge, or the centre if centre is set; y is the baseline.
func (c *Canvas) Text(s string, x, y, size float64, col, halo RGB, alpha float64, centre bool) {
	x, y, size = x*c.k, y*c.k, size*c.k
	pv, _ := faces.LoadOrStore(size, &sync.Pool{New: func() any {
		f, err := opentype.NewFace(parsedFont(), &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
		if err != nil {
			panic(err)
		}
		return f
	}})
	pool := pv.(*sync.Pool)
	face := pool.Get().(font.Face)
	defer pool.Put(face)
	if centre {
		x -= float64(font.MeasureString(face, s)) / 64 / 2
	}
	img := &image.RGBA{Pix: c.Pix, Stride: c.PW * 4, Rect: image.Rect(0, 0, c.PW, c.PH)}
	draw := func(dx, dy float64, col RGB, a float64) {
		u := uint8(a*255 + 0.5)
		d := font.Drawer{Dst: img, Src: image.NewUniform(color.NRGBA{col.R, col.G, col.B, u}), Face: face,
			Dot: fixed.Point26_6{X: fixed.Int26_6((x + dx) * 64), Y: fixed.Int26_6((y + dy) * 64)}}
		d.DrawString(s)
	}
	for _, o := range [8][2]float64{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {-1, -1}, {1, 1}, {-1, 1}, {1, -1}} {
		draw(o[0]*c.k, o[1]*c.k, halo, alpha*0.6)
	}
	draw(0, 0, col, alpha)
}

// Measure returns the width of a label in pixels.
func Measure(s string, size float64) float64 { return float64(len(s)) * size * 0.55 }

// EllipsePoints traces an ellipse with n sides. angle is anticlockwise from
// east; canvas y grows downwards.
func EllipsePoints(x, y, major, minor, angle float64, n int) []Point {
	s, k := math.Sincos(angle)
	out := make([]Point, n+1)
	for i := range out {
		st, ct := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		e, v := major*ct*k-minor*st*s, major*ct*s+minor*st*k
		out[i] = Point{x + e, y - v}
	}
	return out
}

// Fade makes all that is drawn so far fainter: k of its opacity is left.
func (c *Canvas) Fade(k float64) {
	m := uint32(max(0, min(1, k))*256 + 0.5)
	for i := range c.Pix {
		c.Pix[i] = uint8((uint32(c.Pix[i]) * m) >> 8)
	}
}
