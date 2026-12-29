package fusion

import (
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// glint is a detection with a strength only.
func glint(rcs, bearing float64) *feed.Detection {
	d := &feed.Detection{Mode: "maritime", RCS: rcs, RCSSigma: 1, Grazing: 40, LookBearing: bearing}
	d.Collected = time.Unix(1e9, 0)
	d.Position = feed.FromENU(25, 33.5, 0, geo.Cov3{2500, 0, 0, 2500, 0, 9})
	lon, lat := geo.Step(25, 33.5, -3e5, 4e5)
	d.Platform.Pos = geo.ToECEF(lon, lat, 5e5)
	return d
}

func TestTrackState(t *testing.T) {
	f := NewTrackFeatures(Trained(), Physics())
	fill := func(rcs float64, n int) *trackState {
		s := f.New().(*trackState)
		for i := range n {
			s.Take(glint(rcs, float64(40*i%360)), 0, 0.1)
		}
		return s
	}
	big, small := fill(45, 6), fill(8, 6)
	if a, b := big.Compare(glint(45, 20), 0, 0.1), big.Compare(glint(8, 20), 0, 0.1); a <= 0 || b >= 0 {
		t.Errorf("a big ship scores %.2f for its like and %.2f for a boat", a, b)
	}
	if a, b := big.Alike(fill(45, 3)), big.Alike(small); a <= 0 || b >= 0 {
		t.Errorf("a big ship scores %.2f with its like and %.2f with a boat", a, b)
	}
	if f.New().Compare(glint(45, 20), 0, 0.1) != 0 {
		t.Error("a state that has seen nothing has an opinion")
	}
	_, a, _ := big.Say()
	_, b, _ := small.Say()
	if a < 2*b {
		t.Errorf("lengths of %.0f and %.0f m", a, b)
	}
	was := big.evidence()
	big.Compare(glint(8, 20), 0, 0.1)
	for i, v := range big.evidence() {
		if math.Abs(v-was[i]) > 1e-12 {
			t.Fatal("a comparison changed the state")
		}
	}
	n := len(big.sides)
	big.Join(small)
	if big.places != 12 || len(big.sides) < n {
		t.Error("a join lost looks")
	}
}
