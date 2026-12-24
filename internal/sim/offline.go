package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/tracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Offline runs a whole scenario as fast as it can and writes it to S3 in the
// layout the viz tool loads.
func Offline(ctx context.Context, cfg Config, store *objstore.Store, prefix string) error {
	if cfg.Start.IsZero() {
		cfg.Start = time.Now().UTC().Truncate(time.Hour).Add(-cfg.Duration)
	}
	cfg.Start = cfg.Start.UTC().Truncate(time.Minute)
	put := func(name string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return store.Put(ctx, prefix+"/"+name, b)
	}
	scenario, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := store.Put(ctx, prefix+"/scenario.yaml", scenario); err != nil {
		return err
	}

	w := NewWorld(cfg, cfg.Start)
	k := NewTasker(cfg, cfg.Start)
	if err := put("sensors/sensors.json", w.Sensors()); err != nil {
		return err
	}
	// Up to four files of measurements are in memory at once: one that fills
	// and three on their way. The size keeps that well within the 2 GB that the
	// Kubernetes job may use, also when a busy machine makes uploads slow.
	meas := objstore.NewParquet[wire.MeasurementRow](ctx, store, prefix+"/measurements", 1_000_000, 3)
	tracks := objstore.NewParquet[wire.TrackRow](ctx, store, prefix+"/tracks", 100_000, 2)
	truth := objstore.NewParquet[wire.TruthRow](ctx, store, prefix+"/truth", 1_000_000, 2)

	// The tracker runs beside the world, a few seconds behind it.
	type batch struct {
		ms    []wire.Measurement
		until int64
	}
	work := make(chan batch, 32)
	done := make(chan error, 1)
	go func() {
		tr := tracker.New(cfg.Tracker)
		var failed error
		for b := range work {
			for _, t := range tr.Process(b.ms, b.until) {
				if failed == nil {
					failed = tracks.Write(t.Row())
				}
			}
			rows := make([]wire.MeasurementRow, len(b.ms))
			for i := range b.ms {
				rows[i] = b.ms[i].Row()
			}
			if failed == nil {
				failed = meas.Write(rows...)
			}
		}
		done <- failed
	}()

	secs := int(cfg.Duration.Seconds())
	begun, said := time.Now(), time.Now()
	var fail error
	for i := 0; i <= secs && fail == nil; i++ {
		now := w.Now()
		if i%int(cfg.OrbitUpdate.Seconds()) == 0 {
			fail = put("orbits/"+now.Format("20060102T150405")+".json", w.Orbits())
		}
		if i%900 == 0 {
			if v := k.Plan(now); len(v) > 0 && fail == nil {
				fail = put("tasks/"+now.Format("20060102T150405")+".json", v)
			}
			w.SetTasks(k.Tasks(time.Time{}))
		}
		if i%cfg.TruthSeconds == 0 {
			for _, t := range w.Truth() {
				if fail == nil {
					fail = truth.Write(t.Row())
				}
			}
		}
		if i < secs {
			ms := w.Step()
			work <- batch{ms, w.now * 1000}
		}
		if ctx.Err() != nil {
			fail = ctx.Err()
		}
		if time.Since(said) > 10*time.Second {
			said = time.Now()
			slog.Info("simulating", "at", now.Format(time.RFC3339), "done", fmt.Sprintf("%.0f%%", 100*float64(i)/float64(max(1, secs))),
				"speed", fmt.Sprintf("%.0fx", float64(i)/time.Since(begun).Seconds()))
		}
	}
	close(work)
	for _, err := range []error{<-done, meas.Close(), tracks.Close(), truth.Close()} {
		if fail == nil {
			fail = err
		}
	}
	slog.Info("scenario written", "prefix", prefix, "measurements", meas.Rows(), "tracks", tracks.Rows(), "truth", truth.Rows(),
		"took", time.Since(begun).Round(time.Second))
	return fail
}
