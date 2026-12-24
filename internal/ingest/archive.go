package ingest

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/akhenakh/sgp4"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// filled is how many measurements make the archiver finish its files early. It
// writes files only just before it commits its place in Kafka: a crash with
// files already written would record their contents twice.
const filled = 2_000_000

// Archive records live data to S3 as it arrives, one folder a day, in the
// layout that offline datasets load from. It has its own place in Kafka and
// moves on only once files are safely stored.
func Archive(ctx context.Context, cfg Config, obj *objstore.Store, prefix string, every time.Duration) error {
	cl, err := consumer(cfg.Brokers, "viz-archive")
	if err != nil {
		return err
	}
	defer cl.CloseAllowingRebalance()

	type day struct {
		meas   *objstore.Parquet[wire.MeasurementRow]
		tracks *objstore.Parquet[wire.TrackRow]
	}
	days := map[string]*day{}
	orbits := map[string]sgp4.OMM{} // newest of each satellite
	plans := map[string]wire.Task{}
	incoming := make(chan []wire.Task, 16)
	go tasks(ctx, cfg.TaskingURL, func(ts []wire.Task) error { incoming <- ts; return nil })

	put := func(key string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return retry(ctx, "archiving "+key, func() error { return obj.Put(ctx, key, b) })
	}
	run := time.Now().UTC().Format("150405")
	folder := func(t time.Time) string { return prefix + "/" + t.UTC().Format("2006-01-02") }
	open := func(at time.Time) (*day, error) {
		k := folder(at)
		if d := days[k]; d != nil {
			return d, nil
		}
		// Start each day with everything known so far, so that it stands alone.
		d := &day{meas: objstore.NewParquet[wire.MeasurementRow](ctx, obj, k+"/measurements/"+run, 2*filled, 2),
			tracks: objstore.NewParquet[wire.TrackRow](ctx, obj, k+"/tracks/"+run, filled, 1)}
		days[k] = d
		if len(orbits) > 0 {
			all := make([]sgp4.OMM, 0, len(orbits))
			for _, o := range orbits {
				all = append(all, o)
			}
			if err := put(k+"/orbits/start-"+run+".json", all); err != nil {
				return nil, err
			}
		}
		if len(plans) > 0 {
			all := make([]wire.Task, 0, len(plans))
			for _, t := range plans {
				all = append(all, t)
			}
			if err := put(k+"/tasks/start-"+run+".json", all); err != nil {
				return nil, err
			}
		}
		return d, nil
	}

	flush := func() error {
		for k, d := range days {
			for _, err := range []error{d.meas.Close(), d.tracks.Close()} {
				if err != nil {
					return err // restart from the last committed place
				}
			}
			if k != folder(time.Now()) && d.meas.Rows()+d.tracks.Rows() > 0 {
				slog.Info("archived day", "prefix", k, "measurements", d.meas.Rows())
				delete(days, k)
			}
		}
		return cl.CommitUncommittedOffsets(ctx)
	}
	last := time.Now()
	held := 0
	for {
		b, ok := read(ctx, cl, 250_000)
		if !ok {
			return nil // what is not committed is read again next time
		}
		held += len(b.meas)
		for i := range b.meas {
			d, err := open(time.UnixMilli(b.meas[i].T))
			if err != nil {
				return err
			}
			if err := d.meas.Write(b.meas[i].Row()); err != nil {
				return err
			}
		}
		for i := range b.tracks {
			d, err := open(time.UnixMilli(b.tracks[i].T))
			if err != nil {
				return err
			}
			if err := d.tracks.Write(b.tracks[i].Row()); err != nil {
				return err
			}
		}
		if len(b.orbits) > 0 {
			var os []sgp4.OMM
			for _, e := range b.orbits {
				orbits[e.Sat] = e.OMM
				os = append(os, e.OMM)
			}
			now := time.Now().UTC()
			if err := put(folder(now)+"/orbits/"+now.Format("150405.000")+".json", os); err != nil {
				return err
			}
		}
		select {
		case ts := <-incoming:
			for _, t := range ts {
				plans[t.ID] = t
			}
			now := time.Now().UTC()
			if err := put(folder(now)+"/tasks/"+now.Format("150405.000")+".json", ts); err != nil {
				return err
			}
		default:
		}
		if time.Since(last) >= every || held >= filled {
			if err := flush(); err != nil {
				return err
			}
			cl.AllowRebalance()
			last, held = time.Now(), 0
		}
	}
}
