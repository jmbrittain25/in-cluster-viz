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

func TestSkipWhatWasRead(t *testing.T) {
	recs := func(from, to int64) (rs []*kgo.Record) {
		for i := from; i < to; i++ {
			rs = append(rs, &kgo.Record{Offset: i})
		}
		return
	}
	seen := newProgress()
	for _, c := range []struct {
		part     int32
		from, to int64
		want     int
	}{{0, 5, 10, 5}, {0, 5, 10, 0}, {0, 7, 12, 2}, {0, 12, 13, 1}, {1, 5, 10, 5}, {0, 20, 21, 1}} {
		if got := len(seen.skip("m", c.part, recs(c.from, c.to))); got != c.want {
			t.Errorf("partition %d, %d to %d: %d records, want %d", c.part, c.from, c.to, got, c.want)
		}
	}
}

// An archive file is named after the place where its rows begin. The same rows
// must give the same name, and other rows another, even if Kafka has dropped
// old records in the meantime.
func TestPlaceNames(t *testing.T) {
	recs := func(from, to int64) (rs []*kgo.Record) {
		for i := from; i < to; i++ {
			rs = append(rs, &kgo.Record{Offset: i})
		}
		return
	}
	committed := map[string]map[int32]kgo.EpochOffset{"m": {0: {Offset: 100}, 1: {Offset: 40}, 2: {Offset: -1}}}
	a, b, c := newProgress(), newProgress(), newProgress()
	a.skip("m", 0, recs(100, 120))
	b.skip("m", 1, recs(40, 45)) // read again after a crash, in another order
	b.skip("m", 0, recs(100, 150))
	c.skip("m", 0, recs(130, 150)) // 100 to 129 are gone
	if x, y := a.startAfter(committed), b.startAfter(committed); x != 140 || y != 140 {
		t.Errorf("the same rows start at %d and %d", x, y)
	}
	if x := c.startAfter(committed); x != 170 {
		t.Errorf("later rows start at %d", x)
	}
}
