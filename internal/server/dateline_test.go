package server

import "testing"

// Areas come from the store with longitudes that run on past 180.
func TestAreaAcrossTheDateLine(t *testing.T) {
	fiji := [][2]float64{{177, -20}, {183, -20}, {183, -15}, {177, -15}}
	for lon, want := range map[float64]bool{178: true, -178: true, 0: false, -170: false, 176: false} {
		if got := inside(fiji, lon, -17); got != want {
			t.Errorf("lon %g: inside is %v", lon, got)
		}
	}
	if x, y := centre(fiji); x != 180 && x != -180 || y != -17.5 {
		t.Errorf("centre is %g, %g", x, y)
	}
}
