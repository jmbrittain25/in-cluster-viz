package server

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sync/errgroup"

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

// cachedTrail is the longest trail traced from reports held in memory. Longer
// ones are thinned by the database.
const cachedTrail = 15 * time.Minute

type data struct {
	st    *store.Store
	stale time.Duration // how old a track report may be and still be shown
	// runStale is the same for runs of the simulator.
	runStale time.Duration

	mu    sync.Mutex
	plans map[string]*plan
	sets  []store.Dataset
	setAt time.Time
	cache *cache // tracks and other query results

	warming atomic.Bool // past paths are being fetched ahead of need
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

// forget makes the next reader look the datasets up again.
func (d *data) forget() {
	d.mu.Lock()
	d.setAt = time.Time{}
	d.mu.Unlock()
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
	key := set.Key()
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

func (d *data) staleFor(set *store.Dataset) time.Duration {
	if set.Run && d.runStale > 0 {
		return d.runStale
	}
	return d.stale
}

// tracksAt returns the tracks as known at a moment, moved along the tracker's
// own projection from the last report to that moment. With once set, the moment
// is only passed by, and what it needs from the database is not kept.
func (d *data) tracksAt(ctx context.Context, set *store.Dataset, at time.Time, once bool) ([]store.Track, error) {
	// Past the end of the data, show what the last reports predicted.
	known := at
	if set.Status != "live" && at.After(set.To) {
		known = set.To
	} else if now := time.Now(); !set.Run && at.After(now) { // simulated time may be ahead of ours
		known = now.Truncate(2 * time.Second)
	}
	key := fmt.Sprintf("tracks|%s|%d|%d", set.Key(), at.UnixMilli(), known.UnixMilli())
	return fetch(ctx, d.cache, key, func() ([]store.Track, int, time.Duration, error) {
		ts, err := d.newest(ctx, set, known, once)
		if err != nil {
			return nil, 0, 0, err
		}
		if set.Run {
			// The tracker of a run says what it takes a track for, and when it is over.
			notes, err := d.st.TrackNotes(ctx, set.Name, store.Window{From: known.Add(-d.staleFor(set)), To: known})
			if err != nil {
				return nil, 0, 0, err
			}
			ts = slices.DeleteFunc(ts, func(t store.Track) bool { return notes[t.ID].Status == "dropped" })
			for i := range ts {
				ts[i].Note = notes[ts[i].ID]
			}
		}
		keep := ts[:0]
		for _, t := range ts {
			last := t.T
			if n := len(t.Projected); n > 0 {
				last = t.Projected[n-1].T
			}
			if at.Sub(last) > d.staleFor(set) {
				continue // further ahead than the tracker looked
			}
			moveTo(&t, at)
			keep = append(keep, t)
		}
		ttl := time.Minute
		if set.Status != "ready" {
			ttl = 2 * time.Second
		}
		return keep, cap(keep)*int(unsafe.Sizeof(store.Track{})) + own(keep, at), ttl, nil
	})
}

// own gives tracks their own copy of the projections still ahead, or at least of
// the last one, and returns its size. A slice of the reports they came from
// would keep all of those in memory, many times what the cache counts.
func own(ts []store.Track, at time.Time) int {
	n := 0
	for i := range ts {
		t := &ts[i]
		k := 0
		for k < len(t.Projected)-1 && !t.Projected[k].T.After(at) {
			k++
		}
		t.Projected = t.Projected[k:]
		n += len(t.Projected)
	}
	all := make([]store.Projection, 0, n)
	for i := range ts {
		from := len(all)
		all = append(all, ts[i].Projected...)
		ts[i].Projected = all[from:len(all):len(all)]
	}
	return n * int(unsafe.Sizeof(store.Projection{}))
}

// newest picks each track's latest report known at a moment. Reports come from
// the cache in blocks, so that scrubbing does not ask the database each time.
func (d *data) newest(ctx context.Context, set *store.Dataset, at time.Time, once bool) ([]store.Track, error) {
	from := at.Add(-d.staleFor(set))
	if many, err := d.crowded(ctx, set, from, at); err != nil {
		return nil, err
	} else if many {
		ts, err := d.st.Newest(ctx, set.Name, from, at)
		// Always in the same order, so that those on top stay on top, and
		// without any that were sent twice.
		slices.SortFunc(ts, func(a, b store.Track) int { return strings.Compare(a.ID, b.ID) })
		return slices.CompactFunc(ts, func(a, b store.Track) bool { return a.ID == b.ID }), err
	}
	best := map[string]int{}
	var out []store.Track
	var blocks [][]store.Track
	var err error
	if once && !d.holds(set, from, at) {
		blocks = make([][]store.Track, 1)
		blocks[0], err = d.st.ReportsBetween(ctx, set.Name, from, at)
	} else {
		blocks, err = d.blocks(ctx, set, from, at)
	}
	if err != nil {
		return nil, err
	}
	for _, rs := range blocks {
		if out == nil {
			out = make([]store.Track, 0, len(rs)/3+16)
		}
		for i := range rs {
			r := &rs[i]
			if !r.T.After(from) || r.T.After(at) || r.Issued.After(at) {
				continue
			}
			if k, ok := best[r.ID]; ok {
				if !r.T.Before(out[k].T) {
					out[k] = *r
				}
			} else {
				best[r.ID] = len(out)
				out = append(out, *r)
			}
		}
	}
	return out, nil
}

// trailMargin, in degrees, is further than anything moves between the last point
// of its trail and where it is now, so that the join to that place is drawn.
const trailMargin = 3

// trails traces the tracks that may show in a view over a window, from the
// cached reports.
func (d *data) trails(ctx context.Context, set *store.Dataset, w store.Window, kinds []wire.Kind, step time.Duration, near geo.Box) ([]store.Trail, error) {
	if w.To.Sub(w.From) > cachedTrail {
		return d.longTrails(ctx, set, w, kinds, step, near)
	}
	if many, err := d.crowded(ctx, set, w.From, w.To); err != nil {
		return nil, err
	} else if many {
		// A point every twentieth of the way is smooth enough, and quicker.
		all, err := d.st.Trails(ctx, "tracks", "", set.Name, w, kinds, max(step, w.To.Sub(w.From)/20))
		slices.SortFunc(all, func(a, b store.Trail) int { return strings.Compare(a.ID, b.ID) })
		return slices.DeleteFunc(all, func(t store.Trail) bool {
			b := geo.NoBox()
			for i := range t.T {
				b.Add(t.Lon[i], t.Lat[i])
			}
			return !near.MayShow(b)
		}), err
	}
	want := func(k wire.Kind) bool { return len(kinds) == 0 || slices.Contains(kinds, k) }
	from, to, gap := w.From.UnixMilli(), w.To.UnixMilli(), max(1, step.Milliseconds())
	blocks, err := d.blocks(ctx, set, w.From, w.To)
	if err != nil {
		return nil, err
	}
	seen := boxes{}
	for _, rs := range blocks {
		for i := 0; i < len(rs); { // sorted by track, then time
			b, id := seen.of(rs[i].ID), rs[i].ID
			for ; i < len(rs) && rs[i].ID == id; i++ {
				if t := rs[i].T.UnixMilli(); t >= from && t <= to {
					b.Add(rs[i].Lon, rs[i].Lat)
				}
			}
		}
	}
	index := seen.show(near)
	var out []store.Trail
	for _, rs := range blocks {
		cur, last := -1, ""
		for i := range rs {
			r := &rs[i]
			t := r.T.UnixMilli()
			if t < from || t > to || !want(r.Kind) {
				continue
			}
			if last != r.ID {
				last, cur = r.ID, -1
				if k, ok := index[r.ID]; ok {
					if k < 0 {
						k = len(out)
						index[r.ID] = k
						out = append(out, store.Trail{ID: r.ID, Kind: r.Kind})
					}
					cur = k
				}
			}
			if cur < 0 {
				continue
			}
			o := &out[cur]
			if n := len(o.T); n > 0 && o.T[n-1]/gap == t/gap {
				continue
			}
			o.T, o.Lon, o.Lat = append(o.T, t), append(o.Lon, r.Lon), append(o.Lat, r.Lat)
		}
	}
	return out, nil
}

// longTrails joins paths kept by the hour, with a point every few minutes, or
// every step if that is longer.
func (d *data) longTrails(ctx context.Context, set *store.Dataset, w store.Window, kinds []wire.Kind, step time.Duration, near geo.Box) ([]store.Trail, error) {
	first := w.From.Truncate(time.Hour)
	hours := make([][]store.Trail, int(w.To.Sub(first)/time.Hour)+1)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i := range hours {
		g.Go(func() (err error) {
			hours[i], err = d.trailHour(gctx, set, first.Add(time.Duration(i)*time.Hour))
			return
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	from, to, gap := w.From.UnixMilli(), w.To.UnixMilli(), max(1, step.Milliseconds())
	seen := boxes{}
	for _, h := range hours {
		for i := range h {
			b := seen.of(h[i].ID)
			for k := range h[i].T {
				b.Add(h[i].Lon[k], h[i].Lat[k])
			}
		}
	}
	index := seen.show(near)
	var out []store.Trail
	for _, h := range hours {
		for _, t := range h {
			k, ok := index[t.ID]
			if !ok || len(kinds) > 0 && !slices.Contains(kinds, t.Kind) {
				continue
			}
			a, _ := slices.BinarySearch(t.T, from)
			b, _ := slices.BinarySearch(t.T, to+1)
			if a == b {
				continue
			}
			if k < 0 {
				k = len(out)
				index[t.ID] = k
				n := len(hours) * 31
				out = append(out, store.Trail{ID: t.ID, Kind: t.Kind, T: make([]int64, 0, n), Lon: make([]float64, 0, n), Lat: make([]float64, 0, n)})
			}
			o := &out[k]
			for i := a; i < b; i++ {
				// Steps of the clock, so that a path keeps its points as time moves.
				if n := len(o.T); n > 0 && o.T[n-1]/gap == t.T[i]/gap {
					continue
				}
				o.T, o.Lon, o.Lat = append(o.T, t.T[i]), append(o.Lon, t.Lon[i]), append(o.Lat, t.Lat[i])
			}
		}
	}
	return out, nil
}

// warm gets the past paths of a window into memory, unless that is being done
// for someone already. While time is dragged only the last hour of them shows;
// the rest should not have to be waited for afterwards.
func (d *data) warm(ctx context.Context, set *store.Dataset, w store.Window) {
	if !d.warming.CompareAndSwap(false, true) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	go func() {
		defer d.warming.Store(false)
		defer cancel()
		g, ctx := errgroup.WithContext(ctx)
		g.SetLimit(2)
		for h := w.From.Truncate(time.Hour); !h.After(w.To); h = h.Add(time.Hour) {
			g.Go(func() error { _, err := d.trailHour(ctx, set, h); return err })
		}
		if err := g.Wait(); err != nil {
			slog.Warn("past paths", "err", err)
		}
	}()
}

func blockKey(set *store.Dataset, block time.Time) string {
	return fmt.Sprintf("reports|%s|%d", set.Key(), block.Unix())
}

// holds says whether all the reports of a window are in memory.
func (d *data) holds(set *store.Dataset, from, to time.Time) bool {
	for b := from.Truncate(store.Block); !b.After(to); b = b.Add(store.Block) {
		if _, ok := d.cache.get(blockKey(set, b)); !ok {
			return false
		}
	}
	return true
}

// fullBlock is more reports than are worth keeping in memory as they are, about
// 100 MB. Where tracks report that often, the database picks what is needed.
const fullBlock = 120_000

// crowded reports whether a block in a window holds that many reports.
func (d *data) crowded(ctx context.Context, set *store.Dataset, from, to time.Time) (bool, error) {
	for b := from.Truncate(store.Block); !b.After(to); b = b.Add(store.Block) {
		if _, ok := d.cache.get(blockKey(set, b)); ok {
			continue
		}
		n, err := fetch(ctx, d.cache, "count"+blockKey(set, b), func() (uint64, int, time.Duration, error) {
			n, err := d.st.CountReports(ctx, set.Name, b)
			ttl := lasting(set)
			if set.Status != "ready" {
				ttl = 20 * time.Second
			}
			return n, 100, ttl, err
		})
		if err != nil || n > fullBlock {
			return err == nil, err
		}
	}
	return false, nil
}

// blocks reads all the reports of a window, in blocks from old to new.
func (d *data) blocks(ctx context.Context, set *store.Dataset, from, to time.Time) ([][]store.Track, error) {
	first := from.Truncate(store.Block)
	out := make([][]store.Track, int(to.Sub(first)/store.Block)+1)
	g, ctx := errgroup.WithContext(ctx)
	for i := range out {
		g.Go(func() (err error) {
			out[i], err = d.reports(ctx, set, first.Add(time.Duration(i)*store.Block))
			return
		})
	}
	return out, g.Wait()
}

// boxes holds the area that each track passed through.
type boxes map[string]*geo.Box

func (s boxes) of(id string) *geo.Box {
	b := s[id]
	if b == nil {
		n := geo.NoBox()
		b = &n
		s[id] = b
	}
	return b
}

// show gives the tracks that may be seen in a view, each with the place -1.
func (s boxes) show(near geo.Box) map[string]int {
	out := map[string]int{}
	for id, b := range s {
		if near.MayShow(*b) {
			out[id] = -1
		}
	}
	return out
}

func (d *data) trailHour(ctx context.Context, set *store.Dataset, hour time.Time) ([]store.Trail, error) {
	key := fmt.Sprintf("trails|%s|%d", set.Key(), hour.Unix())
	return fetch(ctx, d.cache, key, func() ([]store.Trail, int, time.Duration, error) {
		ts, err := d.st.Trails(ctx, "tracks", "", set.Name, store.Window{From: hour, To: hour.Add(time.Hour - time.Millisecond)}, nil, 2*time.Minute)
		if err != nil {
			return nil, 0, 0, err
		}
		ttl := lasting(set)
		if set.Status == "loading" || set.Growing() && set.To.Sub(hour) < 2*time.Hour || (set.Status == "live" && time.Since(hour) < 62*time.Minute) {
			ttl = 20 * time.Second // the last few minutes come from where the track is now
		}
		size := 0
		for i := range ts {
			size += 120 + 24*len(ts[i].T)
		}
		return ts, size, ttl, nil
	})
}

func (d *data) reports(ctx context.Context, set *store.Dataset, block time.Time) ([]store.Track, error) {
	return fetch(ctx, d.cache, blockKey(set, block), func() ([]store.Track, int, time.Duration, error) {
		rs, err := d.st.Reports(ctx, set.Name, block)
		if err != nil {
			return nil, 0, 0, err
		}
		ttl := lasting(set)
		if set.Status == "loading" || set.Growing() && set.To.Sub(block) < time.Hour || (set.Status == "live" && time.Since(block) < store.Block+2*time.Minute) {
			ttl = 3 * time.Second // more may be on the way
		}
		size := 0
		for i := range rs {
			size += 272 + 64*len(rs[i].Projected)
		}
		return rs, size, ttl, nil
	})
}

// lasting is how long an answer about the past of a dataset may be kept, where 0
// is for good. Live data can arrive late, such as when a satellite passes a
// ground station, and must then show in moments that were looked at before.
func lasting(set *store.Dataset) time.Duration {
	if set.Status == "ready" {
		return 0
	}
	return time.Minute
}

func moveTo(t *store.Track, at time.Time) {
	prev := store.Projection{T: t.T, Lon: t.Lon, Lat: t.Lat, Alt: t.Alt, EE: t.EE, EN: t.EN, NN: t.NN}
	for _, p := range t.Projected {
		if p.T.Before(at) {
			prev = p
			continue
		}
		q := prev.Toward(p, at)
		if prev.T.Equal(t.T) {
			grow(t, &q, p, p.T.Sub(t.T))
		}
		t.Lon, t.Lat, t.Alt, t.EE, t.EN, t.NN = q.Lon, q.Lat, q.Alt, q.EE, q.EN, q.NN
		return
	}
	if dt := at.Sub(prev.T).Seconds(); dt > 0 {
		if prev.T.Equal(t.T) {
			prev.T = at
			grow(t, &prev, prev, 0)
		}
		t.Lon, t.Lat = geo.Step(prev.Lon, prev.Lat, float64(t.VE)*dt, float64(t.VN)*dt)
		t.Alt, t.EE, t.EN, t.NN = prev.Alt, prev.EE, prev.EN, prev.NN
	}
}

// grow sets the uncertainty at a moment q between a report and next, its first
// projection, which comes so long after it, or is 0 if it has none.
func grow(t *store.Track, q *store.Projection, next store.Projection, span time.Duration) {
	dt, k := q.T.Sub(t.T).Seconds(), span.Seconds()
	f := func(p, cross, vel, next float32) float32 {
		return float32(store.Grown(float64(p), float64(cross), float64(vel), float64(next), dt, k))
	}
	q.EE, q.EN, q.NN = f(t.EE, t.GEE, t.VEE, next.EE), f(t.EN, t.GEN, t.VEN, next.EN), f(t.NN, t.GNN, t.VNN, next.NN)
}

// truthAt returns true positions at a moment. Truth is sampled every so often;
// between samples it moves at its true velocity.
func (d *data) truthAt(ctx context.Context, set *store.Dataset, at time.Time, kinds []wire.Kind) ([]render.Object, error) {
	if set.Truth == 0 {
		return nil, nil
	}
	key := fmt.Sprintf("truth|%s|%d|%v", set.Key(), at.UnixMilli(), kinds)
	ttl := 10 * time.Minute
	if set.Growing() {
		ttl = 5 * time.Second // more of it is written every minute or so
	}
	return fetch(ctx, d.cache, key, func() ([]render.Object, int, time.Duration, error) {
		ts, err := d.st.TruthAt(ctx, set.Name, at, kinds)
		if err != nil {
			return nil, 0, 0, err
		}
		out := make([]render.Object, len(ts))
		for i, t := range ts {
			dt := float64(at.UnixMilli()-t.T) / 1000
			lon, lat := geo.Step(t.Lon, t.Lat, float64(t.VE)*dt, float64(t.VN)*dt)
			out[i] = render.Object{ID: t.Object, Kind: t.Kind, Lon: lon, Lat: lat, Alt: t.Alt, VE: t.VE, VN: t.VN}
		}
		return out, 100 * len(out), ttl, nil
	})
}
