package render

import (
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// The dot on what really happened is where the track was at the time of the
// projected state, not at the nearest report.
func TestActualDotAtProjectedTime(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	c := raster.New(256, 256)
	f := &frame{c: c, v: store.View{Level: 8, W: 256, H: 256}, world: 256, marked: map[string][]time.Time{"T1": {at.Add(5 * time.Minute)}}}
	f.actual(&Scene{At: at, Actual: []store.Trail{{ID: "T1",
		T:   []int64{at.UnixMilli(), at.Add(10 * time.Minute).UnixMilli()},
		Lon: []float64{-90, 90}, Lat: []float64{0, 0}}}})
	// The line is one pixel wide at y=128, so only the dot reaches 2 above it.
	if c.Pix[(126*256+128)*4+3] == 0 {
		t.Error("no dot halfway")
	}
	for _, x := range []int{70, 100, 150, 185} {
		if c.Pix[(125*256+x)*4+3] != 0 {
			t.Errorf("something drawn off the line at x=%d", x)
		}
	}
}
