package store

import (
	"context"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// InsertMeasurements writes live measurements, with their covariance still in
// Earth-fixed axes; the database rotates it.
func (s *Store) InsertMeasurements(ctx context.Context, dataset string, ms []wire.Measurement, received time.Time) error {
	if len(ms) == 0 {
		return nil
	}
	var (
		ds, kind, sensor, track = new(proto.ColStr).LowCardinality(), new(proto.ColStr).LowCardinality(), new(proto.ColStr).LowCardinality(), new(proto.ColStr).LowCardinality()
		t                       = new(proto.ColDateTime64).WithPrecision(proto.PrecisionMilli).WithLocation(time.UTC)
		recv                    = new(proto.ColDateTime64).WithPrecision(proto.PrecisionMilli).WithLocation(time.UTC)
		lon, lat                proto.ColFloat64
		alt, value              proto.ColFloat32
		cov                     [6]proto.ColFloat32
		local                   proto.ColBool
	)
	for i := range ms {
		m := &ms[i]
		ds.Append(dataset)
		t.Append(time.UnixMilli(m.T))
		recv.Append(received)
		lon.Append(m.Lon)
		lat.Append(m.Lat)
		alt.Append(m.Alt)
		for k := range cov {
			cov[k].Append(m.Cov[k])
		}
		local.Append(false)
		kind.Append(m.Kind.String())
		value.Append(m.Value)
		sensor.Append(m.Sensor)
		track.Append(m.Track)
	}
	in := proto.Input{{Name: "dataset", Data: ds}, {Name: "t", Data: t}, {Name: "t_recv", Data: recv}, {Name: "lon", Data: &lon}, {Name: "lat", Data: &lat}, {Name: "alt", Data: &alt},
		{Name: "xx", Data: &cov[0]}, {Name: "xy", Data: &cov[1]}, {Name: "xz", Data: &cov[2]}, {Name: "yy", Data: &cov[3]}, {Name: "yz", Data: &cov[4]}, {Name: "zz", Data: &cov[5]},
		{Name: "local", Data: &local}, {Name: "kind", Data: kind}, {Name: "value", Data: &value}, {Name: "sensor", Data: sensor}, {Name: "track", Data: track}}
	return s.fast.Do(ctx, ch.Query{Body: in.Into("measurements_in"), Input: in})
}

// InsertTracks writes tracker reports.
func (s *Store) InsertTracks(ctx context.Context, dataset string, ts []wire.Track) error {
	if len(ts) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, `INSERT INTO tracks_in (dataset, track, t, issued, kind, lon, lat, alt, vel, cov, proj_t, proj_lon, proj_lat, proj_alt, proj_cov)`)
	if err != nil {
		return err
	}
	for i := range ts {
		r := ts[i].Row()
		pt := make([]time.Time, len(r.ProjT))
		for k, v := range r.ProjT {
			pt[k] = time.UnixMilli(v)
		}
		if err := b.Append(dataset, r.Track, time.UnixMilli(r.T), time.UnixMilli(r.Issued), r.Kind, r.Lon, r.Lat, r.Alt, r.Vel, r.Cov,
			pt, r.ProjLon, r.ProjLat, r.ProjAlt, r.ProjCov); err != nil {
			return err
		}
	}
	return b.Send()
}

// LiveExtent refreshes the dataset entry for live data.
func (s *Store) LiveExtent(ctx context.Context) error {
	d := Dataset{Name: Live, Status: "live", From: time.Now(), To: time.Now(), Created: time.Unix(1, 0)}
	if err := s.Extent(ctx, &d); err != nil {
		return err
	}
	// Days go as a whole, so part of the oldest one is still there.
	if from := time.Now().Add(-s.keep).UTC(); d.From.Before(from) && d.To.After(from) {
		d.From = from
	}
	if d.Measurements == 0 && d.Tracks == 0 {
		d.From, d.To = time.Now().Truncate(time.Minute), time.Now()
	}
	return s.SaveDataset(ctx, d)
}
