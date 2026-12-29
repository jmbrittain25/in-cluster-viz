package geo

import (
	"math"
	"testing"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}

func TestECEFRoundTrip(t *testing.T) {
	for _, p := range [][3]float64{{0, 0, 0}, {-122.4, 37.8, 120}, {179.9, -84, 11000}, {12, 89, 500000}} {
		lon, lat, alt := FromECEF(ToECEF(p[0], p[1], p[2]))
		near(t, "lon", lon, p[0], 1e-9)
		near(t, "lat", lat, p[1], 1e-8)
		near(t, "alt", alt, p[2], 1e-2)
	}
}

// An error that is purely "up" must have no east or north part, wherever it is.
func TestCovarianceRotation(t *testing.T) {
	lon, lat := 33.0, -48.0
	r := ENU(lon, lat)
	up := Vec3{r[2][0], r[2][1], r[2][2]}
	c := Cov3{up[0] * up[0], up[0] * up[1], up[0] * up[2], up[1] * up[1], up[1] * up[2], up[2] * up[2]}
	got := c.Rotate(&r)
	for i, w := range []float64{0, 0, 0, 0, 0, 1} {
		near(t, "cov", got[i], w, 1e-12)
	}
}

func TestEllipse(t *testing.T) {
	// 3:1 ellipse whose long axis points 30 degrees north of east.
	a, b, th := 3.0, 1.0, 30*Deg
	s, c := math.Sincos(th)
	ma, mi, an := Ellipse(a*a*c*c+b*b*s*s, (a*a-b*b)*s*c, a*a*s*s+b*b*c*c)
	near(t, "major", ma, 3, 1e-12)
	near(t, "minor", mi, 1, 1e-12)
	near(t, "angle", an, th, 1e-12)
	near(t, "95%", Scale2D(0.95), 2.4477, 1e-4)
	near(t, "95% of a line", Scale1D(0.95), 1.95996, 1e-4)
}

func TestFootprint(t *testing.T) {
	near(t, "30deg", FootprintAngle(500e3, 30)*meanR/1000, 293, 3)
	near(t, "60deg", FootprintAngle(500e3, 60)*meanR/1000, 1006, 5)
}

func TestStepAndGreatCircle(t *testing.T) {
	lon, lat := Step(179.999, 45, 1000, 500)
	e, n := Offset(179.999, 45, lon, lat)
	near(t, "east", e, 1000, 1e-3)
	near(t, "north", n, 500, 1e-3)
	lo, la, _ := GreatCircle(10, 50, Bearing(10, 50, -70, 40), Distance(10, 50, -70, 40))
	near(t, "gc lon", lo, -70, 1e-6)
	near(t, "gc lat", la, 40, 1e-6)
}

func TestMercator(t *testing.T) {
	near(t, "y", MercLat(MercY(61.5)), 61.5, 1e-9)
	near(t, "edge", MercY(MaxMercLat), 0, 1e-9)
}
