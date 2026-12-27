package imagery

import (
	"math"
)

// cloudField is where clouds are, as a layer at one height.
type cloudField struct {
	edge   float32 // of the noise above which there is cloud
	none   bool
	oe, on float64    // place in the noise
	seen   [2]float64 // from a place on the ground to the cloud before it, as seen
	dark   [2]float64 // and to the cloud between it and the sun
	metres float64    // of one value of the noise
}

func newClouds(s *scene) cloudField {
	r := s.rand(3)
	c := cloudField{none: s.weather.Cloud < 0.02, oe: r.Float64() * 6000, on: r.Float64() * 6000, metres: 9}
	// The noise is normal, so its quantile gives the wanted share.
	c.edge = float32(-math.Sqrt2 * math.Erfinv(2*min(0.995, max(0.005, s.weather.Cloud))-1))
	h := 900 + 1400*r.Float64() // metres
	toward := func(bearing, el float64) [2]float64 {
		sn, cs := math.Sincos(bearing)
		return [2]float64{h / math.Tan(el) * sn, h / math.Tan(el) * cs}
	}
	c.seen, c.dark = toward(s.look.bearing, s.look.elevation), toward(s.sunAz, max(s.sunEl, 0.1))
	return c
}

// thick is how dense cloud is, 0 to 1.
func (c *cloudField) thick(e, n float64) float32 {
	if c.none {
		return 0
	}
	t := shared().fractal
	e, n = (e+c.oe)/c.metres, (n+c.on)/c.metres
	v := t.at(e, n) + 0.06*t.at(e*7, n*7) + 0.03*t.at(n*23, e*23) - c.edge
	v = max(0, min(1, v/0.55+0.3))
	return v * v * (3 - 2*v)
}

// at gives, for a place on the ground, how much cloud covers it in the image and
// how much of the sun is lost to cloud.
func (c *cloudField) at(e, n float64) (under, shade float32) {
	return c.thick(e+c.seen[0], n+c.seen[1]), 0.85 * c.thick(e+c.dark[0], n+c.dark[1])
}

// relief is how much brighter a cloud is at a place for facing the sun there: the
// change of its thickness towards the sun.
func (c *cloudField) relief(e, n float64) float32 {
	const step = 60 // metres
	k := step / math.Hypot(c.dark[0], c.dark[1])
	e, n = (e+c.seen[0]+c.oe)/c.metres, (n+c.seen[1]+c.on)/c.metres
	t := shared().fractal
	d := t.at(e, n) - t.at(e+c.dark[0]*k/c.metres, n+c.dark[1]*k/c.metres) + 0.1*t.at(e*7, n*7)
	return 3 * d / (1 + 1.5*max(d, -d))
}

// share is the part of an image that cloud covers.
func (c *cloudField) share(f *frame) float64 {
	const n = 40
	sum := 0.0
	for y := range n {
		for x := range n {
			u, _ := c.at(f.ground((float64(x)+0.5)/n*float64(f.n), (float64(y)+0.5)/n*float64(f.n)))
			sum += float64(u)
		}
	}
	return sum / (n * n)
}

// expose turns brightness into what the camera records: clouds and haze, the
// blur of its optics, noise, and whole numbers of 11 bits.
func (s *scene) expose(img []float32) []uint16 {
	r := s.rand(4)
	sun := float32(math.Sin(s.sunEl))
	// Operators set the exposure by the height of the sun, with some room above.
	gain := float32(1850 / (math.Sin(s.sunEl)*0.8 + 0.3))
	haze := float32(0.02 + 0.025*r.Float64()) // light scattered by the air, as reflectance
	loss := 1 - 1.5*haze
	n := s.n
	if !s.clouds.none {
		const every = 8
		g := n/every + 2
		under, shade, relief := make([]float32, g*g), make([]float32, g*g), make([]float32, g*g)
		for y := range g {
			for x := range g {
				under[y*g+x], shade[y*g+x] = s.clouds.at(s.ground(float64(x*every), float64(y*every)))
				relief[y*g+x] = s.clouds.relief(s.ground(float64(x*every), float64(y*every)))
			}
		}
		for y := range n {
			gy, v := y/every, float32(y%every)/every
			for x := range n {
				gx, u := x/every, float32(x%every)/every
				i := gy*g + gx
				mix := func(t []float32) float32 {
					return (t[i]*(1-u)+t[i+1]*u)*(1-v) + (t[i+g]*(1-u)+t[i+g+1]*u)*v
				}
				p := &img[y*n+x]
				if d := mix(shade); d > 0 {
					*p *= 1 - d*sun/(sun+skylight)
				}
				if c := mix(under); c > 0 {
					*p = *p*(1-c)*(1-c) + (0.3+0.35*c*c)*(1+0.25*mix(relief))*(sun+skylight)*c
				}
			}
		}
	}
	// The optics, detector and motion together leave about 0.12 of the contrast
	// at the finest pattern that pixels can hold; averaging cells did part of it.
	blur(img, n, 0.58)
	out := make([]uint16, n*n)
	q := quick(s.seed ^ 6)
	z := normals()
	// Detectors along the array differ by a trace.
	column := make([]float32, n)
	for i := range column {
		column[i] = 1 + 0.0015*float32(r.NormFloat64())
	}
	add := haze * (sun + skylight) * gain
	for y := range n {
		for x := range n {
			v := img[y*n+x]*loss*gain*column[x] + add
			// Shot noise and read noise: a signal to noise ratio of about 120 at
			// half of the range.
			v += z[q.next()&0xffff] * float32(math.Sqrt(float64(0.06*v+3)))
			out[y*n+x] = uint16(max(0, min(2047, v+0.5)))
		}
	}
	return out
}

// blur is a Gaussian of a given width in pixels.
func blur(img []float32, n int, sigma float64) {
	var k [3]float32
	sum := 0.0
	for i := range k {
		v := math.Exp(-float64(i*i) / (2 * sigma * sigma))
		k[i] = float32(v)
		sum += v
		if i > 0 {
			sum += v
		}
	}
	for i := range k {
		k[i] /= float32(sum)
	}
	row := make([]float32, n+4)
	for y := range n {
		o := img[y*n:][:n]
		copy(row[2:], o)
		row[0], row[1], row[n+2], row[n+3] = o[0], o[0], o[n-1], o[n-1]
		for x := range o {
			o[x] = k[0]*row[x+2] + k[1]*(row[x+1]+row[x+3]) + k[2]*(row[x]+row[x+4])
		}
	}
	// Down the columns, with the last rows kept as they were.
	a, b := append([]float32{}, img[:n]...), append([]float32{}, img[:n]...)
	for y := range n {
		o := img[y*n:][:n]
		d, e := img[min(y+1, n-1)*n:][:n], img[min(y+2, n-1)*n:][:n]
		for x := range o {
			v := o[x]
			o[x] = k[0]*v + k[1]*(b[x]+d[x]) + k[2]*(a[x]+e[x])
			a[x], b[x] = b[x], v
		}
	}
}
