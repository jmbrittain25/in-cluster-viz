package run

import (
	"cmp"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/classify"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/mti"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/selfreport"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/sigint"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// queue holds files until they are due, the first one on top.
type queue []hifi.Item

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	a, b := &q[i].Header, &q[j].Header
	return cmp.Or(a.Available.Compare(b.Available), strings.Compare(a.ID, b.ID)) < 0
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(hifi.Item)) }
func (q *queue) Pop() any {
	o := *q
	x := o[len(o)-1]
	o[len(o)-1] = hifi.Item{}
	*q = o[:len(o)-1]
	return x
}

// Systems makes every sensor system in the order in which they step.
func Systems(env hifi.Env, cfg Config) ([]hifi.System, error) {
	c, err := classify.New(env, cfg.Classification)
	if err != nil {
		return nil, fmt.Errorf("classification: %w", err)
	}
	m, e1 := mti.New(env, cfg.MTI)
	s, e2 := sigint.New(env, cfg.Signals)
	i, e3 := imagery.New(env, cfg.Imagery, c.Image)
	r, e4 := selfreport.New(env, cfg.SelfReports)
	if err := errors.Join(e1, e2, e3, e4); err != nil {
		return nil, err
	}
	return []hifi.System{m, s, i, r}, nil
}

// Run simulates and writes everything under the prefix run. A run that was
// stopped goes on where it was: the simulation repeats itself exactly, so it
// skips what is there already. fresh removes what is there first.
func Run(ctx context.Context, cfg Config, store *objstore.Store, run string, fresh bool) error {
	cfg.Start = cfg.Start.UTC().Truncate(time.Second)
	end := cfg.Start.Add(cfg.Duration)
	settings, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if fresh {
		if err := store.RemoveAll(ctx, run+"/"); err != nil {
			return err
		}
	}
	old, err := feed.ReadClock(ctx, store, run)
	if err != nil && !objstore.IsMissing(err) {
		return err
	}
	truth := newTruth(store, run)
	if err == nil {
		// Speed may differ from the time before; the rest must not.
		was, err := store.Get(ctx, run+"/truth/scenario.yaml")
		if err != nil {
			return err
		}
		if !sameScenario(was, settings) {
			return fmt.Errorf("%s holds a run with other settings; choose another name, or start it over with -fresh", run)
		}
		if old.State == "done" {
			slog.Info("this run is complete already", "run", run, "until", old.Now)
			return nil
		}
		if err := truth.resume(ctx); err != nil {
			return err
		}
		slog.Info("going on with a run", "run", run, "from", old.Published)
	} else if err := store.Put(ctx, run+"/truth/scenario.yaml", settings); err != nil {
		return err
	}

	cfg.World.Seed, cfg.World.Start = cfg.Seed, cfg.Start
	w, err := world.New(cfg.World)
	if err != nil {
		return err
	}
	systems, err := Systems(hifi.Env{Seed: cfg.Seed, Start: cfg.Start, End: end, World: w}, cfg)
	if err != nil {
		return err
	}
	var sats []*space.Satellite
	for _, s := range systems {
		sats = append(sats, s.Satellites()...)
	}
	if err := errors.Join(putJSON(ctx, store, run+"/in/sensors/sensors.json", sensors(sats)),
		putJSON(ctx, store, run+"/truth/entities.json", catalogue(cfg.Seed, w)), putJSON(ctx, store, run+"/truth/sites.json", w.Sites())); err != nil {
		return err
	}

	pub := feed.NewPublisher(store, run+"/"+feed.In)
	pace := newPace(ctx, store, run, cfg.Speed)
	clock := feed.Clock{Run: run, Start: cfg.Start, End: end}
	tell := func(state string, now time.Time) error {
		if now.Before(old.Published) {
			return nil // still catching up
		}
		if err := pub.Flush(); err != nil {
			return err
		}
		clock.Now, clock.Published, clock.State, clock.Wall = now, now, state, time.Now().UTC()
		clock.Speed, clock.Achieved = pace.speed, pace.achieved(now)
		return feed.WriteClock(ctx, store, run, clock)
	}

	var due queue
	said, logged := time.Time{}, time.Now()
	for now := cfg.Start; ; now = now.Add(time.Second) {
		since := now.Sub(cfg.Start)
		if since%space.OrbitEvery == 0 {
			for _, s := range sats {
				if err := s.Renew(now); err != nil {
					return err
				}
			}
			if err := putJSON(ctx, store, run+"/in/orbits/"+now.Format("20060102T150405")+".json", elements(sats)); err != nil {
				return err
			}
		}
		for len(due) > 0 && !due[0].Header.Available.After(now) {
			it := heap.Pop(&due).(hifi.Item)
			if it.Header.Available.Before(old.Published) {
				continue
			}
			if err := pub.Put(ctx, it.Header, it.Ext, it.Data); err != nil {
				return err
			}
		}
		if since%cfg.TruthEvery == 0 {
			truth.states(w)
		}
		if err := truth.save(ctx, now, false); err != nil {
			return err
		}
		if !now.Before(end) {
			break
		}
		if time.Since(said) >= time.Second {
			if err := tell("running", now); err != nil {
				return err
			}
			said = time.Now()
		}
		if time.Since(logged) > 30*time.Second {
			logged = time.Now()
			n, size := pub.Counts()
			slog.Info("simulating", "now", now.Format(time.RFC3339), "speed", fmt.Sprintf("%.0fx", pace.achieved(now)), "files", n, "MB", size>>20, "waiting", len(due))
		}
		if !now.Before(old.Published) {
			if err := pace.wait(ctx, now, func() error { return tell("paused", now) }); err != nil {
				// Leave everything so that the run can go on from here.
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				defer cancel()
				truth.save(c, now, true)
				return err
			}
		}
		// The systems only read the world, so they can look at it side by side.
		found := make([][]hifi.Item, len(systems))
		g, gctx := errgroup.WithContext(ctx)
		for i, s := range systems {
			g.Go(func() error {
				return s.Step(gctx, func(it hifi.Item) { found[i] = append(found[i], it) })
			})
		}
		if err := g.Wait(); err != nil {
			return err
		}
		for i, items := range found {
			for _, it := range items {
				if it.Header.Available.Before(now) {
					return fmt.Errorf("%s: %s is available before it is made", systems[i].Name(), it.Header.ID)
				}
				// Whole milliseconds: names of files hold no more.
				it.Header.Available = it.Header.Available.Truncate(time.Millisecond)
				truth.links(it)
				heap.Push(&due, it)
			}
		}
		w.Step()
	}
	if err := errors.Join(truth.save(ctx, end, true), tell("done", end)); err != nil {
		return err
	}
	n, size := pub.Counts()
	slog.Info("run complete", "run", run, "files", n, "MB", size>>20, "never due", len(due))
	return nil
}

// sameScenario compares settings without the speed.
func sameScenario(a, b []byte) bool {
	strip := func(y []byte) string {
		m := map[string]any{}
		if yaml.Unmarshal(y, &m) != nil {
			return ""
		}
		delete(m, "speed")
		o, _ := yaml.Marshal(m)
		return string(o)
	}
	return strip(a) == strip(b)
}

func putJSON(ctx context.Context, s *objstore.Store, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Put(ctx, key, b)
}

func sensors(sats []*space.Satellite) []wire.Sensor {
	out := make([]wire.Sensor, len(sats))
	for i, s := range sats {
		out[i] = wire.Sensor{Satellite: s.Name, HalfFOVDeg: s.HalfFOV}
	}
	return out
}

func elements(sats []*space.Satellite) []any {
	out := make([]any, len(sats))
	for i, s := range sats {
		out[i] = s.OMM()
	}
	return out
}

// pace keeps simulated time in step with the clock on the wall.
type pace struct {
	store      *objstore.Store
	run        string
	speed      float64
	paused     bool
	anchorSim  time.Time
	anchorWall time.Time
	asked      time.Time // when control.json was last read
	marks      []mark    // of the last ten seconds
}

type mark struct{ sim, wall time.Time }

func newPace(ctx context.Context, s *objstore.Store, run string, speed float64) *pace {
	p := &pace{store: s, run: run, speed: speed}
	p.control(ctx)
	return p
}

// control reads what a person asked for, if anything.
func (p *pace) control(ctx context.Context) {
	p.asked = time.Now()
	c, err := feed.ReadControl(ctx, p.store, p.run)
	if err != nil || (c.Speed == p.speed && c.Paused == p.paused) || c.Speed < 0 {
		return
	}
	p.speed, p.paused, p.anchorWall = c.Speed, c.Paused, time.Time{}
}

// wait holds the simulation back until now is due.
func (p *pace) wait(ctx context.Context, now time.Time, paused func() error) error {
	if time.Since(p.asked) > time.Second {
		p.control(ctx)
	}
	var told time.Time
	for ; p.paused; p.control(ctx) {
		if time.Since(told) > 5*time.Second {
			if err := paused(); err != nil {
				return err
			}
			told = time.Now()
		}
		if err := sleep(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
	if n := len(p.marks); n == 0 || time.Since(p.marks[n-1].wall) > time.Second {
		p.marks = append(p.marks, mark{now, time.Now()})
		if n > 10 {
			p.marks = p.marks[1:]
		}
	}
	if p.speed == 0 {
		return ctx.Err()
	}
	if p.anchorWall.IsZero() {
		p.anchorSim, p.anchorWall = now, time.Now()
	}
	early := time.Duration(float64(now.Sub(p.anchorSim))/p.speed) - time.Since(p.anchorWall)
	if early < -2*time.Second {
		// Too slow for the speed asked for. Do not race to catch up later.
		p.anchorSim, p.anchorWall = now, time.Now()
	}
	if early > 0 {
		return sleep(ctx, early)
	}
	return ctx.Err()
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// achieved is simulated seconds per second over the last ones.
func (p *pace) achieved(now time.Time) float64 {
	if len(p.marks) == 0 {
		return 0
	}
	d := time.Since(p.marks[0].wall).Seconds()
	if d < 0.5 {
		return 0
	}
	return now.Sub(p.marks[0].sim).Seconds() / d
}
