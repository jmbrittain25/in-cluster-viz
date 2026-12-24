package ingest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/akhenakh/sgp4"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/kafka"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// filled is how many measurements make the archiver finish its files early.
const filled = 6_000_000

// Archive records live data to S3 as it arrives, one folder a day, in the
// layout that offline datasets load from. It has its own place in Kafka and
// moves on only once files are safely stored. A file is named after the place
// where its rows begin: after a crash between storing and moving on, the same
// rows go to the same name again instead of being recorded twice.
func Archive(ctx context.Context, cfg Config, obj *objstore.Store, prefix string, every time.Duration) error {
	cl, err := consumer(cfg.Brokers, "viz-archive")
	if err != nil {
		return err
	}
	defer cl.CloseAllowingRebalance()
	ctx, stop := kafka.Guard(ctx, cl, wire.TopicMeasurements)
	defer stop()

	type day struct {
		meas   *objstore.File[wire.MeasurementRow]
		tracks *objstore.File[wire.TrackRow]
	}
	topic, err := topicID(ctx, cl)
	if err != nil {
		return nil // stopped while waiting for Kafka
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
	started := map[string]bool{} // days that have their opening files
	folder := func(t time.Time) string { return prefix + "/" + t.UTC().Format("2006-01-02") }
	open := func(at time.Time) (*day, error) {
		k := folder(at)
		if d := days[k]; d != nil {
			return d, nil
		}
		// Start each day with everything known so far, so that it stands alone.
		d := &day{meas: objstore.NewFile[wire.MeasurementRow](), tracks: objstore.NewFile[wire.TrackRow]()}
		days[k] = d
		if started[k] {
			return d, nil
		}
		started[k] = true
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

	save := func(ctx context.Context) error {
		name := fmt.Sprintf("/%s-%015d.parquet", topic, place(cl))
		for k, d := range days {
			for _, err := range []error{d.meas.Save(ctx, obj, k+"/measurements"+name), d.tracks.Save(ctx, obj, k+"/tracks"+name)} {
				if err != nil {
					return err // restart from the last committed place
				}
			}
			slog.Info("archived", "prefix", k, "measurements", d.meas.Rows(), "tracks", d.tracks.Rows())
		}
		clear(days)
		return nil
	}
	last := time.Now()
	held := 0
	for {
		b, ok := read(ctx, cl, 250_000)
		if kafka.Replaced(ctx) {
			// Kafka no longer has what was read, so this is the last chance to
			// store it.
			return errors.Join(kafka.ErrReplaced, save(context.WithoutCancel(ctx)))
		}
		if !ok {
			return nil // what is not committed is read again next time
		}
		held += len(b.meas)
		for _, part := range byDay(b.meas, func(m *wire.Measurement) int64 { return m.T }) {
			d, err := open(time.UnixMilli(part[0].T))
			if err != nil {
				return err
			}
			rows := make([]wire.MeasurementRow, len(part))
			for i := range part {
				rows[i] = part[i].Row()
			}
			if err := d.meas.Write(rows); err != nil {
				return err
			}
		}
		for _, part := range byDay(b.tracks, func(t *wire.Track) int64 { return t.T }) {
			d, err := open(time.UnixMilli(part[0].T))
			if err != nil {
				return err
			}
			rows := make([]wire.TrackRow, len(part))
			for i := range part {
				rows[i] = part[i].Row()
			}
			if err := d.tracks.Write(rows); err != nil {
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
			if err := save(ctx); err != nil {
				return err
			}
			if err := cl.CommitUncommittedOffsets(ctx); err != nil {
				return err
			}
			cl.AllowRebalance()
			last, held = time.Now(), 0
		}
	}
}

// topicID tells one life of the measurements topic from the next, whose places
// start from zero again.
func topicID(ctx context.Context, cl *kgo.Client) (id string, err error) {
	err = retry(ctx, "looking up the topic", func() error {
		ts, err := kadm.NewClient(cl).ListTopics(ctx, wire.TopicMeasurements)
		if err != nil {
			return err
		}
		t := ts[wire.TopicMeasurements]
		id = hex.EncodeToString(t.ID[:4])
		return t.Err
	})
	return id, err
}

// place is how many records the group had moved past at its last commit.
func place(cl *kgo.Client) (n int64) {
	for _, parts := range cl.CommittedOffsets() {
		for _, o := range parts {
			n += max(0, o.Offset)
		}
	}
	return n
}

// byDay splits rows into runs of the same UTC day.
func byDay[T any](rows []T, at func(*T) int64) (out [][]T) {
	const day = 86_400_000
	from := 0
	for i := range rows {
		if i > from && at(&rows[i])/day != at(&rows[from])/day {
			out = append(out, rows[from:i])
			from = i
		}
	}
	if from < len(rows) {
		out = append(out, rows[from:])
	}
	return out
}
