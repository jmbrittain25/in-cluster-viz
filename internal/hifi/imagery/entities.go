package imagery

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// drawEntity gives the shape of an entity from above, by its class, with its
// own sizes and colours. Proportions are typical of the kind.
func drawEntity(b *body, e *world.Entity, speed float64) {
	r := rand.New(rand.NewPCG(uint64(e.Num), 11))
	l, w, h := e.Length, e.Width, e.Height
	switch e.Class.ID {
	case "car", "pickup":
		car(b, r, l, w, h, e.Class.ID == "pickup")
	case "box_truck":
		alb := pick(r, 0.75, 0.7, 0.55, 0.3)
		b.box(l*0.29, l/2, -w*0.46, w*0.46, h*0.68, pick(r, 0.7, 0.3, 0.45, 0.15))
		b.paint(l*0.40, l*0.47, -w*0.40, w*0.40, 0.06) // windscreen
		b.box(-l/2, l*0.26, -w/2, w/2, h, alb)
	case "tractor_trailer":
		b.box(l*0.37, l*0.48, -w*0.48, w*0.48, h*0.86, pick(r, 0.7, 0.35, 0.2, 0.5))
		b.paint(l*0.455, l*0.475, -w*0.42, w*0.42, 0.06)
		b.box(l*0.25, l*0.37, -w*0.25, w*0.25, h*0.28, 0.1)
		switch k := r.IntN(10); {
		case k < 6:
			b.box(-l/2, l*0.32, -w/2, w/2, h, pick(r, 0.8, 0.72, 0.6, 0.4, 0.25))
		case k < 8: // a container on a low frame
			b.box(-l/2, l*0.32, -w*0.45, w*0.45, 1.3, 0.12)
			b.box(-l*0.49, l*0.26, -w*0.48, w*0.48, h*0.98, pick(r, 0.2, 0.35, 0.5, 0.15)).rows = 0
		default: // a tank
			b.round(0, h*0.35, h*0.5, 0.6, [2]float64{-l / 2, w * 0.35}, [2]float64{-l * 0.48, w * 0.48}, [2]float64{l * 0.30, w * 0.48}, [2]float64{l * 0.32, w * 0.35})
		}
	case "bus":
		b.box(-l/2, l/2, -w/2, w/2, h, pick(r, 0.8, 0.65, 0.4))
		b.paint(l*0.47, l*0.5, -w*0.44, w*0.44, 0.06)
		b.box(-l*0.32, -l*0.18, -w*0.3, w*0.3, h*1.07, 0.6)
		b.box(l*0.1, l*0.2, -w*0.25, w*0.25, h*1.05, 0.5)
	case "tracked_vehicle":
		c := pick(r, 0.17, 0.2, 0.23)
		b.box(-l*0.47, l*0.47, -w/2, -w*0.31, h*0.42, c*0.6)
		b.box(-l*0.47, l*0.47, w*0.31, w/2, h*0.42, c*0.6)
		b.slab(h*0.58, c, [2]float64{-l * 0.45, -w * 0.4}, [2]float64{l * 0.36, -w * 0.4}, [2]float64{l * 0.47, -w * 0.25}, [2]float64{l * 0.47, w * 0.25}, [2]float64{l * 0.36, w * 0.4}, [2]float64{-l * 0.45, w * 0.4})
		b.slab(h, c*1.15, [2]float64{-l * 0.2, -w * 0.22}, [2]float64{l * 0.08, -w * 0.25}, [2]float64{l * 0.16, -w * 0.1}, [2]float64{l * 0.16, w * 0.1}, [2]float64{l * 0.08, w * 0.25}, [2]float64{-l * 0.2, w * 0.22})
		b.line(l*0.14, 0, l*0.52, 0, 0.25, h*0.85, c)
	case "radar_vehicle":
		c := pick(r, 0.2, 0.24)
		b.box(l*0.3, l/2, -w*0.48, w*0.48, h*0.62, c)
		b.box(-l*0.1, l*0.27, -w*0.48, w*0.48, h*0.7, c*1.1)
		b.box(-l/2, l*0.27, -w*0.5, w*0.5, h*0.3, c*0.8)
		b.line(-l*0.25, -w*0.95, -l*0.22, w*0.95, 0.9, h, c*1.6)
	case "amphibious_vehicle":
		c := pick(r, 0.2, 0.24)
		b.slab(h*0.72, c, [2]float64{-l / 2, -w * 0.48}, [2]float64{l * 0.32, -w * 0.48}, [2]float64{l / 2, -w * 0.3}, [2]float64{l / 2, w * 0.3}, [2]float64{l * 0.32, w * 0.48}, [2]float64{-l / 2, w * 0.48})
		b.box(-l*0.3, l*0.1, -w*0.3, w*0.3, h*0.85, c*1.15)
		b.disc(l*0.12, w*0.05, w*0.2, h, c*1.3)
	case "container_ship", "bulk_carrier", "tanker", "ferry", "fishing_boat", "patrol_boat", "frigate", "fast_boat":
		ship(b, r, e.Class.ID, l, w, h)
	default:
		aircraft(b, r, e.Class.ID, l, w, h, speed)
	}
}

func pick(r *rand.Rand, v ...float64) float64 { return v[r.IntN(len(v))] * (0.92 + 0.16*r.Float64()) }

func car(b *body, r *rand.Rand, l, w, h float64, bed bool) {
	c := pick(r, 0.75, 0.7, 0.5, 0.28, 0.08, 0.12, 0.35, 0.2)
	b.slab(h*0.6, c, [2]float64{-l / 2, -w * 0.42}, [2]float64{-l * 0.45, -w / 2}, [2]float64{l * 0.40, -w / 2}, [2]float64{l / 2, -w * 0.36},
		[2]float64{l / 2, w * 0.36}, [2]float64{l * 0.40, w / 2}, [2]float64{-l * 0.45, w / 2}, [2]float64{-l / 2, w * 0.42})
	if bed {
		b.box(-l*0.02, l*0.22, -w*0.43, w*0.43, h*0.8, 0.06)
		b.box(0, l*0.16, -w*0.4, w*0.4, h, c)
		b.paint(-l*0.46, -l*0.05, -w*0.38, w*0.38, c*0.35+0.03)
		return
	}
	b.box(-l*0.36, l*0.2, -w*0.42, w*0.42, h*0.8, 0.06)
	b.box(-l*0.24, l*0.08, -w*0.38, w*0.38, h, c)
}

// waterline gives the outline of a ship: a pointed bow and a stern that is square or
// round. fine is where the bow starts to narrow, as a share of the length.
func waterline(l, w, fine, stern float64) [][2]float64 {
	var o [][2]float64
	half := func(x float64) float64 {
		if t := (x - (l/2 - fine*l)) / (fine * l); t > 0 {
			return w / 2 * math.Pow(max(0, 1-t*t), 0.75)
		}
		if t := (-l/2 + 0.08*l - x) / (0.08 * l); t > 0 {
			return w / 2 * (stern + (1-stern)*math.Sqrt(max(0, 1-t*t)))
		}
		return w / 2
	}
	const n = 24
	for i := range n + 1 {
		// More points towards the ends.
		x := -l / 2 * math.Cos(math.Pi*float64(i)/n)
		o = append(o, [2]float64{x, -half(x)})
	}
	for i := n; i >= 0; i-- {
		o = append(o, [2]float64{o[i][0], -o[i][1]})
	}
	return o
}

func ship(b *body, r *rand.Rand, class string, l, w, h float64) {
	switch class {
	case "container_ship":
		deck := h * 0.30
		b.slab(deck, 0.22, waterline(l, w, 0.2, 0.8)...)
		b.box(l*0.36, l*0.45, -w*0.18, w*0.18, deck+2, 0.4)
		bridge := -l * 0.24
		// Bays of containers, 12.2 m long and 2.44 m wide, stacked to different heights.
		const cl, cw = 12.2, 2.44
		for x := -l*0.47 + 1; x+cl < l*0.38; x += cl + 1.6 {
			if x+cl > bridge-1 && x < bridge+15 {
				continue
			}
			width := w * 0.96
			if x > l*0.22 {
				width = w * (0.96 - 2.6*(x+cl-l*0.22)/l)
			}
			rows := int(width / cw)
			full := 2.6 * float64(3+r.IntN(4))
			if r.Float64() < 0.12 {
				full = 0
			}
			for i := range rows {
				tiers := max(0, full-2.6*float64(r.IntN(5)/3))
				if tiers == 0 {
					continue
				}
				y := (float64(i) - float64(rows)/2) * cw
				b.box(x, x+cl, y+0.05, y+cw-0.05, deck+tiers, pick(r, 0.12, 0.18, 0.25, 0.35, 0.55, 0.75, 0.15, 0.3)).mat = metal
			}
		}
		b.box(bridge, bridge+11, -w*0.44, w*0.44, h*0.82, 0.75)
		b.box(bridge+3, bridge+9, -w*0.5, w*0.5, h*0.86, 0.7)
		b.box(bridge+4, bridge+7, -2, 2, h, 0.6)
		b.box(-l*0.33, -l*0.33+8, -4, 4, h*0.85, 0.2)
	case "bulk_carrier":
		deck := h * 0.34
		c := pick(r, 0.2, 0.16, 0.26)
		b.slab(deck, c, waterline(l, w, 0.13, 0.75)...)
		n := 5 + 2*r.IntN(2)
		from, to := -l*0.30, l*0.41
		step := (to - from) / float64(n)
		hatch := pick(r, 0.35, 0.28, 0.42)
		for i := range n {
			x := from + step*float64(i)
			b.box(x+step*0.16, x+step*0.86, -w*0.27, w*0.27, deck+2.2, hatch)
			b.box(x+step*0.505, x+step*0.515, -w*0.27, w*0.27, deck+2.6, hatch*0.5)
			if i > 0 && l < 215 { // cranes between the hatches
				b.disc(x, 0, 1.8, deck+13, 0.6)
				b.line(x, 0, x+step*0.9, w*0.1, 1.1, deck+12, 0.65)
			}
		}
		b.box(-l*0.44, -l*0.34, -w*0.42, w*0.42, h*0.78, 0.75)
		b.box(-l*0.375, -l*0.345, -w*0.49, w*0.49, h*0.84, 0.7)
		b.box(-l*0.45, -l*0.42, -w*0.1, w*0.1, h*0.9, 0.2)
		b.box(-l*0.365, -l*0.36, -0.8, 0.8, h, 0.6)
	case "tanker":
		deck := h * 0.32
		c := pick(r, 0.14, 0.2, 0.26)
		b.slab(deck, c, waterline(l, w, 0.12, 0.75)...)
		b.box(-l*0.32, l*0.42, -1.6, 1.6, deck+2, 0.45)
		b.box(-l*0.32, l*0.42, 2.4, 3, deck+1.5, 0.4)
		for i := -2; i <= 2; i++ { // the pipes across the middle, for loading
			b.box(float64(i)*2.2+l*0.03, float64(i)*2.2+l*0.03+0.9, -w*0.42, w*0.42, deck+2, 0.5)
		}
		for i := range 8 {
			x := -l*0.28 + float64(i)*l*0.085
			b.box(x, x+0.7, -w*0.46, w*0.46, deck+0.9, c*1.5)
			b.disc(x+l*0.04, w*0.25, 1.1, deck+1.2, 0.5)
			b.disc(x+l*0.04, -w*0.25, 1.1, deck+1.2, 0.5)
		}
		b.line(l*0.03, w*0.12, l*0.1, w*0.12, 1, deck+12, 0.6)
		b.box(-l*0.45, -l*0.36, -w*0.4, w*0.4, h*0.75, 0.78)
		b.box(-l*0.385, -l*0.36, -w*0.49, w*0.49, h*0.82, 0.72)
		b.box(-l*0.455, -l*0.43, -w*0.13, w*0.13, h*0.88, 0.25)
		b.box(-l*0.375, -l*0.37, -0.8, 0.8, h, 0.6)
	case "ferry":
		b.slab(h*0.42, 0.7, waterline(l, w, 0.22, 0.95)...)
		b.box(-l*0.40, l*0.29, -w*0.47, w*0.47, h*0.66, 0.75)
		b.box(-l*0.26, l*0.26, -w*0.38, w*0.38, h*0.76, 0.8)
		b.box(-l*0.46, -l*0.40, -w*0.4, w*0.4, h*0.45, 0.3)
		b.box(l*0.2, l*0.25, -w*0.52, w*0.52, h*0.8, 0.7)
		b.box(-l*0.22, -l*0.14, -w*0.14, w*0.14, h*0.95, 0.35) // funnel
		b.box(-l*0.10, l*0.02, -w*0.2, w*0.2, h*0.79, 0.3)
		for i := range 6 { // boats along the sides
			x := -l*0.15 + float64(i)*l*0.055
			b.both(h*0.68, 0.5, [2]float64{x, w * 0.44}, [2]float64{x + l*0.04, w * 0.44}, [2]float64{x + l*0.04, w * 0.5}, [2]float64{x, w * 0.5})
		}
		b.box(l*0.19, l*0.195, -0.6, 0.6, h, 0.6)
	case "fishing_boat":
		c := pick(r, 0.7, 0.35, 0.55)
		b.slab(h*0.22, c, waterline(l, w, 0.4, 0.8)...)
		b.slab(h*0.18, 0.3, scale(waterline(l, w, 0.4, 0.8), 0.86)...).solid = true
		b.box(l*0.06, l*0.26, -w*0.28, w*0.28, h*0.5, 0.75)
		b.box(l*0.12, l*0.22, -w*0.22, w*0.22, h*0.6, 0.7)
		b.line(-l*0.36, -w*0.36, -l*0.36, w*0.36, 0.5, h*0.6, 0.5)
		b.disc(-l*0.22, 0, w*0.16, h*0.3, 0.25)
		b.line(l*0.03, 0, l*0.05, 0, 0.4, h, 0.6)
	case "patrol_boat":
		b.slab(h*0.25, 0.32, waterline(l, w, 0.42, 0.9)...)
		b.box(-l*0.2, l*0.2, -w*0.36, w*0.36, h*0.45, 0.4)
		b.box(0, l*0.15, -w*0.33, w*0.33, h*0.62, 0.42)
		b.box(-l*0.02, l*0.02, -w*0.1, w*0.1, h, 0.35)
		b.disc(l*0.29, 0, w*0.12, h*0.36, 0.38)
		b.line(l*0.29, 0, l*0.36, 0, 0.3, h*0.33, 0.35)
		b.slab(h*0.33, 0.12, [2]float64{-l * 0.42, -w * 0.16}, [2]float64{-l * 0.28, -w * 0.16}, [2]float64{-l * 0.25, 0}, [2]float64{-l * 0.28, w * 0.16}, [2]float64{-l * 0.42, w * 0.16})
	case "frigate":
		b.slab(h*0.2, 0.26, waterline(l, w, 0.42, 0.8)...)
		b.box(-l*0.27, l*0.2, -w*0.44, w*0.44, h*0.36, 0.3)
		b.box(l*0.08, l*0.18, -w*0.38, w*0.38, h*0.55, 0.32)
		b.box(-l*0.26, -l*0.15, -w*0.34, w*0.34, h*0.46, 0.33) // hangar
		b.box(-l*0.07, l*0.0, -w*0.2, w*0.2, h*0.55, 0.22)     // funnel
		b.box(l*0.05, l*0.08, -w*0.12, w*0.12, h*0.95, 0.32)   // mast
		b.box(l*0.06, l*0.07, -w*0.25, w*0.25, h*0.8, 0.32)
		b.disc(l*0.29, 0, w*0.14, h*0.3, 0.32)
		b.line(l*0.29, 0, l*0.34, 0, 0.35, h*0.27, 0.3)
		b.box(l*0.21, l*0.26, -w*0.22, w*0.22, h*0.24, 0.2)
		b.paint(-l*0.46, -l*0.28, -w*0.38, w*0.38, 0.13)
		b.paint(-l*0.375, -l*0.37, -w*0.3, w*0.3, 0.6)
		b.paint(-l*0.44, -l*0.3, -0.3, 0.3, 0.6)
	case "fast_boat":
		b.slab(h*0.4, pick(r, 0.75, 0.4, 0.2), waterline(l, w, 0.5, 0.9)...)
		b.slab(h*0.35, 0.3, scale(waterline(l*0.8, w, 0.5, 0.9), 0.75)...).solid = true
		b.box(-l*0.1, l*0.05, -w*0.2, w*0.2, h, 0.5)
		b.both(h*0.6, 0.08, [2]float64{-l * 0.5, w * 0.08}, [2]float64{-l * 0.42, w * 0.08}, [2]float64{-l * 0.42, w * 0.25}, [2]float64{-l * 0.5, w * 0.25})
	}
}

func scale(p [][2]float64, k float64) [][2]float64 {
	for i := range p {
		p[i][0] *= k
		p[i][1] *= k
	}
	return p
}

// wing is one pair of wings: root and tip chords by their front and back ends.
type wing struct{ rootFront, rootBack, tipFront, tipBack, tip float64 }

func (b *body) wings(z, alb float64, v wing) {
	b.both(z, alb, [2]float64{v.rootFront, 0}, [2]float64{v.tipFront, v.tip}, [2]float64{v.tipBack, v.tip}, [2]float64{v.rootBack, 0})
}

// fuselage: a round body with a blunt nose and a tapered tail; r is half its width.
func (b *body) fuselage(l, r, z0, h, alb, nose, tail float64) {
	b.round(0, z0, h, alb,
		[2]float64{-l / 2, r * 0.12}, [2]float64{-l/2 + l*tail*0.5, r * 0.6}, [2]float64{-l/2 + l*tail, r}, [2]float64{l/2 - l*nose, r},
		[2]float64{l/2 - l*nose*0.5, r * 0.88}, [2]float64{l/2 - l*nose*0.2, r * 0.6}, [2]float64{l / 2, r * 0.1})
}

func aircraft(b *body, r *rand.Rand, class string, l, w, h, speed float64) {
	s := w / 2
	light := pick(r, 0.8, 0.72, 0.78, 0.6)
	grey := pick(r, 0.33, 0.38, 0.3)
	fin := func(x0, x1, z, alb float64) { b.box(x0, x1, -0.012*l, 0.012*l, z, alb) }
	engine := func(x0, x1, y, rad, z0, alb float64) {
		for _, k := range []float64{-1, 1} {
			b.round(k*y, z0, rad*1.6, alb, [2]float64{x0, rad * 0.6}, [2]float64{x0 + (x1-x0)*0.4, rad}, [2]float64{x1, rad})
		}
	}
	prop := func(x, y, rad, z float64) {
		for _, k := range []float64{-1, 1} {
			b.line(x, k*y-rad, x, k*y+rad, 0.3, z, 0.15).aloft = true
			if y == 0 {
				return
			}
		}
	}
	switch class {
	case "airliner", "widebody":
		rad := l * 0.051
		z := l * 0.05
		b.wings(l*0.105, light*0.62, wing{l * 0.16, -l * 0.02, -l * 0.115, -l * 0.155, s})
		b.wings(l*0.105, light*0.6, wing{l * 0.05, -l * 0.075, -l * 0.01, -l * 0.075, s * 0.36}) // the straight back edge near the root
		b.wings(l*0.16, light*0.65, wing{-l * 0.375, -l * 0.465, -l * 0.445, -l * 0.485, s * 0.37})
		engine(l*0.02, l*0.135, s*0.33, l*0.030, l*0.03, light*0.8)
		b.fuselage(l, rad, z, rad*2, light, 0.13, 0.33)
		fin(-l*0.485, -l*0.36, h, pick(r, 0.2, 0.35, 0.6, 0.15))
		b.paint(l*0.455, l*0.47, -rad*0.5, rad*0.5, 0.08)
	case "business_jet":
		rad := l * 0.055
		b.wings(l*0.09, light*0.65, wing{l * 0.06, -l * 0.13, -l * 0.17, -l * 0.23, s})
		engine(-l*0.33, -l*0.19, l*0.095, l*0.032, l*0.09, light*0.7)
		b.fuselage(l, rad, l*0.05, rad*2, light, 0.2, 0.35)
		fin(-l*0.47, -l*0.33, h*0.97, light*0.7)
		b.wings(h, light*0.7, wing{-l * 0.41, -l * 0.48, -l * 0.47, -l * 0.5, s * 0.36})
	case "turboprop", "transport", "seaplane":
		c := light
		if class == "transport" {
			c = grey
		}
		if class == "seaplane" {
			c = pick(r, 0.75, 0.45)
		}
		rad := l * 0.055
		if class == "transport" {
			rad = l * 0.072
		}
		b.fuselage(l, rad, l*0.04, rad*2, c, 0.15, 0.38)
		// High straight wings, narrower towards the tips.
		z := l*0.04 + rad*2.1
		b.wings(z, c*0.75, wing{l * 0.11, -l * 0.0, l * 0.08, l * 0.015, s})
		n := []float64{0.29}
		if class == "transport" {
			n = []float64{0.25, 0.5}
		}
		for _, y := range n {
			engine(-l*0.02, l*0.17, s*y, l*0.024, z-l*0.03, c*0.7)
			if speed < 5 {
				prop(l*0.175, s*y, l*0.07, z)
			}
		}
		fin(-l*0.49, -l*0.36, h, c*0.8)
		tz := h
		if class == "transport" {
			tz = l * 0.2
		}
		b.wings(tz, c*0.75, wing{-l * 0.40, -l * 0.48, -l * 0.43, -l * 0.485, s * 0.33})
		if class == "seaplane" { // floats near the tips
			engine(-l*0.05, l*0.08, s*0.8, l*0.018, 0, c*0.8)
		}
	case "light_aircraft", "drone":
		if class == "drone" {
			b.fuselage(l, l*0.055, l*0.09, l*0.11, grey*1.3, 0.25, 0.4)
			b.wings(l*0.17, grey*1.25, wing{l * 0.07, -l * 0.05, l * 0.03, -l * 0.02, s})
			b.wings(h, grey*1.2, wing{-l * 0.36, -l * 0.45, -l * 0.42, -l * 0.47, l * 0.2})
			b.line(-l*0.49, -l*0.12, -l*0.49, l*0.12, 0.2, l*0.15, 0.2)
			return
		}
		b.fuselage(l, l*0.068, l*0.1, l*0.13, light, 0.2, 0.55)
		b.wings(l*0.25, light*0.95, wing{l * 0.21, l * 0.03, l * 0.2, l * 0.05, s})
		b.wings(l*0.17, light*0.9, wing{-l * 0.36, -l * 0.47, -l * 0.38, -l * 0.47, s * 0.31})
		fin(-l*0.49, -l*0.36, h, light*0.7)
	case "fighter":
		b.wings(l*0.13, grey, wing{l * 0.16, -l * 0.27, -l * 0.17, -l * 0.27, s})
		b.wings(l*0.13, grey*0.95, wing{-l * 0.3, -l * 0.43, -l * 0.42, -l * 0.49, s * 0.62})
		b.round(0, l*0.07, l*0.09, grey, [2]float64{-l * 0.49, l * 0.055}, [2]float64{-l * 0.2, l * 0.075}, [2]float64{l * 0.08, l * 0.07}, [2]float64{l * 0.25, l * 0.04}, [2]float64{l * 0.42, l * 0.02}, [2]float64{l / 2, 0.05})
		b.paint(l*0.2, l*0.3, -l*0.022, l*0.022, 0.07) // canopy
		b.both(h, grey*0.9, [2]float64{-l * 0.42, l * 0.06}, [2]float64{-l * 0.29, l * 0.06}, [2]float64{-l * 0.29, l*0.06 + 0.2}, [2]float64{-l * 0.42, l*0.06 + 0.2})
	case "helicopter":
		c := pick(r, 0.22, 0.3, 0.65)
		b.round(0, h*0.12, h*0.5, c, [2]float64{-l * 0.12, l * 0.03}, [2]float64{-l * 0.05, l * 0.075}, [2]float64{l * 0.2, l * 0.075}, [2]float64{l * 0.31, l * 0.05}, [2]float64{l * 0.35, l * 0.01})
		b.paint(l*0.23, l*0.31, -l*0.05, l*0.05, 0.07)
		b.round(0, h*0.4, h*0.15, c, [2]float64{-l / 2, l * 0.01}, [2]float64{-l * 0.1, l * 0.028})
		b.wings(h*0.5, c, wing{-l * 0.40, -l * 0.45, -l * 0.41, -l * 0.45, l * 0.1})
		b.box(-l*0.5, -l*0.44, -0.1, 0.1, h*0.95, c)
		b.box(-l*0.05, l*0.14, -l*0.04, l*0.04, h*0.85, c*0.9)
		b.disc(l*0.05, 0, 0.5, h, 0.2)
		if speed < 5 { // turning blades cannot be seen
			a := r.Float64() * math.Pi / 2
			for i := range 4 {
				sn, cs := math.Sincos(a + float64(i)*math.Pi/2)
				b.line(l*0.05, 0, l*0.05+s*cs, s*sn, 0.4, h*0.95, 0.14).aloft = true
			}
		}
	}
}
