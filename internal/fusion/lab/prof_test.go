package lab

import (
	"os"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// TestSpeed runs the whole fusion over the first LAB_HOURS, for profiling.
func TestSpeed(t *testing.T) {
	path := os.Getenv("LAB_RECORDING")
	if path == "" {
		t.Skip("LAB_RECORDING is not set")
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	r.Cut(3 * time.Hour)
	pts := r.Kinematic(nil)
	a := time.Now()
	cfg := fusion.DefaultConfig()
	k := 0
	cfg.Trace = func(p, n, s int) {
		if k++; k%12 == 0 {
			t.Logf("%.0f s: %d pieces, %d nodes, %d streams", time.Since(a).Seconds(), p, n, s)
		}
	}
	e := fusion.NewEngine(cfg, fusion.Trained(), fusion.Physics())
	r.Fuse(t.Context(), e, pts, nil)
	t.Logf("%v (%.0f s)", ScoreIdentity(r.Pairs(Entities(e))), time.Since(a).Seconds())
}
