package world

import (
	"math"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

func TestSurface(t *testing.T) {
	for _, c := range []struct {
		name     string
		lon, lat float64
		water    bool
		lo, hi   float64
	}{
		{"open sea", 30, 34, true, 0, 0},
		{"Mount Olympus", 22.352, 40.085, false, 2200, 2920},
		{"Troodos", 32.864, 34.936, false, 1500, 1955},
		{"Jericho", 35.45, 31.85, false, -420, -200},
		{"Ankara", 32.85, 39.93, false, 800, 1000},
		{"Suez Canal at Ismailia", 32.3420, 30.70, true, 0, 0},
		{"Nile Delta", 31.0, 30.8, false, 1, 15},
	} {
		w, h := IsWater(c.lon, c.lat), Height(c.lon, c.lat)
		if w != c.water || h < c.lo || h > c.hi {
			t.Errorf("%s: water %v height %.0f", c.name, w, h)
		}
	}
}

func TestVisible(t *testing.T) {
	// A place at the foot of Mount Olympus, seen at 10 degrees from either side.
	see := func(lon, lat, az, el float64) bool {
		p := geo.ToECEF(lon, lat, Height(lon, lat)+2)
		m := geo.ENU(lon, lat)
		m = geo.Transpose(m)
		sa, ca := math.Sincos(az * geo.Deg)
		se, ce := math.Sincos(el * geo.Deg)
		return Visible(p, p.Add(geo.Vec3{sa * ce, ca * ce, se}.Mul(&m).Scale(800e3)))
	}
	if see(22.50, 40.09, 270, 8) {
		t.Error("the mountain does not hide the west")
	}
	if !see(22.50, 40.09, 90, 8) || !see(22.50, 40.09, 270, 60) || !see(30, 34, 123, 5) {
		t.Error("a clear view is hidden")
	}
	if see(30, 34, 0, -1) {
		t.Error("seen through the Earth")
	}
}

func BenchmarkVisible(b *testing.B) {
	p := geo.ToECEF(33.5, 38, Height(33.5, 38)+2)
	m := geo.Transpose(geo.ENU(33.5, 38))
	var s [16]geo.Vec3
	for i := range s {
		a := float64(i) / 16 * 2 * math.Pi
		s[i] = p.Add(geo.Vec3{math.Sin(a) * .94, math.Cos(a) * .94, .34}.Mul(&m).Scale(1e6))
	}
	for i := range b.N {
		Visible(p, s[i&15])
	}
}
