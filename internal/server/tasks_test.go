package server

import (
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

func TestTaskInView(t *testing.T) {
	const level = 14
	world := float64(int64(1) << level)
	// view covers the given longitudes and latitudes.
	view := func(lon0, lat0, lon1, lat1 float64) store.View {
		x0, y0 := int64(geo.MercX(lon0)*world), int64(geo.MercY(lat1)*world)
		return store.View{Level: level, X0: x0, Y0: y0, W: int(int64(geo.MercX(lon1)*world) - x0), H: int(int64(geo.MercY(lat0)*world) - y0)}
	}
	square := [][2]float64{{0, 0}, {20, 0}, {20, 20}, {0, 20}}
	fiji := [][2]float64{{175, -20}, {185, -20}, {185, -10}, {175, -10}}
	for _, c := range []struct {
		name string
		v    store.View
		poly [][2]float64
		want bool
	}{
		{"corner in view", view(-5, -5, 5, 5), square, true},
		{"view inside the task", view(9, 9, 11, 11), square, true},
		{"only an edge crosses the view", view(-5, 5, 5, 10), square, true},
		{"task runs right through a narrow view", view(5, -10, 10, 30), square, true},
		{"beside the task", view(21, 0, 30, 20), square, false},
		{"near a corner, outside", view(-10, 21, -1, 30), square, false},
		{"one map copy to the right", view(355, 5, 365, 10), square, true},
		{"one map copy to the left", view(-365, 5, -355, 10), square, true},
		{"date line, seen from the west", view(-179, -17, -178, -15), fiji, true},
		{"date line, seen from the east", view(178, -17, 179, -15), fiji, true},
		{"far from the date line", view(-5, -17, 5, -15), fiji, false},
	} {
		if got := taskInView(c.v, c.poly); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
