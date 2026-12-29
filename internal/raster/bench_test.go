package raster

import "testing"

// What a world view of predictions asks for: thousands of short dashed lines.
func BenchmarkDashedLines(b *testing.B) {
	c := New(1920, 1080)
	st := Stroke{Width: 1.1, Color: RGB{1, 2, 3}, Alpha: 0.85, Dash: []float64{4, 3}}
	for b.Loop() {
		for i := range 5000 {
			x, y := float64(i*37%1900), float64(i*91%1060)
			c.Line([]Point{{x, y}, {x + 20, y + 13}, {x + 45, y + 20}}, st)
		}
	}
}
