package render

import (
	"math"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// The drawn ellipse must be as wide, as tall and tilted as the covariance says.
func TestEllipseOnTheMap(t *testing.T) {
	const level, lon, lat = 24, 10.0, 60.0
	const ee, en, nn = 900 * 900, 300 * 300, 500 * 500 // metres squared
	world := math.Exp2(level)
	cx, cy := geo.MercX(lon)*world, geo.MercY(lat)*world
	v := store.View{Level: level, X0: int64(cx) - 2500, Y0: int64(cy) - 2500, W: 5000, H: 5000}
	c := draw(&Scene{At: at, Scale: 2, Ellipses: []store.Measurement{{T: at, Lon: lon, Lat: lat, EE: ee, EN: en, NN: nn}}}, v)

	left, right, top, bottom := v.W, 0, v.H, 0
	first, last := 0, 0 // rows where the outline reaches furthest east
	for y := range v.H {
		for x := range v.W {
			if px(c, x, y)[3] < 40 {
				continue
			}
			left, top, bottom = min(left, x), min(top, y), max(bottom, y)
			if x > right {
				right, first = x, y
			}
			if x == right {
				last = y
			}
		}
	}
	pixel := 2 * math.Pi * geo.A * math.Cos(lat*geo.Deg) / world // metres
	near := func(what string, got int, metres float64) {
		if want := metres / pixel; math.Abs(float64(got)-want) > 0.01*want+3 {
			t.Errorf("%s: %d pixels, want %.0f", what, got, want)
		}
	}
	near("width", right-left, 2*2*900)
	near("height", bottom-top, 2*2*500)
	// The easternmost point of an ellipse lies en/ee as far north as it is east.
	near("tilt", 2500-(first+last)/2, 2*900*float64(en)/float64(ee))
}
