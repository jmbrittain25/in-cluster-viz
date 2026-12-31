package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

const (
	readers  = 48   // files read at the same time
	chunk    = 4000 // files stored together
	pollIn   = 400 * time.Millisecond
	pollIdle = 5 * time.Second // for runs that are done
	// A simulator tells the time every second. If it has not for this long, it
	// was stopped.
	silent = 20 * time.Second
)

var errOver = errors.New("the run was started over or removed")

// follower brings one run into the database until the run is replaced.
type follower struct {
	st     *store.Store
	obj    *objstore.Store
	prefix string // such as runs/demo
	name   string // of the dataset
	tracks string // the folder of the run whose tracks to show, usually feed.Out
	stale  time.Duration

	mu     sync.Mutex
	run    store.Run
	set    store.Dataset
	caught bool         // all files there were at the last look are stored
	dirty  bool         // something was stored since the counts were last taken
	truth  atomic.Int64 // until when the truth is stored, in milliseconds
	// quality counts the changes of what is known about data quality.
	quality int
}

// identity tells a run from one that takes its place: its settings are written
// once, when it starts. A run with other tracks counts as another one too, so that
// it is read again when the choice of tracks changes.
func identity(ctx context.Context, obj *objstore.Store, prefix, tracks string, c feed.Clock) (string, error) {
	id := ""
	if tracks != feed.Out {
		id = " " + tracks
	}
	at, err := obj.Modified(ctx, prefix+"/truth/scenario.yaml")
	if objstore.IsMissing(err) {
		return c.Start.UTC().Format(time.RFC3339) + id, nil
	}
	return at.UTC().Format(time.RFC3339Nano) + id, err
}

// save writes how things stand. A watcher that is told to stop finishes this first:
// the database may carry out a cancelled insert after all, but later, over what
// others have written since.
func (f *follower) save(ctx context.Context, run store.Run, set *store.Dataset) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if set != nil {
		if err := f.st.SaveDataset(ctx, *set); err != nil {
			return err
		}
	}
	return f.st.SaveRun(ctx, run)
}

// follow works until ctx ends, or returns errOver.
func (f *follower) follow(ctx context.Context, known *store.Run) error {
	clock, err := feed.ReadClock(ctx, f.obj, f.prefix)
	if objstore.IsMissing(err) {
		return errOver
	} else if err != nil {
		return err
	}
	id, err := identity(ctx, f.obj, f.prefix, f.tracks, clock)
	if err != nil {
		return err
	}
	sets, err := f.st.Datasets(ctx)
	if err != nil {
		return err
	}
	for _, d := range sets {
		if d.Name == f.name {
			f.set = d
		}
	}
	if known == nil || known.Identity != id || f.set.Name == "" {
		if err := f.st.Clear(ctx, f.name); err != nil {
			return err
		}
		f.run = store.Run{Dataset: f.name, Prefix: f.prefix, Identity: id, Clock: clock, Stored: clock.Start}
		f.set = store.Dataset{Name: f.name, Prefix: f.prefix, Status: "running", From: clock.Start, To: clock.Start, Created: time.Now().UTC()}
		// Stopped in between, one that is only in the list would look like a
		// recording, and one that is only known like one that a person took off the
		// list. So it is known without its identity until it is in the list.
		unsure := f.run
		unsure.Identity = ""
		if err := f.save(ctx, unsure, nil); err != nil {
			return err
		}
		if err := f.save(ctx, f.run, &f.set); err != nil {
			return err
		}
		slog.Info("following a run", "run", f.prefix, "dataset", f.name)
	} else {
		f.run = *known
		slog.Info("following a run again", "run", f.prefix, "from", f.run.InMark)
	}
	f.run.Clock = clock
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return f.watchClock(ctx) })
	g.Go(func() error { return f.watchFiles(ctx, true) })
	g.Go(func() error { return f.watchFiles(ctx, false) })
	g.Go(func() error { return f.watchTruth(ctx) })
	g.Go(func() error { return f.watchQuality(ctx) })
	g.Go(func() error { return f.keepScore(ctx) })
	return g.Wait()
}

func (f *follower) clock() feed.Clock {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.run.Clock
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// watchClock follows clock.json and keeps the entry in the list of datasets.
func (f *follower) watchClock(ctx context.Context) error {
	var checked, counted time.Time
	saved := ""
	for {
		c, err := feed.ReadClock(ctx, f.obj, f.prefix)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case objstore.IsMissing(err):
			return errOver
		case err != nil:
			slog.Warn("reading the clock of a run", "run", f.prefix, "err", err)
		default:
			f.mu.Lock()
			back := c.Now.Before(f.run.Clock.Now) || !c.Start.Equal(f.run.Clock.Start)
			f.run.Clock = c
			run, caught, dirty, quality := f.run, f.caught, f.dirty, f.quality
			f.mu.Unlock()
			if time.Since(checked) > 5*time.Second || back {
				id, err := identity(ctx, f.obj, f.prefix, f.tracks, c)
				if err == nil && id != run.Identity || back {
					return errOver
				}
				if gone, err := f.st.Removed(ctx, f.name); err == nil && gone {
					return errOver
				}
				checked = time.Now()
			}
			// Counting takes the database a moment, so not every second.
			if dirty && (time.Since(counted) > 3*time.Second || caught && c.State == "done") {
				f.mu.Lock()
				f.dirty = false
				f.mu.Unlock()
				if err := f.st.CountRun(ctx, &f.set); err != nil {
					slog.Warn("counting a run", "err", err)
				}
				counted = time.Now()
			}
			f.set.Status, f.set.Message = status(c, run.Stored, caught)
			f.set.From, f.set.To = c.Start, run.Stored
			run.Clock.Wall = time.Time{} // says nothing new by itself
			// New findings or trust count as a change too, so that pictures of the
			// run are drawn anew.
			if b, _ := json.Marshal([]any{run, f.set, quality}); string(b) != saved {
				if gone, err := f.st.Removed(ctx, f.name); err == nil && gone {
					return errOver // or saving it would bring it back
				}
				run.Clock.Wall = c.Wall
				if err := f.save(ctx, run, &f.set); err != nil {
					slog.Warn("saving the state of a run", "err", err)
				} else {
					saved = string(b)
				}
			}
		}
		every := time.Second
		if c.State == "done" {
			every = 2 * time.Second
		}
		if err := pause(ctx, every); err != nil {
			return err
		}
	}
}

// status puts the state of a run in words.
func status(c feed.Clock, stored time.Time, caught bool) (status, message string) {
	switch {
	case c.State == "done" && caught:
		return "ready", ""
	case !caught:
		part := 0.0
		if d := c.Published.Sub(c.Start); d > 0 {
			part = float64(stored.Sub(c.Start)) / float64(d)
		}
		return "running", fmt.Sprintf("Reading its files, %.0f%% so far", 100*max(0, min(1, part)))
	case c.State == "paused":
		return "paused", "The simulation is paused"
	case time.Since(c.Wall) > silent:
		return "paused", "The simulator has stopped. Start it again to go on"
	}
	return "running", ""
}

func minute(t time.Time) string { return t.UTC().Format("20060102/1504") }

// since reads a mark back.
func since(mark string) time.Time {
	t, err := time.Parse("20060102/1504", mark)
	if err != nil {
		return time.Time{}
	}
	return t
}

// watchFiles stores the measurements, or the tracks, as they appear.
func (f *follower) watchFiles(ctx context.Context, in bool) error {
	prefix, feeds, mark := f.prefix+"/"+feed.In, feed.All, f.run.InMark
	keep, stored := f.storeIn, f.st.StoredItems
	if !in {
		prefix, feeds, mark = f.prefix+"/"+f.tracks, []string{feed.Tracks}, f.run.OutMark
		keep, stored = f.storeTracks, f.st.StoredTracks
	}
	from := since(mark)
	w := feed.NewWatcher(f.obj, prefix, feeds, from)
	have := map[string]bool{}
	// What came after the mark may be stored already, in part, and all of it if
	// the last watcher stopped before it could note a mark.
	since := from
	if since.Year() < 1970 {
		since = time.UnixMilli(0)
	}
	if err := f.persist(ctx, func() (err error) { have, err = stored(ctx, f.name, since); return }); err != nil {
		return err
	}
	looked := time.Now()
	for {
		before := f.clock()
		files, more, err := w.Poll(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("looking for new files", "prefix", prefix, "err", err)
			if err := pause(ctx, time.Second); err != nil {
				return err
			}
			continue
		}
		files = slices.DeleteFunc(files, func(o feed.File) bool { return have[o.Key] })
		for part := range slices.Chunk(files, chunk) {
			if err := keep(ctx, part); err != nil {
				return err
			}
			last := part[len(part)-1].Available
			f.mu.Lock()
			f.dirty = true
			if in {
				f.run.InMark = minute(last)
				if more || len(files) > chunk {
					f.run.Stored = last
				}
			} else {
				f.run.OutMark = minute(last)
			}
			f.mu.Unlock()
		}
		if more {
			if in && len(files) > chunk {
				f.mu.Lock()
				f.caught = false
				f.mu.Unlock()
			}
			continue
		}
		clear(have)
		every := pollIn
		if in {
			f.mu.Lock()
			f.caught = true
			if before.Published.After(f.run.Stored) {
				f.run.Stored = before.Published
			}
			f.mu.Unlock()
			if before.State == "done" {
				every = pollIdle
			}
		} else {
			if before.State == "done" && len(files) == 0 {
				every = 2 * time.Second // a tracker may still start on it
			}
			if len(files) == 0 && time.Since(looked) > 10*time.Second {
				looked = time.Now()
				if over, err := f.tracksGone(ctx); err != nil {
					slog.Warn("looking for tracks", "err", err)
				} else if over {
					w = feed.NewWatcher(f.obj, prefix, feeds, time.Time{})
				}
			}
		}
		if err := pause(ctx, every); err != nil {
			return err
		}
	}
}

// tracksGone notices that someone removed the tracks of a run, to run a tracker
// on it once more, and removes them from the database too.
func (f *follower) tracksGone(ctx context.Context) (bool, error) {
	f.mu.Lock()
	mark := f.run.OutMark
	f.mu.Unlock()
	if mark == "" {
		return false, nil
	}
	days, err := f.obj.Folders(ctx, f.prefix+"/"+f.tracks+"/"+feed.Tracks+"/")
	if err != nil || len(days) > 0 && path.Base(days[len(days)-1]) >= mark[:8] {
		return false, err
	}
	if err := f.st.ClearTracks(ctx, f.name); err != nil {
		return false, err
	}
	slog.Info("the tracks of a run were removed", "run", f.prefix)
	f.mu.Lock()
	f.run.OutMark, f.dirty = "", true
	f.mu.Unlock()
	return true, nil
}

// persist repeats something that needs the database until it works.
func (f *follower) persist(ctx context.Context, do func() error) error {
	for wait := time.Second; ; wait = min(2*wait, 15*time.Second) {
		err := do()
		if err == nil || ctx.Err() != nil {
			return errors.Join(ctx.Err(), err)
		}
		slog.Warn("storing files of a run; trying again", "run", f.prefix, "err", err)
		if err := pause(ctx, wait); err != nil {
			return err
		}
	}
}

// read gets and decodes files side by side, and gives nil for those that are
// damaged or gone.
func read[T any](ctx context.Context, f *follower, files []feed.File, decode func(ctx context.Context, o feed.File) (*T, error)) ([]*T, error) {
	out := make([]*T, len(files))
	var next atomic.Int64
	g, ctx := errgroup.WithContext(ctx)
	for range min(readers, len(files)) {
		g.Go(func() error {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return nil
				}
				for try := 0; ; try++ {
					v, err := decode(ctx, files[i])
					if err == nil {
						out[i] = v
						break
					}
					if ctx.Err() != nil {
						return ctx.Err()
					}
					var broken *broken
					if errors.As(err, &broken) || objstore.IsMissing(err) || try > 6 {
						slog.Warn("left out a file", "key", files[i].Key, "err", err)
						break
					}
					if err := pause(ctx, 100*time.Millisecond<<try); err != nil {
						return err
					}
				}
			}
		})
	}
	return out, g.Wait()
}

// broken marks an error that reading again will not mend.
type broken struct{ error }

func (f *follower) storeIn(ctx context.Context, files []feed.File) error {
	type found struct {
		item *store.Item
		task *wire.Task
	}
	got, err := read(ctx, f, files, func(ctx context.Context, o feed.File) (*found, error) {
		var v any
		if o.Feed == feed.Imagery {
			m, err := ReadImage(ctx, f.obj, o.Key)
			if err != nil {
				return nil, err
			}
			v = m
		} else {
			b, _, err := f.obj.GetRange(ctx, o.Key, 0, 0)
			if err != nil {
				return nil, err
			}
			if v, err = feed.Decode(o.Feed, b); err != nil {
				return nil, &broken{err}
			}
		}
		if t, ok := v.(*wire.Task); ok {
			if err := t.Check(); err != nil {
				return nil, &broken{err}
			}
			return &found{task: t}, nil
		}
		m := item(o, v)
		if m == nil || !finite(m) {
			return nil, &broken{errors.New("it has no valid time or place")}
		}
		return &found{item: m}, nil
	})
	if err != nil {
		return err
	}
	var items []store.Item
	var tasks []wire.Task
	for _, x := range got {
		if x != nil && x.item != nil {
			items = append(items, *x.item)
		} else if x != nil {
			tasks = append(tasks, *x.task)
		}
	}
	tried := false
	return f.persist(ctx, func() error {
		if tried { // part of them may have made it
			have, err := f.st.StoredItems(ctx, f.name, files[0].Available)
			if err != nil {
				return err
			}
			items = slices.DeleteFunc(items, func(m store.Item) bool { return have[m.Key] })
		}
		tried = true
		if err := f.st.InsertItems(ctx, f.name, items); err != nil {
			return err
		}
		return f.st.SaveTasks(ctx, f.name, tasks)
	})
}

func (f *follower) storeTracks(ctx context.Context, files []feed.File) error {
	got, err := read(ctx, f, files, func(ctx context.Context, o feed.File) (*feed.TrackPoint, error) {
		b, _, err := f.obj.GetRange(ctx, o.Key, 0, 0)
		if err != nil {
			return nil, err
		}
		p := &feed.TrackPoint{}
		if err := json.Unmarshal(b, p); err != nil {
			return nil, &broken{err}
		}
		if err := p.Track.Check(o.Available); err != nil {
			return nil, &broken{err}
		}
		return p, nil
	})
	if err != nil {
		return err
	}
	tried := false
	return f.persist(ctx, func() error {
		var points []feed.TrackPoint
		var from []feed.File
		have := map[string]bool{}
		if tried {
			var err error
			if have, err = f.st.StoredTracks(ctx, f.name, files[0].Available); err != nil {
				return err
			}
		}
		tried = true
		for i, p := range got {
			if p != nil && !have[files[i].Key] {
				points, from = append(points, *p), append(from, files[i])
			}
		}
		return f.st.SaveTrackPoints(ctx, f.name, points, from)
	})
}
