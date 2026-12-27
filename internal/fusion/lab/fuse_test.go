package lab

import (
	"os"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// TestAblation prints what each kind of evidence brings.
func TestAblation(t *testing.T) {
	path := os.Getenv("LAB_RECORDING")
	if path == "" {
		t.Skip("LAB_RECORDING is not set")
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	pts := r.Kinematic(nil)
	t.Log("tracker alone     ", ScoreIdentity(r.Pairs(Sources(pts))))
	for _, c := range []struct {
		name string
		u    fusion.Uses
	}{
		{"kinematics", fusion.Uses{}},
		{"+ features", fusion.Uses{Features: true}},
		{"+ self reports", fusion.Uses{Features: true, Reports: true}},
		{"+ images", fusion.Uses{Features: true, Reports: true, Images: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := time.Now()
			cfg := fusion.DefaultConfig()
			cfg.Uses = c.u
			e := fusion.NewEngine(cfg, fusion.Trained(), fusion.Physics())
			r.Fuse(t.Context(), e, pts, nil)
			t.Logf("%-18s %v (%.0f s)", c.name, ScoreIdentity(r.Pairs(Entities(e))), time.Since(a).Seconds())
		})
	}
}
