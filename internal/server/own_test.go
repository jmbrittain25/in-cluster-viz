package server

import (
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

func TestOwnProjections(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	block := []store.Projection{{T: at.Add(-time.Minute)}, {T: at}, {T: at.Add(time.Minute), Lon: 5}, {T: at.Add(-2 * time.Minute)}, {T: at.Add(-time.Minute), Lon: 7}}
	ts := []store.Track{{Projected: block[:3]}, {Projected: block[3:]}, {}}
	size := own(ts, at)
	if a, b := ts[0].Projected, ts[1].Projected; len(a) != 1 || a[0].Lon != 5 || len(b) != 1 || b[0].Lon != 7 || len(ts[2].Projected) != 0 {
		t.Errorf("kept %v and %v", a, b)
	}
	if &ts[0].Projected[0] == &block[2] {
		t.Error("still holds on to the block")
	}
	if size < 100 {
		t.Errorf("counted %d bytes for two projections", size)
	}
}
