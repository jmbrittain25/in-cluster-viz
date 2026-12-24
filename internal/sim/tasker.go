package sim

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/basemap"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Tasker plans collection regions about a day ahead and now and then moves or
// cancels one, as a real planner would. It is safe for concurrent use.
type Tasker struct {
	mu      sync.Mutex
	cfg     Config
	rng     *rand.Rand
	planned time.Time // tasks starting before this have been planned
	next    int
	tasks   map[string]*wire.Task
	order   []string
}

func NewTasker(cfg Config, start time.Time) *Tasker {
	return &Tasker{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 77)),
		// Begin with tasks that are already running.
		planned: start.Add(-2 * time.Hour), tasks: map[string]*wire.Task{}}
}

// Plan brings the plan up to date at now and returns new and changed versions.
func (k *Tasker) Plan(now time.Time) []wire.Task {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []wire.Task
	if k.cfg.TasksPerDay <= 0 {
		return nil
	}
	first := k.next == 0
	gap := 24 * time.Hour / time.Duration(k.cfg.TasksPerDay)
	for ; k.planned.Before(now.Add(k.cfg.TaskHorizon)); k.planned = k.planned.Add(gap) {
		t := k.create(k.planned, now)
		k.tasks[t.ID] = &t
		k.order = append(k.order, t.ID)
		out = append(out, t)
	}
	if first {
		return out
	}
	// About one future task in 500 changes at each planning round.
	for _, id := range k.order {
		t := k.tasks[id]
		if t.Status != "planned" || t.Start.Before(now.Add(10*time.Minute)) || k.rng.Float64() > 0.002 {
			continue
		}
		c := *t
		c.Version++
		c.Updated = now
		if k.rng.Float64() < 0.4 {
			c.Status = "cancelled"
		} else {
			d := time.Duration(k.rng.IntN(120)-30) * time.Minute
			if c.Start.Add(d).After(now) {
				c.Start, c.End = c.Start.Add(d), c.End.Add(d)
			}
		}
		k.tasks[id] = &c
		out = append(out, c)
	}
	// Forget tasks that ended long ago.
	keep := k.order[:0]
	for _, id := range k.order {
		if k.tasks[id].End.Before(now.Add(-24 * time.Hour)) {
			delete(k.tasks, id)
		} else {
			keep = append(keep, id)
		}
	}
	k.order = keep
	return out
}

func (k *Tasker) create(start, now time.Time) wire.Task {
	k.next++
	r := k.rng
	places := basemap.Get().Places
	var lon, lat float64
	for {
		p := places[int(math.Pow(r.Float64(), 1.5)*float64(min(1500, len(places))))]
		lon, lat, _ = geo.GreatCircle(p.Lon, p.Lat, r.Float64()*2*math.Pi, r.Float64()*600e3)
		if math.Abs(lat) < 68 {
			break
		}
	}
	name, best := "", math.Inf(1)
	for _, p := range places[:min(1500, len(places))] {
		if d := geo.Distance(lon, lat, p.Lon, p.Lat); d < best {
			name, best = p.Name, d
		}
	}
	size := 80e3 + 420e3*r.Float64()*r.Float64()
	stretch := 0.6 + 0.8*r.Float64()
	tilt := r.Float64() * math.Pi
	n := 4 + r.IntN(4)
	poly := make([][2]float64, n)
	prev := lon
	for i := range poly {
		a := 2 * math.Pi * (float64(i) + 0.25*r.Float64()) / float64(n)
		x, y := size*math.Cos(a), size*stretch*math.Sin(a)
		lo, la, _ := geo.GreatCircle(lon, lat, math.Atan2(x, y)+tilt, math.Hypot(x, y))
		prev += geo.WrapLon(lo - prev)
		poly[i] = [2]float64{math.Round(prev*1e4) / 1e4, math.Round(la*1e4) / 1e4}
	}
	dur := time.Duration(30+r.IntN(210)) * time.Minute
	return wire.Task{
		ID: fmt.Sprintf("TASK-%05d", k.next), Name: name + " area", Polygon: poly,
		Start: start.Truncate(time.Minute), End: start.Truncate(time.Minute).Add(dur),
		Priority: 1 + r.IntN(3), Status: "planned", Version: 1, Updated: now,
	}
}

// Tasks returns the latest version of every task changed after since.
func (k *Tasker) Tasks(since time.Time) []wire.Task {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]wire.Task, 0, len(k.order))
	for _, id := range k.order {
		if t := k.tasks[id]; t.Updated.After(since) {
			out = append(out, *t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// region is a task outline prepared for point tests.
type region struct {
	pts        [][2]float64
	x0, x1     float64
	y0, y1     float64
	start, end int64
}

func newRegion(t *wire.Task) region {
	r := region{pts: t.Polygon, x0: 1e9, x1: -1e9, y0: 1e9, y1: -1e9, start: t.Start.Unix(), end: t.End.Unix()}
	for _, p := range t.Polygon {
		r.x0, r.x1 = math.Min(r.x0, p[0]), math.Max(r.x1, p[0])
		r.y0, r.y1 = math.Min(r.y0, p[1]), math.Max(r.y1, p[1])
	}
	return r
}

func (r *region) contains(lon, lat float64) bool {
	if lat < r.y0 || lat > r.y1 {
		return false
	}
	for lon < r.x0 {
		lon += 360
	}
	for lon > r.x1 {
		lon -= 360
	}
	if lon < r.x0 {
		return false
	}
	in := false
	j := len(r.pts) - 1
	for i := range r.pts {
		a, b := r.pts[i], r.pts[j]
		if (a[1] > lat) != (b[1] > lat) && lon < (b[0]-a[0])*(lat-a[1])/(b[1]-a[1])+a[0] {
			in = !in
		}
		j = i
	}
	return in
}
