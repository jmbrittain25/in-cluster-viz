// Package render turns query results into pictures.
package render

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Colours. The three domains stay apart for colour-blind viewers on the map's
// dark land and water; icons repeat the distinction by shape.
var (
	KindColor = [4]raster.RGB{
		wire.Unknown:  raster.Hex(0xa3adb8),
		wire.Ground:   raster.Hex(0xe76624),
		wire.Maritime: raster.Hex(0x338ced),
		wire.Air:      raster.Hex(0x00a888),
	}
	Satellite = raster.Hex(0xb9aefc)
	TaskColor = raster.Hex(0xe8b13a)
	Truth     = raster.Hex(0xf06ba3)
	Selected  = raster.Hex(0xffffff)
	Ink       = raster.Hex(0xdfe5ea)
	Halo      = raster.Hex(0x0b0f14)
	Warn      = raster.Hex(0xfbb315) // what a consistency check doubts
)

// Fade is the opacity of each age band, newest first.
var Fade = [4]float64{1, 0.68, 0.43, 0.27}

// Ramp is the scale for counts, ages, uncertainty and values: one hue, from
// near the map's darkness for little to pale for much.
var Ramp = ramp(0x1757ac, 0x2370cd, 0x338ced, 0x6aabf1, 0x9dc8f7, 0xcce3fd, 0xf4f9ff)

func ramp(stops ...uint32) (out [256]raster.RGB) {
	for i := range out {
		f := float64(i) / 255 * float64(len(stops)-1)
		k := min(int(f), len(stops)-2)
		a, b := raster.Hex(stops[k]), raster.Hex(stops[k+1])
		m := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*(f-float64(k)))) }
		out[i] = raster.RGB{R: m(a.R, b.R), G: m(a.G, b.G), B: m(a.B, b.B)}
	}
	return
}

// PointSize is the width in pixels of a measurement dot at a zoom level.
func PointSize(zoom int) int {
	switch {
	case zoom <= 4:
		return 2
	case zoom <= 7:
		return 3
	case zoom <= 10:
		return 4
	}
	return 6
}

type stampPixel struct {
	dx, dy int
	cov    float64
}

func stamp(size int) []stampPixel {
	var out []stampPixel
	r := float64(size) / 2
	lo := -(size / 2)
	for y := lo; y < lo+size; y++ {
		for x := lo; x < lo+size; x++ {
			d := math.Hypot(float64(x-lo)+0.5-r, float64(y-lo)+0.5-r)
			c := math.Max(0, math.Min(1, r+0.35-d))
			if size <= 2 {
				c = 1
			}
			if c > 0.05 {
				out = append(out, stampPixel{x, y, c})
			}
		}
	}
	return out
}

// Pixels paints measurements. ox, oy is where the picture's first pixel lies on
// the canvas, repeat the world's width in canvas pixels (0 for no repeats), and
// mult how many canvas pixels one picture pixel spans.
func Pixels(c *raster.Canvas, p *store.Pixels, mode store.Mode, size, ox, oy, repeat, mult int) {
	st := stamp(size)
	paint := func(i uint32, col raster.RGB, alpha float64) {
		x0, y0 := int(i)%p.Width*mult+ox, int(i)/p.Width*mult+oy
		for ; x0 < c.W+size; x0 += repeat {
			for _, s := range st {
				x, y := x0+s.dx, y0+s.dy
				if x < 0 || y < 0 || x >= c.W || y >= c.H {
					continue
				}
				// Replace instead of blending: overlapping dots of one age must
				// not add up to look newer. Newer dots come later and win.
				a := uint32(alpha*s.cov*255 + 0.5)
				q := c.Pix[(y*c.W+x)*4:][:4:4]
				if a >= uint32(q[3]) {
					q[0], q[1], q[2], q[3] = uint8(uint32(col.R)*a/255), uint8(uint32(col.G)*a/255), uint8(uint32(col.B)*a/255), uint8(a)
				}
			}
			if repeat <= 0 {
				return
			}
		}
	}
	if mode == store.ByType {
		for band := 3; band >= 0; band-- {
			for i, v := range p.V {
				if int(v>>2) == band {
					paint(p.P[i], KindColor[v&3], Fade[band])
				}
			}
		}
		return
	}
	// Paint low values first so that peaks stay visible where dots overlap.
	var order [257]int
	for _, v := range p.V {
		order[int(rank(mode, v))+1]++
	}
	for i := 1; i < 257; i++ {
		order[i] += order[i-1]
	}
	idx := make([]int32, len(p.V))
	for i, v := range p.V {
		r := rank(mode, v)
		idx[order[r]] = int32(i)
		order[r]++
	}
	for _, i := range idx {
		paint(p.P[i], Ramp[rank(mode, p.V[i])], 0.95)
	}
}

// rank is the place of a code on the ramp. New is bright, so ages run backwards.
func rank(mode store.Mode, v uint8) uint8 {
	if mode == store.ByAge {
		return 255 - v
	}
	return v
}
