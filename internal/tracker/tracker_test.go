package tracker

import (
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// A new track is reported within seconds, and then at the usual pace.
func TestReports(t *testing.T) {
	const begin = 1767225600_000 + 7_000 // just after a full two minutes
	tr := New(Defaults())
	var at []int64
	for s := int64(0); s < 300; s++ {
		m := wire.Measurement{T: begin + s*1000, Lon: 10, Lat: 50, Kind: wire.Maritime, Cov: [6]float32{900, 0, 0, 900, 0, 900}}
		for _, r := range tr.Process([]wire.Measurement{m}, m.T) {
			at = append(at, (r.T-begin)/1000)
			if len(r.Projected) != len(tr.cfg.ProjectMinutes) {
				t.Errorf("a report with %d projected states", len(r.Projected))
			}
		}
	}
	if len(at) != 3 || at[0] > 10 || at[1] != 113 || at[2] != 233 {
		t.Errorf("reported at %v s", at)
	}
}
