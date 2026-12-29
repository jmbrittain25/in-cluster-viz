package imagery

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

// frame places pixels on the ground. Local metres are east and north of the
// site's centre on a flat plane; over the 1.5 km of an image that is right to
// about a quarter of a metre.
type frame struct {
	lon0, lat0 float64 // of the site
	mLon, mLat float64 // metres in a degree there
	ce, cn     float64 // middle of the image, true, local metres
	n          int     // pixels a side
	gsd        float64
	xe, xn     float64 // unit vector of a row of pixels, to the right
	ye, yn     float64 // of a column, downwards
}

func newFrame(lon0, lat0, ce, cn float64, n int, gsd float64) frame {
	const e2 = 6.69437999014e-3
	s, c := math.Sincos(lat0 * geo.Deg)
	w := math.Sqrt(1 - e2*s*s)
	return frame{lon0: lon0, lat0: lat0, ce: ce, cn: cn, n: n, gsd: gsd,
		mLon: geo.A / w * c * geo.Deg, mLat: geo.A * (1 - e2) / (w * w * w) * geo.Deg,
		xe: 1, yn: -1} // north up, until turned
}

// turn makes the image's columns run along a bearing (radians), away from the
// sensor, as a radar image has them.
func (f *frame) turn(bearing float64) {
	s, c := math.Sincos(bearing)
	f.ye, f.yn = s, c
	// To the right when looking up the column from below: seen from above, the
	// image is not mirrored.
	f.xe, f.xn = -c, s
}

func (f *frame) local(lon, lat float64) (e, n float64) {
	return (lon - f.lon0) * f.mLon, (lat - f.lat0) * f.mLat
}

func (f *frame) lonlat(e, n float64) (lon, lat float64) {
	return f.lon0 + e/f.mLon, f.lat0 + n/f.mLat
}

// pixel is where a place at ground level lies. A whole number is the edge of a
// pixel, not its middle.
func (f *frame) pixel(e, n float64) (x, y float64) {
	e, n = e-f.ce, n-f.cn
	h := float64(f.n) / 2
	return h + (e*f.xe+n*f.xn)/f.gsd, h + (e*f.ye+n*f.yn)/f.gsd
}

func (f *frame) ground(x, y float64) (e, n float64) {
	h := float64(f.n) / 2
	x, y = (x-h)*f.gsd, (y-h)*f.gsd
	return f.ce + x*f.xe + y*f.ye, f.cn + x*f.xn + y*f.yn
}

// affine gives longitude and latitude from pixels, moved by shift metres.
func (f *frame) affine(shift [2]float64) [6]float64 {
	e, n := f.ground(0, 0)
	lon, lat := f.lonlat(e+shift[0], n+shift[1])
	return [6]float64{lon, f.gsd * f.xe / f.mLon, f.gsd * f.ye / f.mLon, lat, f.gsd * f.xn / f.mLat, f.gsd * f.yn / f.mLat}
}

func (f *frame) corners(shift [2]float64) (c [4][2]float64) {
	n := float64(f.n)
	for i, p := range [4][2]float64{{0, 0}, {n, 0}, {n, n}, {0, n}} {
		e, no := f.ground(p[0], p[1])
		c[i][0], c[i][1] = f.lonlat(e+shift[0], no+shift[1])
	}
	return c
}

// look is how a sensor sees a place.
type look struct {
	bearing   float64 // from the place to the sensor, radians
	elevation float64 // of the sensor above the horizon, radians
	offNadir  float64 // degrees
	dist      float64
	pos, vel  geo.Vec3
}

func lookAt(target, pos, vel geo.Vec3) look {
	el, b, d := space.Elevation(target, pos)
	return look{b * geo.Deg, el * geo.Deg, space.OffNadir(target, pos), d, pos, vel}
}

// frameFor is the ground that an image covers.
func (t *task) frame(l look) frame {
	st := t.need.site
	f := newFrame(st.Lon, st.Lat, t.aim[0], t.aim[1], t.sat.Pixels, t.sat.GSD)
	if t.sat.kind == sar {
		f.turn(l.bearing + math.Pi)
	}
	return f
}
