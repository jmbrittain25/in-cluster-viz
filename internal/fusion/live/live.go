// Package live runs the fusion beside a tracker: it watches the folder that the
// sensors write to and the one that the tracker writes to, and writes what it
// finds under a prefix of its own. It never writes where the others do.
//
//	<out>/tracks/...    newest state of each entity, in the format of track files
//	<out>/entities/...  every version of what the memory holds of an entity
//	<out>/flags/...     for each detection, how likely it is a false alarm
//	<out>/memory/       the newest version of each entity
//	<out>/fusion.json   how far it is
package live

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Folders under the output prefix.
const (
	Entities = "entities"
	Flags    = "flags"
	Memory   = "memory"
)

const (
	version   = 1 // of the results: raise it when the same input gives others
	pollEvery = 500 * time.Millisecond
	settle    = 3 * time.Second  // real time after which a file has no late neighbours
	patience  = 20 * time.Second // real time to wait for a tracker that is behind
	quiet     = 10 * time.Second
	chunk     = 1000
)

// Options of a run.
type Options struct {
	In     string // prefix of the measurements
	Tracks string // prefix of the tracker's output
	Out    string
	Feeds  []string
	Config fusion.Config
	Model  *fusion.Learned
	Libs   fusion.Libraries
}

// Progress is fusion.json. Like the tracker, the fusion starts from the first
// file after a restart and comes to the same results; what is stored already is
// not written again.
type Progress struct {
	Version  int       `json:"version"`
	Input    string    `json:"input"`
	Tracks   string    `json:"tracks"`
	Model    string    `json:"model"` // sum of the learned numbers and settings
	First    string    `json:"first"`
	Until    time.Time `json:"until"`
	Files    int       `json:"files"`
	Points   int       `json:"track_points_read"`
	Entities int       `json:"entities"`
	Records  int       `json:"records"`
	Flagged  int       `json:"flagged"`
	Idle     bool      `json:"idle"` // everything is fused and nothing new comes
}

var errOver = errors.New("the run was started over")

// ErrOther says that the output prefix holds the results of something else. They
// are what was believed at the time, so the fusion never removes them.
var ErrOther = errors.New("earlier results are kept, so give another output prefix")

// Run works until ctx ends.
func Run(ctx context.Context, s *objstore.Store, o Options) error {
	if o.Out == o.In || o.Out == o.Tracks {
		return fmt.Errorf("the fusion needs an output prefix of its own, not %s", o.Out)
	}
	b, err := json.Marshal([]any{o.Model, o.Feeds, o.Config.Every, o.Config.Cut, o.Config.Draws, o.Config.Uses, o.Config.Seed, o.Config.Forget})
	if err != nil {
		return err
	}
	model := fmt.Sprintf("%x", sha256.Sum256(b))[:12]
	for {
		r := &runner{Options: o, store: s, model: model}
		err := r.run(ctx)
		if !errors.Is(err, errOver) {
			return err
		}
		slog.Info("fusing from the start", "why", err)
	}
}

// source is one of the two prefixes, with the files that wait for their turn.
type source struct {
	w       *feed.Watcher
	waiting []feed.File
	looks   []look
	ready   time.Time // everything up to here has been found
	news    time.Time // real time of the last find
}

type look struct {
	wall time.Time
	last time.Time
}

// poll looks for new files.
func (s *source) poll(ctx context.Context) (more bool) {
	files, more, err := s.w.Poll(ctx)
	if err != nil && ctx.Err() == nil {
		slog.Warn("looking for new files", "err", err)
	}
	if n := len(files); n > 0 {
		s.news = time.Now()
		s.waiting = append(s.waiting, files...)
		s.looks = append(s.looks, look{s.news, files[n-1].Available})
		// A minute is complete once a later one was found.
		if t := files[n-1].Available.Truncate(time.Minute).Add(-1); t.After(s.ready) {
			s.ready = t
		}
	}
	for len(s.looks) > 0 && time.Since(s.looks[0].wall) > settle {
		if s.looks[0].last.After(s.ready) {
			s.ready = s.looks[0].last
		}
		s.looks = s.looks[1:]
	}
	return more
}

type runner struct {
	Options
	model   string
	store   *objstore.Store
	was     Progress
	now     Progress
	saved   []byte
	savedAt time.Time
	pub     *feed.Publisher
	engine  *fusion.Engine
	flags   []fusion.Verdict
	minute  time.Time // of the flags
	err     error     // of a round
	ctx     context.Context
	memory  *errgroup.Group
}

func (r *runner) key() string { return r.Out + "/fusion.json" }

func (r *runner) run(ctx context.Context) error {
	r.ctx = ctx
	b, err := r.store.Get(ctx, r.key())
	if err != nil && !objstore.IsMissing(err) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(b, &r.was); err != nil {
			return fmt.Errorf("%s: %w", r.key(), err)
		}
		if w := r.was; w.Version != version || w.Input != r.In || w.Tracks != r.Tracks || w.Model != r.model {
			return fmt.Errorf("%s has results of another version, input or model: %w", r.Out, ErrOther)
		}
	} else if err := r.empty(ctx); err != nil {
		return err
	}
	r.now = Progress{Version: version, Input: r.In, Tracks: r.Tracks, Model: r.model, Until: r.was.Until}
	r.pub = feed.NewPublisher(r.store, r.Out)
	r.memory = new(errgroup.Group)
	r.memory.SetLimit(16)
	cfg := r.Config
	cfg.Count = true
	cfg.Told = r.tell
	r.engine = fusion.NewEngine(cfg, r.Model, r.Libs)
	in := &source{w: feed.NewWatcher(r.store, r.In, r.Feeds, time.Time{}), news: time.Now()}
	tracks := &source{w: feed.NewWatcher(r.store, r.Tracks, []string{feed.Tracks}, time.Time{}), news: time.Now()}
	finished, logged := true, time.Now()
	for ctx.Err() == nil {
		more := in.poll(ctx)
		more = tracks.poll(ctx) || more
		// The tracker is quick, but it comes after the sensors. Wait for it, unless
		// it has said nothing for long.
		until := in.ready
		if tracks.ready.Before(until) && time.Since(tracks.news) < patience {
			until = tracks.ready
		}
		n, err := r.take(ctx, in, tracks, until)
		if err != nil {
			return err
		}
		if n > 0 {
			finished, r.now.Idle = false, false
		}
		idle := len(in.waiting) == 0 && len(tracks.waiting) == 0 && time.Since(in.news) > quiet && time.Since(tracks.news) > quiet
		if idle && !finished {
			finished, r.now.Idle = true, true
			r.engine.Round()
			if err := r.flushFlags(); err != nil {
				return err
			}
			r.savedAt = time.Time{}
			r.log("no new files")
		}
		if r.now.Files > 0 && time.Since(r.savedAt) > 5*time.Second {
			if err := r.save(ctx); err != nil {
				return err
			}
		}
		if time.Since(logged) > 30*time.Second && !finished {
			logged = time.Now()
			r.log("fusing")
		}
		if more || n > 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(pollEvery):
		}
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if r.now.Files > 0 {
		if err := r.save(c); err != nil {
			slog.Warn("saving the progress", "err", err)
		}
	}
	return ctx.Err()
}

func (r *runner) log(msg string) {
	slog.Info(msg, "simulated", r.now.Until.Format(time.RFC3339), "files", r.now.Files, "track points", r.now.Points,
		"entities", r.now.Entities, "records", r.now.Records, "flagged", r.now.Flagged)
}

// empty makes sure that there are no results of which nothing says whose they are.
func (r *runner) empty(ctx context.Context) error {
	for _, f := range []string{feed.Tracks, Entities, Flags} {
		days, err := r.store.Folders(ctx, r.Out+"/"+f+"/")
		if err != nil {
			return err
		}
		if len(days) > 0 {
			return fmt.Errorf("%s has results but no fusion.json: %w", r.Out, ErrOther)
		}
	}
	return nil
}

func (r *runner) save(ctx context.Context) error {
	if err := errors.Join(r.pub.Flush(), r.memory.Wait()); err != nil {
		return err
	}
	if r.saved != nil {
		b, err := r.store.Get(ctx, r.key())
		switch {
		case objstore.IsMissing(err):
			return errOver
		case err != nil:
			slog.Warn("reading the progress", "err", err)
			return nil
		case string(b) != string(r.saved):
			return fmt.Errorf("another fusion writes to %s too", r.Out)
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

// take fuses the files of both sources up to a time, in the order in which they
// became available.
func (r *runner) take(ctx context.Context, in, tracks *source, until time.Time) (int, error) {
	var files []feed.File
	for _, s := range []*source{in, tracks} {
		var left []feed.File
		for _, f := range s.waiting {
			if f.Available.After(until) {
				left = append(left, f)
			} else {
				files = append(files, f)
			}
		}
		s.waiting = left
	}
	if len(files) == 0 {
		return 0, nil
	}
	slices.SortFunc(files, func(a, b feed.File) int {
		if c := a.Available.Compare(b.Available); c != 0 {
			return c
		}
		if (a.Feed == feed.Tracks) != (b.Feed == feed.Tracks) {
			if a.Feed == feed.Tracks {
				return 1 // what the tracker made of a detection comes after it
			}
			return -1
		}
		return strings.Compare(a.ID, b.ID)
	})
	if r.now.First == "" {
		r.now.First = files[0].Key
		if r.was.First != "" && r.was.First != r.now.First {
			return 0, fmt.Errorf("%s has results of a run that began with another file: %w", r.Out, ErrOther)
		}
		// Say whose results these are before there are any.
		if err := r.save(ctx); err != nil {
			return 0, err
		}
	}
	for part := range slices.Chunk(files, chunk) {
		values, err := r.fetch(ctx, part)
		if err != nil {
			return 0, err
		}
		for i, v := range values {
			if v == nil {
				continue
			}
			r.engine.Advance(float64(part[i].Available.UnixMilli()) / 1000)
			switch v := v.(type) {
			case *feed.TrackPoint:
				r.now.Points++
			case *feed.Detection:
				if err := r.flag(v); err != nil {
					return 0, err
				}
			}
			r.engine.Add(v)
			if r.err != nil {
				return 0, r.err
			}
		}
		r.now.Files += len(part)
		if t := part[len(part)-1].Available.Truncate(time.Minute); t.After(r.now.Until) {
			r.now.Until = t
		}
		if time.Since(r.savedAt) > 5*time.Second {
			if err := r.save(ctx); err != nil {
				return 0, err
			}
		}
	}
	return len(files), nil
}

// fetch reads files, each kind in its own way.
func (r *runner) fetch(ctx context.Context, files []feed.File) ([]any, error) {
	out := make([]any, len(files))
	var ms []feed.File
	var at []int
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(32)
	for i, f := range files {
		if f.Feed != feed.Tracks {
			ms, at = append(ms, f), append(at, i)
			continue
		}
		g.Go(func() error {
			b, err := r.store.Get(gctx, f.Key)
			if err != nil && !objstore.IsMissing(err) {
				return err
			}
			p := new(feed.TrackPoint)
			if err == nil {
				err = json.Unmarshal(b, p)
			}
			if err != nil {
				slog.Warn("skipping a track file", "key", f.Key, "err", err)
				return nil
			}
			out[i] = p
			return nil
		})
	}
	vs, err := feedtracker.Fetch(ctx, r.store, ms)
	if err := errors.Join(err, g.Wait()); err != nil {
		return nil, err
	}
	for i, v := range vs {
		out[at[i]] = v
	}
	return out, nil
}

// put writes one result, unless it was stored before a restart.
func (r *runner) put(folder, id string, at time.Time, v any) error {
	if at.Before(r.was.Until) {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.pub.Put(r.ctx, feed.Header{ID: id, Feed: folder, Available: at}, "json", func() ([]byte, error) { return b, nil })
}

// FlagFile holds the verdicts on all detections of one minute.
type FlagFile struct {
	Minute   time.Time        `json:"minute"`
	Verdicts []fusion.Verdict `json:"verdicts"`
}

func (r *runner) flag(d *feed.Detection) error {
	if m := d.Available.UTC().Truncate(time.Minute); !m.Equal(r.minute) {
		if err := r.flushFlags(); err != nil {
			return err
		}
		r.minute = m
	}
	v := r.Model.Judge(d)
	if len(v.Flags) > 0 {
		r.now.Flagged++
	}
	r.flags = append(r.flags, v)
	return nil
}

func (r *runner) flushFlags() error {
	if len(r.flags) == 0 {
		return nil
	}
	f := FlagFile{r.minute, r.flags}
	r.flags = nil
	return r.put(Flags, "flags", r.minute.Add(time.Minute-time.Millisecond), f)
}

// tell writes what a round has changed.
func (r *runner) tell() {
	g := r.engine.Graph
	if r.err != nil {
		return
	}
	if err := r.memory.Wait(); err != nil { // so that no older version comes last
		r.err = err
		return
	}
	at := time.UnixMilli(int64(g.Now * 1000)).UTC()
	changed, gone := g.Changed()
	type news struct {
		record *fusion.Record
		point  feed.TrackPoint
	}
	out := make([]news, len(changed))
	trails := make([]*fusion.Piece, len(changed))
	var eg errgroup.Group
	eg.SetLimit(runtime.GOMAXPROCS(0))
	for i, e := range changed {
		eg.Go(func() error {
			trails[i] = e.Trail()
			return nil
		})
	}
	eg.Wait()
	for i, e := range changed {
		out[i].record = g.Record(e, trails[i])
		if trails[i] != nil {
			out[i].point = g.Point(e, trails[i], "confirmed")
		}
	}
	fail := func(err error) {
		if err != nil && r.err == nil {
			r.err = err
		}
	}
	for i, n := range out {
		r.now.Records++
		id := fmt.Sprintf("%s-v%04d", n.record.Entity, n.record.Version)
		fail(r.put(Entities, id, at, n.record))
		r.remember(at, n.record)
		if trails[i] != nil && len(changed[i].Nodes) > 0 {
			fail(r.put(feed.Tracks, id, at, &n.point))
		}
	}
	for _, x := range gone {
		rec := &fusion.Record{Entity: x.ID, Version: x.Version + 1, Issued: at, Status: "merged", Into: x.Into, Parts: []fusion.Part{}, Path: []fusion.PathItem{}, Classes: []feed.Guess{}}
		r.now.Records++
		id := fmt.Sprintf("%s-v%04d", rec.Entity, rec.Version)
		fail(r.put(Entities, id, at, rec))
		r.remember(at, rec)
	}
	r.now.Entities = len(g.Entities)
}

// remember stores the newest version where it is found by the entity's name.
func (r *runner) remember(at time.Time, rec *fusion.Record) {
	if at.Before(r.was.Until) {
		return
	}
	b, err := json.Marshal(rec)
	if err != nil {
		r.err = err
		return
	}
	key := r.Out + "/" + Memory + "/" + rec.Entity + ".json"
	r.memory.Go(func() error { return r.store.Put(r.ctx, key, b) })
}
