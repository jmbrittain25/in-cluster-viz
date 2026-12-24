package ingest

import (
	"math"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Whatever arrives, reading it must not crash, and nothing may get through that
// has no valid place. Search for more cases with: go test -fuzz=. ./internal/ingest
func FuzzDecode(f *testing.F) {
	f.Add(`{"t":1735689600000,"type":"air","lon":1.5,"lat":2,"alt":1000,"cov":[1,2,3,4,5,6],"value":3,"sensor":"A"}`)
	f.Add(`{"track":"T1","t":1735689600000,"type":"ground","lon":1,"lat":2,"vel":[1,2,3],"cov":[1,2,3,4,5,6],"projected":[{"t":1735689660000,"lon":1,"lat":2}]}`)
	f.Add("SAT\n1 00005U 58002B   26002.12500000  .00000000  00000-0  00000-0 0  4757\n2 00005  85.0000  10.0000 0010000   0.0000   0.0000 15.20000000413660")
	f.Add(`{"OBJECT_NAME":"A","OBJECT_ID":"2026-001A","EPOCH":"2026-01-01T00:00:00","MEAN_MOTION":15.2,"ECCENTRICITY":0.001,"INCLINATION":85,"RA_OF_ASC_NODE":10,"ARG_OF_PERICENTER":0,"MEAN_ANOMALY":0}`)
	now := time.UnixMilli(1735689700000)
	f.Fuzz(func(t *testing.T, s string) {
		rs := []*kgo.Record{{Value: []byte(s), Timestamp: now}}
		place := func(lon, lat, alt float64) {
			if !(math.Abs(lat) <= 90) || !(math.Abs(lon) <= 360) || math.IsNaN(alt) || math.IsInf(alt, 0) {
				t.Errorf("let through %v, %v, %v", lon, lat, alt)
			}
		}
		for _, m := range decode(wire.TopicMeasurements, rs).meas {
			place(float64(m.Lon), float64(m.Lat), float64(m.Alt))
		}
		for _, k := range decode(wire.TopicTracks, rs).tracks {
			place(k.Lon, k.Lat, float64(k.Alt))
			k.Row()
		}
		for _, e := range decode(wire.TopicOrbits, rs).orbits {
			e.JSON()
			if lon, lat, alt, err := e.Geodetic(now); err == nil {
				place(lon, lat, alt)
			}
		}
	})
}
