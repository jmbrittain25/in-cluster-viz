package ingest

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

func TestDecode(t *testing.T) {
	now := time.Now()
	m := wire.Measurement{T: now.UnixMilli(), Lon: 12.3456789, Lat: -45.5, Alt: 10, Cov: [6]float32{1, 2, 3, 4, 5, 6},
		Kind: wire.Maritime, Value: 7.25, Sensor: `SAT "1"`, Track: "A1"}
	std, _ := json.Marshal(m)
	rec := func(b []byte) *kgo.Record { return &kgo.Record{Value: b, Timestamp: now} }
	far, off := m, m
	far.T += 2 * time.Hour.Milliseconds()
	off.Lat = 95
	b := decode(wire.TopicMeasurements, []*kgo.Record{
		rec(m.AppendJSON(nil)), rec(std), rec([]byte("{")), rec([]byte(`{"t":5,"lon":1,"lat":5}`)), rec(nil), rec(far.AppendJSON(nil)), rec(off.AppendJSON(nil))})
	if b.bad != 5 || len(b.meas) != 2 || b.meas[0] != m || b.meas[1] != m {
		t.Errorf("bad %d, read %+v", b.bad, b.meas)
	}
	b = decode(wire.TopicTracks, []*kgo.Record{
		rec(fmt.Appendf(nil, `{"track":"T1","t":%d,"type":"air","lon":1,"lat":2}`, now.UnixMilli())), rec([]byte(`{"t":5}`))})
	if b.bad != 1 || len(b.tracks) != 1 || b.tracks[0].Issued != now.UnixMilli() || b.tracks[0].Kind != wire.Air {
		t.Errorf("tracks: %+v", b)
	}
}
