package sim

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/tracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func small() Config {
	c := Defaults()
	c.Ground, c.Maritime, c.Air = 400, 300, 300
	return c
}

func start(c Config) *World {
	w := NewWorld(c, t0)
	w.Orbits()
	w.SetTasks(NewTasker(c, t0).Plan(t0))
	return w
}

func TestRepeatable(t *testing.T) {
	a, b := start(small()), start(small())
	for i := 0; i < 30; i++ {
		if !slices.Equal(a.Step(), b.Step()) {
			t.Fatalf("second %d differs between two runs with one seed", i)
		}
	}
}

// The tracker must follow objects closely, and its stated uncertainty must
// match its real errors.
func TestTrackerFollowsTruth(t *testing.T) {
	c := small()
	c.FalseAlarms = 0
	w := start(c)
	tr := tracker.New(c.Tracker)
	var reports []wire.Track
	truth := map[int64][]wire.Truth{}
	n := 0
	for i := 0; i < 3600; i++ {
		if i%60 == 0 {
			truth[w.now*1000] = w.Truth()
		}
		ms := w.Step()
		n += len(ms)
		reports = append(reports, tr.Process(ms, w.now*1000)...)
	}
	t.Logf("%.0f measurements a second", float64(n)/3600)
	in, all := 0, 0
	var errs []float64
	for _, r := range reports {
		best := math.Inf(1)
		var bt wire.Truth
		for _, g := range truth[r.T] {
			if g.Kind == r.Kind {
				if d := geo.Distance(r.Lon, r.Lat, g.Lon, g.Lat); d < best {
					best, bt = d, g
				}
			}
		}
		if best > 20e3 {
			continue
		}
		errs = append(errs, best)
		e, nn := geo.Offset(r.Lon, r.Lat, bt.Lon, bt.Lat)
		rot := geo.ENU(r.Lon, r.Lat)
		p := geo.Cov3{float64(r.Cov[0]), float64(r.Cov[1]), float64(r.Cov[2]), float64(r.Cov[6]), float64(r.Cov[7]), float64(r.Cov[11])}.Rotate(&rot)
		det := p[0]*p[3] - p[1]*p[1]
		if m := (e*e*p[3] - 2*e*nn*p[1] + nn*nn*p[0]) / det; m < 5.99 {
			in++
		}
		all++
	}
	slices.Sort(errs)
	med, share := errs[len(errs)/2], float64(in)/float64(all)
	t.Logf("%d reports, median error %.0f m, 95%% error %.0f m, %.1f%% inside the 95%% ellipse", all, med, errs[len(errs)*95/100], share*100)
	if med > 150 || share < 0.85 {
		t.Error("tracker is worse than expected")
	}
}

func BenchmarkSecond(b *testing.B) {
	c := Defaults()
	w := start(c)
	tr := tracker.New(c.Tracker)
	n := 0
	var tt time.Duration
	for b.Loop() {
		ms := w.Step()
		n += len(ms)
		s := time.Now()
		tr.Process(ms, w.now*1000)
		tt += time.Since(s)
	}
	b.ReportMetric(float64(n)/float64(b.N), "meas/s")
	b.ReportMetric(float64(tt.Nanoseconds())/float64(n), "trackns/meas")
}
