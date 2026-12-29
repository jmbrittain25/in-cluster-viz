package world

import (
	"cmp"
	"container/heap"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type World struct {
	start    time.Time
	sec      int64 // since start
	entities []Entity
	states   []State
	movers   []mover
	sites    []Site
	sky      *weather

	geo    *places
	router *router
	// taken holds for each slot of each site who has it or is on the way, as
	// number + 1.
	taken [][]int32
	kerbs [][]bool
	// strips are the runways' bookings: times at which one is in use.
	strips [][]float64
}

// act is one thing that an entity does: follow a path, stay, or turn or rise
// where it stands.
type act struct {
	path  path
	begin float64 // where on the path to start, metres
	dur   float64 // seconds to stay or turn
	wait  bool    // stay until a moment, in seconds since the start of the run
	until float64
	turn  bool
	gone  bool    // out of the region, where nothing can see it
	head  float64 // at the end of a turn
	z     float64
	phase phase // of a stay or turn
	dom   wire.Kind
	// Where it counts as being at a site: before leave and after arrive.
	site, to      int
	leave, arrive float64
	free          float64 // metres after which the old slot is free again
}

// spot is a slot of a site or a place at a kerb.
type spot struct {
	site, slot int // site -1: none
	town, kerb int // town -1: none
}

var nowhere = spot{-1, -1, -1, -1}

type mover struct {
	act
	began float64 // seconds since the start of the run
	i     int     // stretch of the path
	s, v  float64
	from  State // at the start of a turn
	queue []act
	have  spot
	old   spot // left, but not yet free
	r     *rand.Rand
	plan  planner
	sway  *sway // ships only
}

// planner decides what an entity does next: it fills the queue.
type planner interface {
	next(w *World, m *mover, st *State)
}

func Defaults() Config { return Config{Scale: 1} }

func New(cfg Config) (*World, error) {
	p := loadPlaces()
	w := &World{start: cfg.Start.UTC(), sites: p.sites, sky: newWeather(cfg.Seed, cfg.Start.UTC()), geo: p, router: newRouter(p.roads)}
	w.taken, w.strips = make([][]int32, len(w.sites)), make([][]float64, len(w.sites))
	for i := range w.sites {
		w.taken[i] = make([]int32, len(w.sites[i].Slots))
	}
	for _, s := range p.roads.stops {
		w.kerbs = append(w.kerbs, make([]bool, len(s.kerb)/2*kerbSpots))
	}
	var from []float64
	ids, taken := rand.New(rand.NewPCG(cfg.Seed, 0x6964656e74)), map[string]bool{}
	for i := range class.All {
		c := &class.All[i]
		n := int(math.Round(float64(c.Count) * cfg.Scale))
		if v, ok := cfg.Counts[c.ID]; ok {
			n = v
		}
		for range n {
			e := Entity{Num: len(w.entities), Class: c, ID: fmt.Sprintf("E-%05d", len(w.entities)+1)}
			r := rand.New(rand.NewPCG(cfg.Seed, 0x656e74697479<<16+uint64(e.Num)))
			dress(&e, r, ids, taken)
			m := mover{r: r, have: nowhere, old: nowhere}
			w.entities, w.states = append(w.entities, e), append(w.states, State{Num: e.Num, Domain: c.Kind, Site: -1})
			w.movers = append(w.movers, m)
			ago, err := w.settle(e.Num)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", e.ID, err)
			}
			w.movers[e.Num].from = w.states[e.Num]
			from = append(from, -ago*3600)
		}
	}
	w.warmUp(from)
	return w, nil
}

// event is when an entity's present act ends.
type event struct {
	t   float64
	num int
}
type events []event

func (h events) Len() int { return len(h) }
func (h events) Less(i, j int) bool {
	return cmp.Or(cmp.Compare(h[i].t, h[j].t), cmp.Compare(h[i].num, h[j].num)) < 0
}
func (h events) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *events) Push(x any)   { *h = append(*h, x.(event)) }
func (h *events) Pop() any {
	o := *h
	x := o[len(o)-1]
	*h = o[:len(o)-1]
	return x
}

// warmUp lets everybody live for some hours before the run begins, jumping from
// one act to the next, so that at the start ships are at sea and roads are busy.
func (w *World) warmUp(from []float64) {
	var q events
	for i, t := range from {
		w.movers[i].began = t
		q = append(q, event{t, i})
	}
	heap.Init(&q)
	for len(q) > 0 {
		x := heap.Pop(&q).(event)
		m, st := &w.movers[x.num], &w.states[x.num]
		w.sec = int64(math.Floor(x.t))
		w.finish(m, st)
		w.begin(m, st, x.t)
		if e := x.t + m.lasts(); e <= 0 {
			heap.Push(&q, event{math.Ceil(e), x.num})
		}
	}
	w.sec = 0
	for i := range w.movers {
		m, st := &w.movers[i], &w.states[i]
		if m.path != nil {
			w.advance(m, st, -m.began)
			m.path.put(m.i, m.s, st)
			w.whereabouts(m, st)
		} else if m.turn {
			m.pose(st, -m.began)
		}
		if m.sway != nil {
			m.sway.settle(w, m, st)
		}
		st.Pos = geo.ToECEF(st.Lon, st.Lat, st.Alt)
	}
}

// lasts is how long the act takes in all.
func (a *act) lasts() float64 {
	if a.path != nil {
		return a.path.duration(a.begin, a.path.length())
	}
	return a.dur
}

// finish puts an entity at the exact end of its act.
func (w *World) finish(m *mover, st *State) {
	switch {
	case m.path != nil:
		n := len(m.path) - 1
		m.path.put(n-1, m.path[n].s, st)
		st.VE, st.VN, st.VU = 0, 0, 0
		m.s, m.i = m.path[n].s, n-1
		w.release(m)
	case m.turn:
		m.pose(st, m.dur)
	case m.sway != nil:
		// Without the motion of the sea, which the next act adds again.
		st.Heading, st.Alt, st.VU = m.from.Heading, m.from.Alt, 0
		st.Pitch, st.Roll = m.from.Pitch, m.from.Roll
	}
}

// begin takes the next act, asking the planner when there is none.
func (w *World) begin(m *mover, st *State, t float64) {
	for tries := 0; len(m.queue) == 0; tries++ {
		m.plan.next(w, m, st)
		if tries > 3 {
			// No way anywhere: stay and try again later.
			m.queue = append(m.queue, act{dur: 1800, phase: phaseOf(st.Phase), dom: st.Domain, site: st.Site})
		}
	}
	m.act, m.queue = m.queue[0], m.queue[1:]
	m.began, m.from = t, *st
	m.i, m.s, m.v = 0, m.begin, 0
	if m.turn {
		m.head = st.Heading + wrap(m.head-st.Heading)
	}
	if m.path == nil {
		if m.wait {
			m.dur = max(1, m.until-t)
		}
		if m.gone {
			w.vanish(st)
		}
		st.Phase, st.Domain, st.Site = phaseNames[m.phase], m.dom, m.site
		st.VE, st.VN, st.VU = 0, 0, 0
		return
	}
	m.i = m.path.find(m.s)
	m.path.put(m.i, m.s, st)
	w.whereabouts(m, st)
}

// vanish puts an entity that has left the region far from any sensor's area, in
// the middle of the Atlantic.
func (w *World) vanish(st *State) {
	st.Lon, st.Lat, st.Alt, st.Heading, st.Pitch, st.Roll = -30, 0, 0, 0, 0, 0
	st.Site, st.Phase = -1, "away"
}

func phaseOf(name string) phase {
	for i, n := range phaseNames {
		if n == name {
			return phase(i)
		}
	}
	return parked
}

func (w *World) whereabouts(m *mover, st *State) {
	switch {
	case m.s < m.leave:
		st.Site = m.site
	case m.s >= m.arrive:
		st.Site = m.to
	default:
		st.Site = -1
	}
	if m.s > m.free {
		w.release(m)
	}
}

// advance moves along the path for dt seconds and reports whether it came to
// the end.
func (w *World) advance(m *mover, st *State, dt float64) bool {
	p := m.path
	for {
		a, b := &p[m.i], &p[m.i+1]
		h := b.s - a.s
		acc := float64(b.v2-a.v2) / (2 * h)
		v := math.Sqrt(max(0, float64(a.v2)+2*acc*(m.s-a.s)))
		ve := math.Sqrt(float64(b.v2))
		if v+ve < 0.02 {
			v, ve, acc = 0.01, 0.01, 0 // a standstill in mid path would last for ever
		}
		left := 2 * (b.s - m.s) / (v + ve)
		if left > dt {
			m.s = min(b.s, m.s+v*dt+acc*dt*dt/2)
			return false
		}
		dt -= left
		m.s = b.s
		if m.i++; m.i == len(p)-1 {
			m.i--
			return true
		}
	}
}

// pose is the attitude part way through a turn or a rise, with a soft start and
// end.
func (m *mover) pose(st *State, t float64) {
	u := min(1, t/m.dur)
	k := u * u * (3 - 2*u)
	st.Heading = m.from.Heading + (m.head-m.from.Heading)*k
	st.Alt = m.from.Alt + (m.z-m.from.Alt)*k
	st.VU = (m.z - m.from.Alt) * 6 * u * (1 - u) / m.dur
	st.Pitch, st.Roll = m.from.Pitch*(1-k), m.from.Roll*(1-k)
	st.Phase, st.Domain, st.Site = phaseNames[m.phase], m.dom, m.site
}

func (w *World) Now() time.Time     { return w.at(float64(w.sec)) }
func (w *World) Entities() []Entity { return w.entities }

func (w *World) at(sec float64) time.Time {
	return w.start.Add(time.Duration(sec * float64(time.Second)))
}

// States are those at Now, in the order of Entities. They change at each Step.
func (w *World) States() []State { return w.states }
func (w *World) Sites() []Site   { return w.sites }

// Step moves everything on by one second.
func (w *World) Step() {
	w.sec++
	now := float64(w.sec)
	for i := range w.movers {
		m := &w.movers[i]
		st := &w.states[i]
		switch {
		case m.path != nil:
			if w.advance(m, st, 1) {
				w.finish(m, st)
				w.begin(m, st, now)
			} else {
				m.path.put(m.i, m.s, st)
				w.whereabouts(m, st)
			}
		case now >= m.began+m.dur:
			w.finish(m, st)
			w.begin(m, st, now)
		case m.turn:
			m.pose(st, now-m.began)
		case m.sway == nil:
			continue // it stands still
		}
		if m.sway != nil {
			m.sway.step(w, m, st, now)
		}
		st.Pos = geo.ToECEF(st.Lon, st.Lat, st.Alt)
	}
}

// ---- slots

// find looks for a free slot of a kind that an entity of this length fits well.
func (w *World) find(site int, kind string, length float64, r *rand.Rand) spot {
	got, n := nowhere, 0
	for i := range w.sites[site].Slots {
		s := &w.sites[site].Slots[i]
		if s.Kind != kind || w.taken[site][i] != 0 || s.MaxLength < length || s.MaxLength > 3*length+4 {
			continue
		}
		// The tightest fit, and any of those with equal room.
		if n > 0 {
			best := w.sites[site].Slots[got.slot].MaxLength
			if s.MaxLength > best {
				continue
			}
			if s.MaxLength < best {
				n = 0
			}
		}
		if n++; r.IntN(n) == 0 {
			got = spot{site, i, -1, -1}
		}
	}
	return got
}

// take books a spot. The present one stays the entity's own until it has left.
func (w *World) take(m *mover, num int, s spot) {
	w.release(m)
	m.old, m.have = m.have, s
	if s.site >= 0 {
		w.taken[s.site][s.slot] = int32(num + 1)
	} else if s.town >= 0 {
		w.kerbs[s.town][s.kerb] = true
	}
}

func (w *World) release(m *mover) {
	if s := m.old; s.site >= 0 {
		w.taken[s.site][s.slot] = 0
	} else if s.town >= 0 {
		w.kerbs[s.town][s.kerb] = false
	}
	m.old = nowhere
}

func (w *World) slot(s spot) *Slot { return &w.sites[s.site].Slots[s.slot] }

// Weather at a place, for any time near the run.
func (w *World) Weather(lon, lat float64, t time.Time) Weather {
	return w.sky.at(lon, lat, t, IsWater(lon, lat))
}
