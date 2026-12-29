package basemap

import "testing"

func TestLandMask(t *testing.T) {
	w := Get()
	for _, c := range []struct {
		name     string
		lon, lat float64
		land     bool
	}{
		{"Kansas", -98, 38.5, true}, {"mid Atlantic", -40, 30, false}, {"Sahara", 10, 25, true},
		{"Pacific", 179.9, 0, false}, {"Siberia", 100, 65, true}, {"Caspian", 51, 41, false},
		{"south pole", 0, -89, true}, {"north pole", 0, 89, false}, {"Lake Superior", -87.5, 47.7, false},
	} {
		if got := w.IsLand(c.lon, c.lat); got != c.land {
			t.Errorf("%s: land=%v", c.name, got)
		}
	}
	if len(w.Places) < 5000 || w.Places[0].Name == "" {
		t.Errorf("places: %d", len(w.Places))
	}
}
