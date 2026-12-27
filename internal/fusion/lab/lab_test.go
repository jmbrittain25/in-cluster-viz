package lab

import (
	"maps"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
)

// TestFusionHelps replays a little of a simulated world that nothing was learned
// from. The fusion must do clearly better than the tracker alone, mix entities
// up no more, and give the same answer twice.
func TestFusionHelps(t *testing.T) {
	if testing.Short() {
		t.Skip("takes half a minute")
	}
	cfg, err := run.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Duration, cfg.Seed = 50*time.Minute, 11
	r, err := Record(t.Context(), cfg, func(time.Time, int) {})
	if err != nil {
		t.Fatal(err)
	}
	pts := r.Kinematic(nil)
	fuse := func() *fusion.Engine {
		e := fusion.NewEngine(fusion.DefaultConfig(), fusion.Trained(), fusion.Physics())
		r.Fuse(t.Context(), e, pts, nil)
		return e
	}
	e := fuse()
	was, is := ScoreIdentity(r.Pairs(Sources(pts))), ScoreIdentity(r.Pairs(Entities(e)))
	t.Logf("tracker %v", was)
	t.Logf("fused   %v", is)
	if is.F1 < was.F1+0.03 {
		t.Errorf("identity F1 went from %.3f to %.3f only", was.F1, is.F1)
	}
	if is.Purity < was.Purity-0.02 {
		t.Errorf("purity fell from %.3f to %.3f", was.Purity, is.Purity)
	}
	if !maps.Equal(Entities(e), Entities(fuse())) {
		t.Error("a second run gave another answer")
	}
	g := r.ScoreGate(fusion.Trained())
	t.Logf("gate: %d false alarms, AUC %.4f", g.False, g.AUC)
	if g.AUC < 0.98 {
		t.Errorf("the gate is off: AUC %.3f", g.AUC)
	}
}
