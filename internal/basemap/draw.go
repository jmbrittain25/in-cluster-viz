package basemap

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
)

var (
	Water  = raster.Hex(0x10161d)
	landC  = raster.Hex(0x212a33)
	coast  = raster.Hex(0x3b4854)
	border = raster.Hex(0x4c5a67)
	state  = raster.Hex(0x323d48)
	grid   = raster.Hex(0x1c252e)
	label  = raster.Hex(0x8d99a5)
)

// Draw paints the map. x0,y0 is the top-left corner and size the width of the
// canvas, both in mercator unit-square coordinates. x0 may lie outside [0,1).
func Draw(c *raster.Canvas, x0, y0, size float64) {
	w := Get()
	c.Fill(Water)
	s := float64(c.W) / size // pixels per unit
	h := size * float64(c.H) / float64(c.W)
	suffix := ""
	if s > 20000 {
		suffix = "10"
	}
	for shift := math.Floor(x0); shift < x0+size; shift++ {
		vx0 := x0 - shift
		each := func(name string, f func(pts []raster.Point)) {
			pad := 4 / s
			for _, p := range w.Layers[name] {
				if float64(p.MaxX) < vx0-pad || float64(p.MinX) > vx0+size+pad ||
					float64(p.MaxY) < y0-pad || float64(p.MinY) > y0+h+pad {
					continue
				}
				if (float64(p.MaxX)-float64(p.MinX))*s < 0.7 && (float64(p.MaxY)-float64(p.MinY))*s < 0.7 {
					continue
				}
				f(project(p, vx0, y0, s))
			}
		}
		graticule(c, vx0, y0, s)
		var rings [][]raster.Point
		each("land"+suffix, func(p []raster.Point) { rings = append(rings, p) })
		c.Polygon(rings, landC, 1)
		for _, r := range rings {
			c.Line(r, raster.Stroke{Width: 1, Color: coast, Alpha: 0.9})
		}
		rings = nil
		each("lakes"+suffix, func(p []raster.Point) { rings = append(rings, p) })
		c.Polygon(rings, Water, 1)
		if s > 6000 {
			each("states10", func(p []raster.Point) {
				c.Line(p, raster.Stroke{Width: 0.8, Color: state, Alpha: 1})
			})
		}
		each("borders"+suffix, func(p []raster.Point) {
			c.Line(p, raster.Stroke{Width: 1, Color: border, Alpha: 0.8})
		})
		places(c, w, vx0, y0, size, h, s)
	}
}

func project(p Path, x0, y0, s float64) []raster.Point {
	out := make([]raster.Point, 0, len(p.X))
	for i := range p.X {
		q := raster.Point{X: (float64(p.X[i]) - x0) * s, Y: (float64(p.Y[i]) - y0) * s}
		if n := len(out); n > 0 && i < len(p.X)-1 &&
			math.Abs(q.X-out[n-1].X) < 0.5 && math.Abs(q.Y-out[n-1].Y) < 0.5 {
			continue
		}
		out = append(out, q)
	}
	return out
}

func graticule(c *raster.Canvas, x0, y0, s float64) {
	step := 30.0
	if s > 5000 {
		step = 10
	}
	if s > 60000 {
		return
	}
	st := raster.Stroke{Width: 1, Color: grid, Alpha: 1}
	for l := -180.0; l < 180; l += step {
		x := (geo.MercX(l) - x0) * s
		c.Line([]raster.Point{{X: x, Y: 0}, {X: x, Y: float64(c.H)}}, st)
	}
	for l := -80.0; l <= 80; l += step {
		y := (geo.MercY(l) - y0) * s
		c.Line([]raster.Point{{X: -x0 * s, Y: y}, {X: (1 - x0) * s, Y: y}}, st)
	}
}

// places labels towns. Which ones show depends only on scale and position, so
// neighbouring tiles agree and a label can cross a tile edge.
func places(c *raster.Canvas, w *World, x0, y0, size, h, s float64) {
	zoom := math.Log2(s / 256)
	maxRank := int(math.Floor((zoom-2.6)*1.6)) - 1
	if maxRank < 0 {
		return
	}
	const cw, ch = 110, 28 // one label per grid cell, the most prominent
	type key struct{ x, y int }
	taken := map[key]bool{}
	pad := 160 / s
	for _, p := range w.Places {
		if p.Rank > maxRank {
			break
		}
		x, y := geo.MercX(p.Lon), geo.MercY(p.Lat)
		if x < x0-pad*2 || x > x0+size+pad*2 || y < y0-pad || y > y0+h+pad {
			continue
		}
		k := key{int(x * s / cw), int(y * s / ch)}
		if taken[k] || taken[key{k.x + 1, k.y}] || taken[key{k.x - 1, k.y}] {
			continue
		}
		taken[k] = true
		px, py := (x-x0)*s, (y-y0)*s
		c.Disc(px, py, 1.6, label, 0.9)
		c.Text(p.Name, px+5, py+4, 11, label, Water, 0.9, false)
	}
}
