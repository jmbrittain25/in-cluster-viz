package store

import (
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Between a report and its first projection the uncertainty is what a tracker
// that expects a steady course with some random turning would state itself.
func TestMoveToStatesWhatTheTrackerWould(t *testing.T) {
	const p, cross, vel, noise = 900.0, 36.0, 4.0, 0.5
	exact := func(dt float64) float64 { return p + cross*dt + vel*dt*dt + noise*dt*dt*dt/3 }
	all := func(v float64) geo.Cov3 { return geo.Cov3{v, 0, 0, v, 0, v} }
	t0 := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	report := TrackState{FullState: FullState{T: t0, Cov: all(p)}, Vel: geo.Vec3{100, 0, 0}, VelCov: all(vel), Cross: all(cross)}
	projected := report
	for _, s := range []float64{300, 600} {
		projected.Projected = append(projected.Projected, FullState{T: at(s), Lon: s / 3000, Cov: all(exact(s))})
	}
	for _, s := range []float64{0, 1, 30, 120, 299, 300, 600} {
		x := projected
		x.moveTo(at(s))
		if math.Abs(x.Cov[0]/exact(s)-1) > 1e-6 || math.Abs(x.Lon-s/3000) > 1e-6 {
			t.Errorf("after %v s: %v at %v, want %v at %v", s, x.Cov[0], x.Lon, exact(s), s/3000)
		}
		if !x.T.Equal(t0) {
			t.Errorf("after %v s the report is from %v", s, x.T)
		}
	}
	for _, s := range []float64{400, 450, 500} { // between two projections it is close
		x := projected
		x.moveTo(at(s))
		if math.Abs(x.Cov[0]/exact(s)-1) > 0.02 {
			t.Errorf("after %v s: %v, want about %v", s, x.Cov[0], exact(s))
		}
	}
	x := report // a tracker without projections
	x.moveTo(at(60))
	if want := p + cross*60 + vel*3600; math.Abs(x.Cov[3]-want) > 1e-6 || x.Lon < 0.05 {
		t.Errorf("without projections: %v at %v, want %v", x.Cov[3], x.Lon, want)
	}
	x = projected
	x.moveTo(at(660))
	if x.Cov[0] != exact(600) || x.Lon <= 0.2 {
		t.Errorf("past the last projection: %v at %v", x.Cov[0], x.Lon)
	}
}
