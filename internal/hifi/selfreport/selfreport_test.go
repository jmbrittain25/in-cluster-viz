package selfreport

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

var start = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

// simulate runs the system and hands over every report with the true state of
// its entity at the moment of measurement.
func simulate(t testing.TB, d time.Duration, f func(hifi.Item, feed.Report, world.State)) *System {
	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, err := world.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(hifi.Env{Seed: 1, Start: start, End: start.Add(d), World: w}, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	num := map[string]int{}
	for i, e := range w.Entities() {
		num[e.ID] = i
	}
	for w.Now().Before(start.Add(d)) {
		err := s.Step(context.Background(), func(it hifi.Item) {
			b, err := it.Data()
			var r feed.Report
			if err != nil || json.Unmarshal(b, &r) != nil {
				t.Fatal("content", err)
			}
			st := w.States()[num[it.Entities[0]]]
			f(it, r, st.After(r.Collected.Sub(w.Now()).Seconds()))
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Step()
	}
	return s
}

// Errors must be as large as stated: the squared error over the stated variance
// is one on average, on each axis.
func TestErrorsAreAsStated(t *testing.T) {
	type sum struct{ e, n, u, k float64 }
	got := map[string]*sum{}
	seen := map[string]bool{}
	s := simulate(t, 6*time.Hour, func(it hifi.Item, r feed.Report, st world.State) {
		lat := r.Available.Sub(r.Collected)
		if r.Collected.Before(start) || lat < 10*time.Second || lat > 24*time.Hour {
			t.Errorf("%s: available %s after it was measured", r.ID, lat)
		}
		if seen[r.ID] {
			t.Errorf("%s twice", r.ID)
		}
		seen[r.ID] = true
		name := r.System + r.AltSource
		if got[name] == nil {
			got[name] = &sum{}
		}
		e, n := geo.Offset(st.Lon, st.Lat, r.Position.Lon, r.Position.Lat)
		c, g := r.Position.ENU(), got[name]
		g.e, g.n, g.u, g.k = g.e+e*e/c[0], g.n+n*n/c[3], g.u+(r.Position.Alt-st.Alt)*(r.Position.Alt-st.Alt)/c[5], g.k+1
	})
	for name, g := range got {
		t.Logf("%s: %.0f reports, %.2f %.2f %.2f", name, g.k, g.e/g.k, g.n/g.k, g.u/g.k)
		for i, v := range []float64{g.e / g.k, g.n / g.k, g.u / g.k} {
			if name == "AIS" && i == 2 {
				continue // the sea is flat here; the stated metre is waves
			}
			if name == "ADS-Bbarometric" && i == 2 {
				continue // one weather system: errors of all aircraft go together
			}
			if g.k > 300 && (v < 0.7 || v > 1.35) {
				t.Errorf("%s: axis %d: squared error is %.2f times what is stated", name, i, v)
			}
		}
	}
	for i, p := range s.Policies() {
		if p != PolicyOf(1, &s.env.World.Entities()[i]) {
			t.Fatal("policies differ")
		}
	}
}

// The worked example of a real message, 8D40621D58C382D690C8AC2863A7 and its
// partner, from "The 1090 Megahertz Riddle" (J. Sun), chapter 5: 52.25720 N,
// 3.91937 E is a place on the even grid.
func TestCompactPosition(t *testing.T) {
	const lat, lon = 6 * (8 + 93000.0/131072), 360.0 / 36 * (51372.0 / 131072)
	if math.Abs(lat-52.2572) > 1e-4 || math.Abs(lon-3.91937) > 1e-4 {
		t.Fatal("example", lon, lat)
	}
	if n := zonesOfLongitude(lat); n != 36 {
		t.Errorf("NL is %v, want 36", n)
	}
	if x, y := cpr(lon+1e-5, lat-1e-5, false, false); math.Abs(x-lon) > 1e-9 || math.Abs(y-lat) > 1e-9 {
		t.Errorf("%v %v is not on the grid at %v %v", x, y, lon, lat)
	}
}

func BenchmarkHour(b *testing.B) {
	for range b.N {
		simulate(b, time.Hour, func(hifi.Item, feed.Report, world.State) {})
	}
}
