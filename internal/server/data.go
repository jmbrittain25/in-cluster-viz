package server

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// plan is a dataset's small tables, held in memory.
type plan struct {
	at     time.Time
	sats   []*orbit.History
	tasks  map[string][]wire.Task // versions in the order they arrived
	ids    []string
	satsBy map[string]*orbit.History
}

type data struct {
	st    *store.Store
	stale time.Duration // how old a track report may be and still be shown

	mu    sync.Mutex
	plans map[string]*plan
	sets  []store.Dataset
	setAt time.Time
	cache *cache // tracks and other query results
}

func (d *data) datasets(ctx context.Context) ([]store.Dataset, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Since(d.setAt) < 2*time.Second {
		return d.sets, nil
	}
	s, err := d.st.Datasets(ctx)
	if err != nil {
		return nil, err
	}
	d.sets, d.setAt = s, time.Now()
	return s, nil
}

func (d *data) dataset(ctx context.Context, name string) (*store.Dataset, error) {
	all, err := d.datasets(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, errNotFound
}

func (d *data) plan(ctx context.Context, set *store.Dataset) (*plan, error) {
	ttl := 5 * time.Minute
	if set.Status != "ready" {
		ttl = 4 * time.Second
	}
	key := set.Name + fmt.Sprint(set.Measurements, set.Tracks)
	if set.Status == "live" {
		key = set.Name
	}
	d.mu.Lock()
	p := d.plans[key]
	d.mu.Unlock()
	if p != nil && time.Since(p.at) < ttl {
		return p, nil
	}
	sats, err := d.st.Satellites(ctx, set.Name)
	if err != nil {
		return nil, err
	}
	tasks, err := d.st.Tasks(ctx, set.Name)
	if err != nil {
		return nil, err
	}
	p = &plan{at: time.Now(), sats: sats, tasks: map[string][]wire.Task{}, satsBy: map[string]*orbit.History{}}
	for _, h := range sats {
		p.satsBy[h.Sat] = h
	}
	for _, t := range tasks {
		if len(p.tasks[t.ID]) == 0 {
			p.ids = append(p.ids, t.ID)
		}
		p.tasks[t.ID] = append(p.tasks[t.ID], t)
	}
	d.mu.Lock()
	if len(d.plans) > 50 {
		clear(d.plans)
	}
	d.plans[key] = p
	d.mu.Unlock()
	return p, nil
}

// knownTask picks the version of a task that was current at a moment.
func knownTask(versions []wire.Task, at time.Time) *wire.Task {
	i := sort.Search(len(versions), func(i int) bool { return versions[i].Updated.After(at) })
	if i == 0 {
		return nil
	}
	return &versions[i-1]
}

// tasksAt lists the tasks that touch the window, as planned at the selected
// time. With actual set, the final plan is used instead.
func (p *plan) tasksAt(at time.Time, back, ahead time.Duration, actual bool) []render.Task {
	var out []render.Task
	for _, id := range p.ids {
		v := p.tasks[id]
		t := &v[len(v)-1]
		if !actual {
			t = knownTask(v, at)
		}
		if t == nil || t.Status == "cancelled" {
			continue
		}
		switch {
		case !t.Start.After(at) && t.End.After(at):
			out = append(out, render.Task{Task: *t, Phase: render.Active})
		case t.Start.After(at) && !t.Start.After(at.Add(ahead)):
			out = append(out, render.Task{Task: *t, Phase: render.Upcoming})
		case !t.End.After(at) && t.End.After(at.Add(-back)):
			out = append(out, render.Task{Task: *t, Phase: render.Past})
		}
	}
	// Past first, so that what matters now is drawn on top.
	sort.SliceStable(out, func(i, j int) bool { return order(out[i].Phase) < order(out[j].Phase) })
	return out
}

func order(p render.Phase) int { return [3]int{0, 2, 1}[p] }

// tracksAt returns the tracks as known at a moment, moved along the tracker's
// own projection from the last report to that moment.
func (d *data) tracksAt(ctx context.Context, set *store.Dataset, at time.Time) ([]store.Track, error) {
	key := fmt.Sprintf("tracks|%s|%d|%d", set.Name, set.Tracks, at.UnixMilli())
	if v, ok := d.cache.get(key); ok {
		return v.([]store.Track), nil
	}
	ts, err := d.st.TracksAt(ctx, set.Name, at, d.stale, true)
	if err != nil {
		return nil, err
	}
	size := 0
	for i := range ts {
		moveTo(&ts[i], at)
		size += 250 + 48*len(ts[i].Projected)
	}
	ttl := 10 * time.Minute
	if set.Status != "ready" {
		ttl = 2 * time.Second
	}
	d.cache.put(key, ts, size, ttl)
	return ts, nil
}

func moveTo(t *store.Track, at time.Time) {
	prev := store.Projection{T: t.T, Lon: t.Lon, Lat: t.Lat, Alt: t.Alt, EE: t.EE, EN: t.EN, NN: t.NN}
	for _, p := range t.Projected {
		if p.T.Before(at) {
			prev = p
			continue
		}
		q := render.Between(prev, p, at)
		t.Lon, t.Lat, t.Alt, t.EE, t.EN, t.NN = q.Lon, q.Lat, q.Alt, q.EE, q.EN, q.NN
		return
	}
	if dt := at.Sub(prev.T).Seconds(); dt > 0 {
		t.Lon, t.Lat = geo.Step(prev.Lon, prev.Lat, float64(t.VE)*dt, float64(t.VN)*dt)
		t.Alt, t.EE, t.EN, t.NN = prev.Alt, prev.EE, prev.EN, prev.NN
	}
}

// truthAt returns true positions at a moment. Truth is sampled every so often;
// between samples it moves at its true velocity.
func (d *data) truthAt(ctx context.Context, set *store.Dataset, at time.Time, kinds []wire.Kind) ([]render.Object, error) {
	if set.Truth == 0 {
		return nil, nil
	}
	key := fmt.Sprintf("truth|%s|%d|%d|%v", set.Name, set.Truth, at.UnixMilli(), kinds)
	if v, ok := d.cache.get(key); ok {
		return v.([]render.Object), nil
	}
	ts, err := d.st.TruthAt(ctx, set.Name, at, kinds)
	if err != nil {
		return nil, err
	}
	out := make([]render.Object, len(ts))
	for i, t := range ts {
		dt := float64(at.UnixMilli()-t.T) / 1000
		lon, lat := geo.Step(t.Lon, t.Lat, float64(t.VE)*dt, float64(t.VN)*dt)
		out[i] = render.Object{ID: t.Object, Kind: t.Kind, Lon: lon, Lat: lat, Alt: t.Alt, VE: t.VE, VN: t.VN}
	}
	d.cache.put(key, out, 100*len(out), 10*time.Minute)
	return out, nil
}
