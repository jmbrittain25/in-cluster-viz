// Package ingest moves live data from its sources into the store, and records
// it to S3 for later replay.
package ingest

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/akhenakh/sgp4"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/kafka"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/sim"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type Config struct {
	Brokers    []string
	TaskingURL string
	HalfFOVDeg float64 // for satellites, which do not report it themselves
}

func consumer(brokers []string, group string) (*kgo.Client, error) {
	return kgo.NewClient(
		kgo.SeedBrokers(brokers...), kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(wire.TopicMeasurements, wire.TopicTracks, wire.TopicOrbits),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
		kgo.FetchMaxWait(250*time.Millisecond), kgo.FetchMaxBytes(64<<20), kgo.FetchMaxPartitionBytes(8<<20),
		kgo.UnknownTopicRetries(-1),
		// After a crash, take over from the old process within ten seconds.
		kgo.SessionTimeout(10*time.Second), kgo.HeartbeatInterval(2*time.Second),
	)
}

// batch is what one round of reading produced.
type batch struct {
	meas   []wire.Measurement
	tracks []wire.Track
	orbits []*orbit.Elements
	bad    int
	why    error // the last reason to reject a message
}

// read polls until it has enough or a second has passed.
func read(ctx context.Context, cl *kgo.Client, enough int, seen *progress) (*batch, bool) {
	b := &batch{}
	deadline := time.Now().Add(time.Second)
	for {
		pctx, cancel := context.WithDeadline(ctx, deadline)
		fs := cl.PollRecords(pctx, enough)
		cancel()
		if fs.IsClientClosed() || ctx.Err() != nil {
			return b, false
		}
		fs.EachError(func(t string, p int32, err error) {
			if err != context.DeadlineExceeded {
				slog.Warn("reading Kafka", "topic", t, "partition", p, "err", err)
			}
		})
		var mu sync.Mutex
		var wg sync.WaitGroup
		fs.EachPartition(func(p kgo.FetchTopicPartition) {
			rs := seen.skip(p.Topic, p.Partition, p.Records)
			if len(rs) == 0 {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				o := decode(p.Topic, rs)
				mu.Lock()
				b.meas = append(b.meas, o.meas...)
				b.tracks = append(b.tracks, o.tracks...)
				b.orbits = append(b.orbits, o.orbits...)
				b.bad += o.bad
				if o.why != nil {
					b.why = o.why
				}
				mu.Unlock()
			}()
		})
		wg.Wait()
		if len(b.meas) >= enough || !time.Now().Before(deadline) {
			return b, true
		}
	}
}

func decode(topic string, rs []*kgo.Record) (b batch) {
	reject := func(err error) {
		b.bad++
		b.why = err
	}
	for _, r := range rs {
		switch topic {
		case wire.TopicMeasurements:
			var m wire.Measurement
			if err := json.Unmarshal(r.Value, &m); err != nil {
				reject(err)
			} else if err := m.Check(r.Timestamp); err != nil {
				reject(err)
			} else {
				b.meas = append(b.meas, m)
			}
		case wire.TopicTracks:
			var t wire.Track
			if err := json.Unmarshal(r.Value, &t); err != nil {
				reject(err)
			} else if err := t.Check(r.Timestamp); err != nil {
				reject(err)
			} else {
				if t.Issued == 0 {
					t.Issued = t.T
				}
				b.tracks = append(b.tracks, t)
			}
		case wire.TopicOrbits:
			omms, err := orbit.Parse(r.Value)
			if err != nil {
				reject(err)
			}
			for _, o := range omms {
				if e, err := element(o, r.Timestamp); err != nil {
					reject(err)
				} else {
					b.orbits = append(b.orbits, e)
				}
			}
		}
	}
	return
}

func element(o sgp4.OMM, at time.Time) (*orbit.Elements, error) { return orbit.FromOMM(o, at) }

// linger returns a context that lasts a while longer than ctx, to finish what
// was begun: a batch that is stored must also be marked as read, or the next
// reader stores it again.
func linger(ctx context.Context, more time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	context.AfterFunc(ctx, func() { time.AfterFunc(more, cancel) })
	return out, cancel
}

// retry keeps trying until f works or ctx ends. Kafka holds the data meanwhile.
func retry(ctx context.Context, what string, f func() error) error {
	for wait := time.Second; ; wait = min(2*wait, 30*time.Second) {
		err := f()
		if err == nil || ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Error(what, "err", err, "retry_in", wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Run feeds the live dataset. Offsets are committed only after the rows are
// stored, so a crash repeats at most the last batch and loses nothing.
func Run(ctx context.Context, cfg Config, st *store.Store) (err error) {
	cl, err := consumer(cfg.Brokers, "viz-ingest")
	if err != nil {
		return err
	}
	defer cl.CloseAllowingRebalance()
	ctx, stop := kafka.Guard(ctx, cl, wire.TopicMeasurements)
	defer stop()
	defer func() {
		if err == nil && kafka.Replaced(ctx) {
			err = kafka.ErrReplaced
		}
	}()
	if err := retry(ctx, "live dataset", func() error { return st.LiveExtent(ctx) }); err != nil {
		return nil
	}
	go tasks(ctx, cfg.TaskingURL, func(ts []wire.Task) error { return st.SaveTasks(ctx, store.Live, ts) })
	go func() {
		var expired time.Time
		for ctx.Err() == nil {
			if time.Since(expired) > time.Hour {
				if err := st.Expire(ctx); err != nil && ctx.Err() == nil {
					slog.Error("removing old live data", "err", err)
				}
				expired = time.Now()
			}
			select {
			case <-time.After(15 * time.Second):
				if err := st.LiveExtent(ctx); err != nil && ctx.Err() == nil {
					slog.Error("live dataset", "err", err)
				}
			case <-ctx.Done():
			}
		}
	}()
	work, end := linger(ctx, 8*time.Second)
	defer end()
	seen := newProgress()
	said, rows, bad := time.Now(), 0, 0
	var busy time.Duration
	for {
		b, ok := read(ctx, cl, 250_000, seen)
		if !ok {
			return nil
		}
		begun := time.Now()
		if err := retry(work, "storing measurements", func() error { return st.InsertMeasurements(work, store.Live, b.meas, begun) }); err != nil {
			return nil
		}
		if err := retry(work, "storing tracks", func() error { return st.InsertTracks(work, store.Live, b.tracks) }); err != nil {
			return nil
		}
		if len(b.orbits) > 0 {
			if err := retry(work, "storing orbits", func() error {
				var os []store.Orbit
				var ss []wire.Sensor
				for _, e := range b.orbits {
					os = append(os, store.Orbit{Sat: e.Sat, OMM: e.JSON(), Epoch: e.Epoch, Received: e.Received})
					ss = append(ss, wire.Sensor{Satellite: e.Sat, HalfFOVDeg: cfg.HalfFOVDeg})
				}
				if err := st.SaveSensors(work, store.Live, ss, true); err != nil {
					return err
				}
				return st.SaveOrbits(work, store.Live, os)
			}); err != nil {
				return nil
			}
		}
		if err := cl.CommitUncommittedOffsets(work); err != nil {
			slog.Warn("committing offsets", "err", err)
		}
		cl.AllowRebalance()
		busy += time.Since(begun)
		rows += len(b.meas)
		if bad == 0 && b.bad > 0 {
			slog.Warn("rejected messages that cannot be right", "count", b.bad, "for_example", b.why)
		}
		bad += b.bad
		if d := time.Since(said); d > 30*time.Second {
			if len(b.meas) == 0 {
				// The client retries for ever without a word.
				pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := cl.Ping(pctx); err != nil && ctx.Err() == nil {
					slog.Warn("Kafka does not answer", "err", err)
				}
				cancel()
			}
			lag := time.Duration(0)
			if n := len(b.meas); n > 0 {
				lag = time.Since(time.UnixMilli(b.meas[n-1].T)).Round(time.Millisecond)
			}
			slog.Info("ingest", "measurements_per_second", int(float64(rows)/d.Seconds()), "busy", int(100*busy.Seconds()/d.Seconds()), "lag", lag.String(), "rejected", bad)
			said, rows, bad, busy = time.Now(), 0, 0, 0
		}
	}
}

// tasks polls the tasking service and passes on what changed.
func tasks(ctx context.Context, url string, save func([]wire.Task) error) {
	if url == "" {
		return
	}
	seen := plan{}
	said, when := "", time.Time{} // the last complaint, to not repeat it all day
	for ctx.Err() == nil {
		wait := 15 * time.Second
		ts, err := sim.FetchTasks(ctx, url, seen.since)
		if err == nil {
			changed := seen.changed(ts, time.Now())
			if len(changed) > 0 {
				err = save(changed)
			}
			if err == nil {
				seen.keep(ts, time.Now())
			}
		}
		switch {
		case err != nil:
			if ctx.Err() == nil && (said != err.Error() || time.Since(when) > 10*time.Minute) {
				slog.Warn("tasking service", "err", err)
				said, when = err.Error(), time.Now()
			}
			wait = 5 * time.Second
		case said != "":
			slog.Info("tasking service answers again")
			said = ""
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}

// ahead is how far the tasking service's clock may run ahead of ours.
const ahead = 5 * time.Minute

// plan remembers what the tasking service said, so that one that always sends
// everything, or does not say when a task changed, works as well.
type plan struct {
	since time.Time
	tasks map[string]wire.Task
}

// changed returns the tasks that are new or different, leaving out those with
// mistakes. One bad task must not hold up the others.
func (p *plan) changed(ts []wire.Task, now time.Time) (out []wire.Task) {
	for _, t := range ts {
		if old, ok := p.tasks[t.ID]; ok && reflect.DeepEqual(old, t) {
			continue
		}
		if t.Updated.IsZero() || t.Updated.After(now.Add(ahead)) {
			t.Updated = now
		}
		if err := t.Check(); err != nil {
			slog.Warn("left out a task", "id", t.ID, "why", err)
			continue
		}
		out = append(out, t)
	}
	return
}

func (p *plan) keep(ts []wire.Task, now time.Time) {
	if len(p.tasks) > 100_000 || p.tasks == nil {
		p.tasks = map[string]wire.Task{}
	}
	for _, t := range ts {
		p.tasks[t.ID] = t
		// A time far ahead is a mistake that would hide every later change.
		if t.Updated.After(p.since) && !t.Updated.After(now.Add(ahead)) {
			p.since = t.Updated
		}
	}
}
