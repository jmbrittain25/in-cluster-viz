package sim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/kafka"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/tracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// loadSensor marks load-test measurements, which the tracker leaves alone.
const loadSensor = "LOAD-"

func producer(ctx context.Context, brokers []string, opts ...kgo.Opt) (*kgo.Client, error) {
	cl, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ProducerLinger(50 * time.Millisecond),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()),
		kgo.MaxBufferedRecords(500_000),
		// A topic that was just made may be unknown for a moment. Orbits go out once in
		// hours, so they must not be given up. kafka.Guard sees when one is gone for good.
		kgo.UnknownTopicRetries(-1),
	}, opts...)...)
	if err != nil {
		return nil, err
	}
	if err := kafka.MakeTopics(ctx, cl); err != nil {
		return nil, err
	}
	return cl, nil
}

func logProduce(_ *kgo.Record, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("produce", "err", err)
	}
}

// send encodes measurements in blocks, one buffer for many records.
func send(ctx context.Context, cl *kgo.Client, ms []wire.Measurement) {
	buf := make([]byte, 0, len(ms)*260)
	for i := range ms {
		at := len(buf)
		buf = ms[i].AppendJSON(buf)
		cl.Produce(ctx, &kgo.Record{Topic: wire.TopicMeasurements, Value: buf[at:len(buf):len(buf)]}, logProduce)
	}
}

// LiveWorld runs the world in real time. Measurements and orbits go to Kafka.
// Truth never does: if asked for, it goes only to S3.
func LiveWorld(ctx context.Context, cfg Config, brokers []string, tasking string, store *objstore.Store, truthPrefix string) error {
	cl, err := producer(ctx, brokers)
	if err != nil {
		return err
	}
	defer cl.Close()
	ctx, stop := kafka.Guard(ctx, cl, wire.TopicMeasurements)
	defer stop()
	start := time.Now().UTC().Truncate(time.Second)
	w := NewWorld(cfg, start)
	// One folder a day, the same as the archive of live data, so that the truth
	// can be loaded with it.
	var truth *objstore.Parquet[wire.TruthRow]
	var folder string
	record := func() error {
		if day := truthPrefix + "/" + w.Now().Format("2006-01-02"); day != folder {
			if truth != nil {
				if err := truth.Close(); err != nil {
					return err
				}
			}
			folder = day
			truth = objstore.NewParquet[wire.TruthRow](ctx, store, day+"/truth/"+start.Format("150405"), 1_000_000, 1)
			b, _ := json.Marshal(w.Sensors())
			if err := store.Put(ctx, day+"/sensors/sensors.json", b); err != nil {
				return err
			}
		}
		for _, t := range w.Truth() {
			if err := truth.Write(t.Row()); err != nil {
				return err
			}
		}
		if w.now%300 == 0 {
			truth.Flush()
		}
		return nil
	}
	defer func() {
		if truth != nil {
			truth.Close()
		}
	}()
	plans := make(chan []wire.Task, 1)
	go pollTasks(ctx, tasking, plans)

	sent, said := 0, time.Now()
	for i := 0; ; i++ {
		if i%int(cfg.OrbitUpdate.Seconds()) == 0 {
			for _, o := range w.Orbits() {
				b, _ := json.Marshal(o)
				cl.Produce(ctx, &kgo.Record{Topic: wire.TopicOrbits, Key: []byte(o.ObjectName), Value: b}, logProduce)
			}
		}
		select {
		case p := <-plans:
			w.SetTasks(p)
		default:
		}
		if store != nil && w.now%int64(cfg.TruthSeconds) == 0 {
			if err := record(); err != nil {
				return err
			}
		}
		if gap := time.Since(w.Now()); gap > catchUp {
			cl.Flush(context.WithoutCancel(ctx))
			return fmt.Errorf("the clock is %s ahead, perhaps after a sleep: start afresh", gap.Round(time.Second))
		}
		ms := w.Step()
		select {
		case <-time.After(time.Until(w.Now())):
		case <-ctx.Done():
			if kafka.Replaced(ctx) {
				return kafka.ErrReplaced
			}
			return cl.Flush(context.WithoutCancel(ctx))
		}
		send(ctx, cl, ms)
		sent += len(ms)
		if d := time.Since(said); d > 30*time.Second {
			slog.Info("world", "measurements_per_second", int(float64(sent)/d.Seconds()), "behind", time.Since(w.Now()).Round(time.Millisecond))
			sent, said = 0, time.Now()
		}
	}
}

// catchUp is the longest gap the simulated world fills in at full speed.
const catchUp = 15 * time.Minute

func pollTasks(ctx context.Context, url string, out chan []wire.Task) {
	for {
		tasks, err := FetchTasks(ctx, url, time.Time{})
		if err != nil {
			slog.Warn("tasking API", "err", err)
		} else {
			select {
			case <-out:
			default:
			}
			out <- tasks
		}
		wait := time.Minute
		if err != nil {
			wait = 3 * time.Second
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

// FetchTasks asks a tasking API for tasks changed after since.
func FetchTasks(ctx context.Context, url string, since time.Time) ([]wire.Task, error) {
	u := url + "/tasks"
	if !since.IsZero() {
		u += "?updated_since=" + since.UTC().Format(time.RFC3339Nano)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	var each []json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<20)).Decode(&each); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	var out []wire.Task
	for _, b := range each { // one that cannot be read must not hold up the others
		var t wire.Task
		if err := json.Unmarshal(b, &t); err != nil {
			slog.Warn("cannot read a task", "err", err)
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// ServeTasker runs the tasking API: GET /tasks[?updated_since=RFC3339].
func ServeTasker(ctx context.Context, cfg Config, addr string) error {
	k := NewTasker(cfg, time.Now().UTC().Truncate(time.Minute))
	k.Plan(time.Now().UTC())
	go func() {
		for {
			select {
			case <-time.After(time.Minute):
				if n := len(k.Plan(time.Now().UTC())); n > 0 {
					slog.Info("plan changed", "tasks", n)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
		var since time.Time
		if s := r.URL.Query().Get("updated_since"); s != "" {
			var err error
			if since, err = time.Parse(time.RFC3339Nano, s); err != nil {
				http.Error(w, "updated_since must be RFC 3339", 400)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(k.Tasks(since))
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	slog.Info("tasking API", "addr", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// LiveTracker consumes measurements and produces track reports. It waits two
// seconds for stragglers, so that it can work in time order.
func LiveTracker(ctx context.Context, cfg Config, brokers []string) error {
	cl, err := producer(ctx, brokers, kgo.ConsumeTopics(wire.TopicMeasurements),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()), kgo.FetchMaxWait(200*time.Millisecond))
	if err != nil {
		return err
	}
	defer cl.Close()
	ctx, stop := kafka.Guard(ctx, cl, wire.TopicMeasurements)
	defer stop()
	if cfg.Tracker.Prefix == "" {
		cfg.Tracker.Prefix = time.Now().UTC().Format("0102-1504-") // new ids after a restart
	}
	tr := tracker.New(cfg.Tracker)
	const wait = 2000
	var pending []wire.Measurement
	var newest, done int64
	said := time.Now()
	for ctx.Err() == nil {
		fs := cl.PollFetches(ctx)
		fs.EachError(func(t string, p int32, err error) {
			if ctx.Err() == nil {
				slog.Error("fetch", "topic", t, "partition", p, "err", err)
			}
		})
		fs.EachRecord(func(r *kgo.Record) {
			var m wire.Measurement
			if json.Unmarshal(r.Value, &m) != nil || m.Check(r.Timestamp) != nil || m.T <= done || strings.HasPrefix(m.Sensor, loadSensor) {
				return
			}
			newest = max(newest, m.T)
			pending = append(pending, m)
		})
		until := newest - wait
		if until <= done || len(pending) == 0 {
			continue
		}
		slices.SortStableFunc(pending, func(a, b wire.Measurement) int { return int(a.T - b.T) })
		n, _ := slices.BinarySearchFunc(pending, until+1, func(m wire.Measurement, t int64) int { return int(m.T - t) })
		for _, t := range tr.Process(pending[:n], until) {
			b, _ := json.Marshal(&t)
			cl.Produce(ctx, &kgo.Record{Topic: wire.TopicTracks, Key: []byte(t.ID), Value: b}, logProduce)
		}
		pending = append([]wire.Measurement(nil), pending[n:]...)
		done = until
		if time.Since(said) > 30*time.Second {
			said = time.Now()
			c, all := tr.Count()
			slog.Info("tracker", "tracks", c, "unconfirmed", all-c, "lag", (time.Duration(time.Now().UnixMilli()-newest) * time.Millisecond).String())
		}
	}
	if kafka.Replaced(ctx) {
		return kafka.ErrReplaced
	}
	return nil
}

// LoadTest sends simple measurements at a fixed rate, to find the viz tool's
// own limits without the satellites or the tracker in the way.
func LoadTest(ctx context.Context, brokers []string, rate int, d time.Duration, objects int) error {
	cl, err := producer(ctx, brokers)
	if err != nil {
		return err
	}
	defer cl.Close()
	type mover struct {
		lon, lat, ve, vn float64
		cov              [6]float32
		kind             wire.Kind
	}
	r := rand.New(rand.NewPCG(5, 5))
	ms := make([]mover, objects)
	for i := range ms {
		m := &ms[i]
		m.lon, m.lat = r.Float64()*360-180, math.Asin(r.Float64()*1.8-0.9)/geo.Deg
		h, s := r.Float64()*2*math.Pi, r.Float64()*250
		m.ve, m.vn, m.kind = s*math.Sin(h), s*math.Cos(h), wire.Kind(1+i%3)
		c := geo.Cov3{4e4 * r.Float64(), 0, 0, 1e4 * r.Float64(), 0, 4e4}
		t := geo.Transpose(geo.ENU(m.lon, m.lat))
		for k, v := range c.Rotate(&t) {
			m.cov[k] = float32(v)
		}
	}
	const tick = 20 * time.Millisecond
	begun := time.Now()
	sent, next := 0, 0
	for time.Since(begun) < d && ctx.Err() == nil {
		due := int(time.Since(begun).Seconds()*float64(rate)) - sent
		now := time.Now().UnixMilli()
		batch := make([]wire.Measurement, 0, due)
		for ; due > 0; due-- {
			m := &ms[next]
			dt := float64(objects) / float64(rate)
			m.lon, m.lat = geo.Step(m.lon, m.lat, m.ve*dt, m.vn*dt)
			if math.Abs(m.lat) > 80 {
				m.vn = -m.vn
			}
			batch = append(batch, wire.Measurement{T: now, Lon: m.lon, Lat: m.lat, Alt: 100, Cov: m.cov, Kind: m.kind,
				Value: 10, Sensor: loadSensor + strconv.Itoa(next%50)})
			next = (next + 1) % objects
		}
		send(ctx, cl, batch)
		sent += len(batch)
		time.Sleep(tick)
	}
	if err := cl.Flush(ctx); err != nil {
		return err
	}
	el := time.Since(begun)
	slog.Info("load test sent", "measurements", sent, "seconds", el.Seconds(), "rate", int(float64(sent)/el.Seconds()))
	return nil
}
