package imagery

import (
	"math"
	"slices"
)

// material is what a surface is made of. How it looks to a camera and to a
// radar is in the tables of optical.go and sar.go.
type material uint8

const (
	water material = iota
	foam           // wakes and surf
	grass
	soil
	crop
	scrub
	tree
	asphalt
	concrete
	gravel
	rock
	roof   // of a building
	metal  // roofs, tanks, cranes, containers
	target // vehicles, ships and aircraft
	materials
)

// Profiles: how high a part is across its axis.
const (
	flat   = iota
	tube   // round, as a fuselage or a tank lying down
	gable  // a roof with two sides
	dome   // round about its middle
	decal  // paint: takes the height of what is below
	canopy // tree tops
)

// part is one piece of the scene: a polygon with a height, a material and a
// brightness. Coordinates are local metres, east and north.
type part struct {
	poly    [][2]float64
	profile int
	z0, h   float64 // the top is at z0 plus h times the profile
	// The axis of a tube or gable: d = |(p-o)·n|/w is 0 on it and 1 at the edge.
	o, n  [2]float64
	w     float64
	mat   material
	alb   float32 // reflectance in the visible
	rows  float32 // furrows or courses: strength of stripes along the axis
	only  bool    // paint only where grows is there
	over  material
	solid bool // replaces what is there even if that is higher
	aloft bool // held up in the air with nothing below, such as rotor blades
}

func (p *part) top() float64 {
	if p.profile == decal {
		return 0
	}
	return p.z0 + p.h
}

// canvas is the scene from straight above, a part of an image at a time. Cells
// may be finer than pixels.
type canvas struct {
	w, h   int
	cell   float64 // metres
	z      []float32
	alb    []float32
	mat    []material
	rough  []float32    // of stripes, added to albedo
	te, tn [3]float64   // local metres of a cell's middle: t[0] + t[1]·x + t[2]·y
	pe, pn [2]float64   // unit vectors of x and y, by east and north: x = (e·pe[0] + n·pn[0]) ...
	cross  []crossing   // scratch
	px     [][2]float64 // scratch
}

type crossing struct{ x float64 }

func (c *canvas) reset(f *frame, x0, y0, w, h, fine int) {
	n := w * h
	if cap(c.z) < n {
		c.z, c.alb, c.mat = make([]float32, n), make([]float32, n), make([]material, n)
	}
	c.w, c.h, c.cell = w, h, f.gsd/float64(fine)
	c.z, c.alb, c.mat = c.z[:n], c.alb[:n], c.mat[:n]
	clear(c.z)
	at := func(x, y float64) (float64, float64) {
		return f.ground((float64(x0)+x+0.5)/float64(fine), (float64(y0)+y+0.5)/float64(fine))
	}
	e0, n0 := at(0, 0)
	c.te = [3]float64{e0, f.xe * c.cell, f.ye * c.cell}
	c.tn = [3]float64{n0, f.xn * c.cell, f.yn * c.cell}
	c.pe, c.pn = [2]float64{f.xe, f.ye}, [2]float64{f.xn, f.yn}
}

// place gives the cell of a local position; whole numbers are middles of cells.
func (c *canvas) place(e, n float64) (x, y float64) {
	e, n = e-c.te[0], n-c.tn[0]
	return (e*c.pe[0] + n*c.pn[0]) / c.cell, (e*c.pe[1] + n*c.pn[1]) / c.cell
}

// draw paints a part. Where parts of one thing overlap the highest shows.
func (c *canvas) draw(p *part) {
	px := c.px[:0]
	minY, maxY := math.Inf(1), math.Inf(-1)
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, v := range p.poly {
		x, y := c.place(v[0], v[1])
		px = append(px, [2]float64{x, y})
		minY, maxY, minX, maxX = min(minY, y), max(maxY, y), min(minX, x), max(maxX, x)
	}
	c.px = px
	if maxX < 0 || minX > float64(c.w-1) || maxY < 0 || minY > float64(c.h-1) {
		return
	}
	sh := shared()
	var d0, dx, dy float64
	if p.w > 0 {
		k := 1 / p.w
		d0 = ((c.te[0]-p.o[0])*p.n[0] + (c.tn[0]-p.o[1])*p.n[1]) * k
		dx = (c.te[1]*p.n[0] + c.tn[1]*p.n[1]) * k
		dy = (c.te[2]*p.n[0] + c.tn[2]*p.n[1]) * k
	}
	for y := max(0, int(math.Ceil(minY))); y <= min(c.h-1, int(math.Floor(maxY))); y++ {
		cr := c.cross[:0]
		fy := float64(y)
		for i, a := range px {
			b := px[(i+1)%len(px)]
			if (a[1] <= fy) != (b[1] <= fy) {
				cr = append(cr, crossing{a[0] + (fy-a[1])/(b[1]-a[1])*(b[0]-a[0])})
			}
		}
		c.cross = cr
		slices.SortFunc(cr, func(a, b crossing) int {
			if a.x < b.x {
				return -1
			}
			return 1
		})
		for i := 0; i+1 < len(cr); i += 2 {
			x0, x1 := max(0, int(math.Ceil(cr[i].x))), min(c.w-1, int(math.Floor(cr[i+1].x)))
			if x1 < x0 {
				continue
			}
			row := y * c.w
			zs, as, ms := c.z[row+x0:row+x1+1], c.alb[row+x0:row+x1+1], c.mat[row+x0:row+x1+1]
			d := d0 + dy*fy + dx*float64(x0)
			for j := range zs {
				if p.only && ms[j] != p.over {
					d += dx
					continue
				}
				alb := p.alb
				z := float32(p.z0 + p.h)
				switch p.profile {
				case decal:
					as[j], ms[j] = alb, p.mat
					d += dx
					continue
				case tube:
					z = float32(p.z0 + p.h*math.Sqrt(max(0, 1-d*d)))
				case gable:
					z = float32(p.z0 + p.h*max(0, 1-math.Abs(d)))
				case dome:
					e, n := c.te[0]+c.te[1]*float64(x0+j)+c.te[2]*fy-p.o[0], c.tn[0]+c.tn[1]*float64(x0+j)+c.tn[2]*fy-p.o[1]
					z = float32(p.z0 + p.h*math.Sqrt(max(0, 1-(e*e+n*n)/(p.w*p.w))))
				case canopy:
					e, n := c.te[0]+c.te[1]*float64(x0+j)+c.te[2]*fy, c.tn[0]+c.tn[1]*float64(x0+j)+c.tn[2]*fy
					t := sh.crowns[(int(math.Floor(n*4))&texMask)*texSide+int(math.Floor(e*4))&texMask]
					if t == 0 {
						d += dx
						continue
					}
					z = float32(p.z0+p.h*0.35) + float32(p.h*0.65)*t
				}
				if p.rows > 0 {
					alb *= 1 + p.rows*wave(d)
				}
				d += dx
				if p.solid || z >= zs[j] {
					zs[j], as[j], ms[j] = z, alb, p.mat
				}
			}
		}
	}
}

// wave is a cheap stripe of period 1 about 0.
func wave(d float64) float32 {
	t := d - math.Floor(d)
	return float32(4*math.Abs(t-0.5) - 1)
}
