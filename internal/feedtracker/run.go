// Package feedtracker is a basic tracker for the feeds: it watches an input
// prefix, fuses what arrives, and writes one file per track point.
package feedtracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Feeds are the feeds that the tracker reads. It leaves the raw images alone:
// what is in them comes as classification files.
var Feeds = []string{feed.MTI, feed.Signals, feed.Classification, feed.SelfReports}

const (
	version   = 3 // of the tracks: raise it when the same input gives others
	pollEvery = 500 * time.Millisecond
	settle    = 3 * time.Second // real time after which a file has no late neighbours
	quiet     = 10 * time.Second
	saveEvery = 5 * time.Second
	fetches   = 32
	chunk     = 1000 // files in memory at a time, twice
)

// progress is out/tracker.json. The tracker always starts from the first file
// and gives the same points again; those of minutes before Until are stored
// already, so a restart writes only what is newer.
type progress struct {
	Version int       `json:"version"`
	Input   string    `json:"input"`
	Feeds   []string  `json:"feeds"`
	Mode    string    `json:"features,omitempty"` // empty if the tracker compares them itself
	First   string    `json:"first"`              // key of the first file: another one means another run
	Until   time.Time `json:"until"`
	Files   int       `json:"files"`
	Points  int       `json:"points"`
}

var errStartOver = errors.New("the run was started over")

// Run reads new files under in and writes track files under out until ctx ends.
// It uses only the named feeds, which are all of Feeds or some of them.
// mode is one of Modes, and features what StateFeatures needs.
func Run(ctx context.Context, s *objstore.Store, in, out string, feeds []string, mode string, features Features) error {
	if !knownMode(mode) || mode == StateFeatures && features == nil {
		return fmt.Errorf("the tracker can't use features like %q; it knows %s", mode, strings.Join(Modes, ", "))
	}
	said := mode
	if mode == OwnFeatures {
		said = ""
	}
	for _, f := range feeds {
		if !slices.Contains(Feeds, f) {
			return fmt.Errorf("the tracker does not read a feed called %q; it reads %s", f, strings.Join(Feeds, ", "))
		}
	}
	for {
		r := &runner{store: s, in: in, out: out, feeds: feeds, mode: said, features: features}
		err := r.run(ctx)
		if !errors.Is(err, errStartOver) {
			return err
		}
		slog.Info("tracking from the start", "in", in, "why", err)
	}
}

type runner struct {
	store    *objstore.Store
	in, out  string
	feeds    []string
	mode     string
	features Features
	was      progress // what an earlier tracker stored
	now      progress
	saved    []byte // tracker.json as last written
	savedAt  time.Time
	pub      *feed.Publisher
	tr       *Tracker
	waiting  []feed.File
	skipped  int
}

func (r *runner) key() string { return r.out + "/tracker.json" }

func (r *runner) run(ctx context.Context) error {
	b, err := r.store.Get(ctx, r.key())
	if err != nil && !objstore.IsMissing(err) {
		return err
	}
	if err == nil && json.Unmarshal(b, &r.was) == nil && r.was.Version == version && r.was.Input == r.in && slices.Equal(r.was.Feeds, r.feeds) && r.was.Mode == r.mode {
		slog.Info("tracking again up to where the last tracker stopped", "until", r.was.Until, "files", r.was.Files)
	} else if w := r.was; err == nil && w.Version == version && w.Input == r.in && w.Mode != r.mode {
		return fmt.Errorf("%s holds the tracks of a tracker that uses features differently (%q): choose another prefix", r.out, w.Mode)
	} else if err := r.clear(ctx); err != nil {
		return err
	}
	r.tr, r.pub = NewTracker(), feed.NewPublisher(r.store, r.out)
	r.tr.Use(r.mode, r.features)
	r.now = progress{Version: version, Input: r.in, Feeds: r.feeds, Mode: r.mode, Until: r.was.Until}
	w := feed.NewWatcher(r.store, r.in, r.feeds, time.Time{})
	type look struct {
		wall time.Time
		last time.Time // newest file it found
	}
	var looks []look // those that are not settled yet
	news, logged := time.Now(), time.Now()
	finished := true
	for ctx.Err() == nil {
		files, more, err := w.Poll(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			slog.Warn("looking for new files", "err", err)
		}
		ready := time.Time{}
		if n := len(files); n > 0 {
			news, finished = time.Now(), false
			r.waiting = append(r.waiting, files...)
			slices.SortFunc(r.waiting, func(a, b feed.File) int {
				if c := a.Available.Compare(b.Available); c != 0 {
					return c
				}
				if a.ID < b.ID {
					return -1
				}
				return 1
			})
			looks = append(looks, look{news, files[n-1].Available})
			// A minute is complete once a later one was found.
			ready = files[n-1].Available.Truncate(time.Minute).Add(-1)
		}
		// When simulated time is slow, do not wait for the whole minute: the files
		// of a look come in order, but for what was still on its way.
		for len(looks) > 0 && time.Since(looks[0].wall) > settle {
			if looks[0].last.After(ready) {
				ready = looks[0].last
			}
			looks = looks[1:]
		}
		n, _ := slices.BinarySearchFunc(r.waiting, ready, func(f feed.File, t time.Time) int {
			if f.Available.After(t) {
				return 1
			}
			return -1
		})
		if n > 0 {
			err := r.process(ctx, r.waiting[:n])
			if err != nil {
				return err
			}
			r.waiting = slices.Clone(r.waiting[n:])
		}
		if !finished && len(r.waiting) == 0 && time.Since(news) > quiet {
			// Nothing comes any more, so no dwell waits for the rest of itself.
			finished = true
			if err := r.publish(ctx, r.tr.Finish()); err != nil {
				return err
			}
			r.savedAt = time.Time{}
			r.log("no new files")
		}
		if r.now.Files > 0 && time.Since(r.savedAt) > saveEvery {
			if err := r.save(ctx); err != nil {
				return err
			}
		}
		if time.Since(logged) > 30*time.Second && !finished {
			logged = time.Now()
			r.log("tracking")
		}
		if more {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(pollEvery):
		}
	}
	if r.now.Files > 0 {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := r.save(c); err != nil {
			slog.Warn("saving the progress", "err", err)
		}
	}
	return ctx.Err()
}

func (r *runner) log(msg string) {
	confirmed, tentative, still := r.tr.Count()
	slog.Info(msg, "simulated", time.UnixMilli(int64(r.tr.now*1000)).UTC().Format(time.RFC3339), "files", r.now.Files, "skipped", r.skipped,
		"points", r.now.Points, "tracks", confirmed, "tentative", tentative, "still", still, "waiting", len(r.waiting))
}

// clear removes tracks that this tracker cannot go on with.
func (r *runner) clear(ctx context.Context) error {
	r.was = progress{}
	return errors.Join(r.store.RemoveAll(ctx, r.out+"/"+feed.Tracks+"/"), r.store.Remove(ctx, r.key()))
}

// save stores how far the output is complete. If the file it wrote before is
// gone, a person has started the run over, and so does the tracker.
func (r *runner) save(ctx context.Context) error {
	if err := r.pub.Flush(); err != nil {
		return err
	}
	if r.saved != nil {
		b, err := r.store.Get(ctx, r.key())
		switch {
		case objstore.IsMissing(err):
			return errStartOver
		case err != nil:
			slog.Warn("reading the progress", "err", err)
			return nil
		case string(b) != string(r.saved):
			return fmt.Errorf("another tracker writes to %s too", r.out)
		}
	}
	b, err := json.MarshalIndent(r.now, "", " ")
	if err != nil {
		return err
	}
	if err := r.store.Put(ctx, r.key(), b); err != nil {
		slog.Warn("saving the progress", "err", err)
		return nil
	}
	r.saved, r.savedAt = b, time.Now()
	return nil
}

// process reads files in parallel, a chunk ahead, and tracks them in order.
func (r *runner) process(ctx context.Context, files []feed.File) error {
	if r.now.First == "" {
		r.now.First = files[0].Key
		if r.was.First != "" && r.was.First != r.now.First {
			if err := r.clear(ctx); err != nil {
				return err
			}
			return fmt.Errorf("%w: its first file is another one", errStartOver)
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	chunks := make(chan []any, 1)
	g.Go(func() error {
		defer close(chunks)
		for part := range slices.Chunk(files, chunk) {
			values, err := r.fetch(gctx, part)
			if err != nil {
				return err
			}
			select {
			case chunks <- values:
			case <-gctx.Done():
				return gctx.Err()
			}
		}
		return nil
	})
	g.Go(func() error {
		for values := range chunks {
			for _, v := range values {
				if v == nil {
					r.skipped++
					continue
				}
				// Not gctx: uploads go on after this group has ended.
				if err := r.publish(ctx, r.tr.Add(v)); err != nil {
					return err
				}
			}
			r.now.Files += len(values)
			if time.Since(r.savedAt) > saveEvery {
				if err := r.save(gctx); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return g.Wait()
}

// fetch reads and checks files. Broken ones are nil: a sensor that writes
// nonsense must not stop the others.
func (r *runner) fetch(ctx context.Context, files []feed.File) ([]any, error) {
	out := make([]any, len(files))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(fetches)
	for i, f := range files {
		g.Go(func() error {
			var b []byte
			var err error
			for wait := 200 * time.Millisecond; ; wait = min(wait*2, 10*time.Second) {
				if b, err = r.store.Get(gctx, f.Key); err == nil || objstore.IsMissing(err) || gctx.Err() != nil {
					break
				}
				slog.Warn("reading a file; trying again", "key", f.Key, "err", err)
				select {
				case <-time.After(wait):
				case <-gctx.Done():
				}
			}
			if gctx.Err() != nil {
				return gctx.Err()
			}
			var v any
			if err == nil {
				v, err = feed.Decode(f.Feed, b)
			}
			if err == nil {
				err = usable(v, f)
			}
			if err != nil {
				slog.Warn("skipping a file", "key", f.Key, "err", err)
				return nil
			}
			out[i] = v
			return nil
		})
	}
	return out, g.Wait()
}

// usable checks what the filter relies on. The time of availability counts as
// the name of the file says, by which files are ordered.
func usable(v any, f feed.File) error {
	place := func(p *feed.Position) error {
		c := p.ENU()
		sum := p.Lon + p.Lat + p.Alt
		for _, x := range c {
			sum += x
		}
		switch {
		case math.IsNaN(sum) || math.IsInf(sum, 0) || math.Abs(p.Lon) > 180 || math.Abs(p.Lat) > 89:
			return errors.New("no valid position")
		case c[0] < 0 || c[3] < 0 || c[5] < 0 || c[0]*c[3] < c[1]*c[1]*0.999-1 || c[0]+c[3] > 1e12:
			return errors.New("no valid covariance")
		}
		return nil
	}
	var h *feed.Header
	var err error
	switch v := v.(type) {
	case *feed.Detection:
		h, err = &v.Header, place(&v.Position)
		if v.RateSigma < 0 || v.Platform.Pos.Sub(geo.ToECEF(v.Position.Lon, v.Position.Lat, v.Position.Alt)).Norm() < 1 {
			err = errors.New("no valid range rate")
		}
		v.HRR.Profile = slices.DeleteFunc(v.HRR.Profile, func(x float32) bool { return x != x })
	case *feed.Report:
		h, err = &v.Header, place(&v.Position)
		if v.Address == "" {
			err = errors.New("no address")
		}
	case *feed.Classified:
		h, err = &v.Header, place(&v.Position)
	case *feed.Signal:
		h = &v.Header
		if v.Position != nil {
			err = place(v.Position)
		}
	default:
		return errors.New("not a measurement")
	}
	if err != nil {
		return err
	}
	if h.ID == "" || h.Collected.IsZero() || h.Collected.After(f.Available.Add(time.Minute)) {
		return errors.New("no valid id or time")
	}
	h.Available = f.Available
	return nil
}

func (r *runner) publish(ctx context.Context, points []Point) error {
	for i := range points {
		p := &points[i]
		at := time.UnixMilli(p.Issued).UTC()
		r.now.Points++
		if at.Before(r.was.Until) {
			continue // stored before a restart
		}
		if m := at.Truncate(time.Minute); m.After(r.now.Until) {
			r.now.Until = m
		}
		h := feed.Header{ID: p.File, Feed: feed.Tracks, Collected: time.UnixMilli(p.T).UTC(), Available: at}
		if err := r.pub.Put(ctx, h, "json", func() ([]byte, error) { return json.Marshal(&p.TrackPoint) }); err != nil {
			return err
		}
	}
	return nil
}
