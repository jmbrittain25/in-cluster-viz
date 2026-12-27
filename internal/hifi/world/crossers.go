package world

import (
	"fmt"
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Two kinds of entity change their domain: amphibious vehicles, which drive to a
// beach, swim and drive on, and seaplanes, which also have wheels.

// ---- amphibious vehicles

type amphibian struct {
	driver
	num  int
	swim float64
	c    int // number of the crossing that it uses
	side int // 0 or 1: the shore it lives on at present
	at   int // stop
}

// banks lists for either end of a crossing the stops that can be reached from
// there by road within some 120 km.
func (w *World) banks(c int) (o [2][]int) {
	n := w.geo.roads
	x := w.geo.Crossings[c]
	for side, p := range [2][2]float64{{x[0], x[1]}, {x[6], x[7]}} {
		k := n.nearest(p)
		for i := range n.stops {
			s := &n.stops[i]
			if n.part[s.node] == n.part[k] && geo.Distance(s.lon, s.lat, p[0], p[1]) < 120e3 {
				o[side] = append(o[side], i)
			}
		}
	}
	return
}

func (n *roadNet) nearest(p [2]float64) int32 {
	best, at := 1e9, int32(-1)
	for i := range n.lon {
		if d := math.Hypot((n.lon[i]-p[0])*0.81, n.lat[i]-p[1]); d < best {
			best, at = d, int32(i)
		}
	}
	return at
}

func (a *amphibian) next(w *World, m *mover, st *State) {
	for range 10 {
		if a.cross(w, m) {
			m.queue = append(m.queue, stay(3600*(0.7+2.5*m.r.Float64()), parked, wire.Ground, m.have.site))
			return
		}
	}
	m.queue = append(m.queue, stay(1800, parked, wire.Ground, m.have.site))
}

func (a *amphibian) cross(w *World, m *mover) bool {
	n, r := w.geo.roads, m.r
	banks := w.banks(a.c)
	to := banks[1-a.side]
	k := to[r.IntN(len(to))]
	s := w.park(k, w.entities[a.num].Length, true, m)
	if s == nowhere || k == a.at {
		return false
	}
	x := w.geo.Crossings[a.c]
	if a.side == 1 {
		x = [8]float64{x[6], x[7], x[4], x[5], x[2], x[3], x[0], x[1]}
	}
	t := trip{w: w, d: &a.driver}
	from, not := t.leave(m.have)
	in, out := n.nearest([2]float64{x[0], x[1]}), n.nearest([2]float64{x[6], x[7]})
	way := w.router.route(from, in, not)
	door, after := w.door(s)
	on := w.router.route(out, door, -1)
	if way == nil || on == nil || len(on) > 1 && on[len(on)-2] == after {
		return false
	}
	t.roads(way, r)
	t.cs[len(t.cs)-1].mark, t.cs[len(t.cs)-1].v = markField, 5
	// Down the beach, across, and up the other side.
	mid := [2]float64{(x[2] + x[4]) / 2, (x[3] + x[5]) / 2}
	x[2], x[3] = shore([2]float64{x[0], x[1]}, mid)
	x[4], x[5] = shore([2]float64{x[6], x[7]}, mid)
	h := dir(x[2], x[3], x[4], x[5])
	sin, cos := math.Sincos(h)
	at := func(lon, lat, d float64) (float64, float64) { return geo.Step(lon, lat, d*sin, d*cos) }
	if geo.Distance(x[0], x[1], x[2], x[3]) > 90 {
		lon, lat := at(x[2], x[3], -55)
		t.add(lon, lat, 15, 2.2, markRamp)
	} else {
		t.cs[len(t.cs)-1].mark, t.cs[len(t.cs)-1].v = markRamp, 2.2
	}
	t.add(x[2], x[3], 30, 1.6, markWater)
	lon, lat := at(x[2], x[3], 40)
	t.add(lon, lat, 30, a.swim, markWater)
	lon, lat = at(x[4], x[5], -40)
	t.add(lon, lat, 30, 1.6, markWater)
	t.add(x[4], x[5], 30, 1.8, markRamp)
	lon, lat = at(x[4], x[5], 55)
	t.add(lon, lat, 15, 5, markField)
	t.roads(on, r)
	t.enter(s)
	site := m.have.site
	w.take(m, a.num, s)
	m.queue = append(m.queue, t.finish(site, s.site, r)...)
	a.side, a.at = 1-a.side, k
	return true
}

// shore is where a straight way from land last leaves it, just beyond the edge.
func shore(a, b [2]float64) (lon, lat float64) {
	n := int(geo.Distance(a[0], a[1], b[0], b[1]) / 4)
	at := func(i int) (float64, float64) {
		u := float64(i) / float64(n)
		return a[0] + (b[0]-a[0])*u, a[1] + (b[1]-a[1])*u
	}
	for i := n; i > 0; i-- {
		if lon, lat := at(i - 1); !IsWater(lon, lat) {
			return at(i)
		}
	}
	return b[0], b[1]
}

// beach levels the way at the water: a ramp of 55 m from the shore down to it.
func beach(p path, mark func(i int) int) {
	n := len(p)
	for i := 0; i < n; i++ {
		if mark(i) != markWater {
			continue
		}
		a, b := i, i
		for b+1 < n && mark(b) == markWater {
			b++
		}
		level := float32(lakeLevel((p[a].lon+p[b].lon)/2, (p[a].lat+p[b].lat)/2))
		// The land side of each ramp keeps its height.
		up := func(from, step int) {
			end := from
			for end+step >= 0 && end+step < n && math.Abs(p[end].s-p[from].s) < 54 {
				end += step
			}
			for k := from; k != end; k += step {
				u := smooth(math.Abs(p[k].s-p[from].s) / math.Abs(p[end].s-p[from].s))
				p[k].z = level + (p[end].z-level)*float32(u)
			}
		}
		up(a, -1)
		up(b, 1)
		for k := a; k <= b; k++ {
			p[k].z = level
		}
		i = b
	}
	p.grade()
}

func (w *World) settleAmphibian(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	m.sway = newSway(e.Length, e.Width, m.r)
	for range 200 {
		c := m.r.IntN(len(w.geo.Crossings))
		b := w.banks(c)
		if len(b[0]) == 0 || len(b[1]) == 0 {
			continue
		}
		side := m.r.IntN(2)
		k := b[side][m.r.IntN(len(b[side]))]
		s := w.park(k, e.Length, true, m)
		if s == nowhere {
			continue
		}
		w.place(m, st, s)
		m.plan = &amphibian{num: num, c: c, side: side, at: k, swim: e.Class.Slow,
			driver: driver{factor: 0.92 + 0.08*m.r.Float64(), top: 0.95 * e.Class.Max, side: 1.5, up: 0.8, down: 1.3, tight: 7, calm: true}}
		m.act = stay(3600*3*m.r.Float64(), parked, wire.Ground, s.site)
		return nil
	}
	return fmt.Errorf("no crossing with roads on both sides")
}

// ---- seaplanes

type flyingBoat struct {
	*airframe
	num int
	at  int // site: a port with a ramp or an airfield
}

// harbours lists the ports with a ramp and a stretch of water to fly from.
func (w *World) harbours() []int {
	var o []int
	for i, s := range w.geo.Sites {
		if len(s.Run) == 4 && s.Run[3] > 60 {
			o = append(o, i)
		}
	}
	return o
}

// lagoon is the water runway of a port, used against the wind.
func (w *World) lagoon(p *place) *strip {
	r := &strip{lon: p.Run[0], lat: p.Run[1], head: p.Run[2] * geo.Deg, length: 3200, water: true}
	o := w.sky.at(r.lon, r.lat, w.Now(), true)
	if s, c := math.Sincos(r.head); o.WindE*s+o.WindN*c > 0 {
		r.head += math.Pi
	}
	return r
}

// slip is the way between a place on the ramp and the water in front of it.
func (f *flyingBoat) slip(p *place, slot int, down bool) path {
	o := p.Slots[slot].O
	var cs []corner
	for k := 0; k < 9; k += 3 {
		lon, lat := p.ll(o[k], o[k+1])
		cs = append(cs, corner{lon: lon, lat: lat, r: 20, ramp: 5, v: 1.5, mark: k / 3})
	}
	if !down {
		slices.Reverse(cs)
	}
	shore := legLength(cs[0], cs[1])
	q := trace(cs, 8).path
	q.level(1.8, 0.2)
	for i := range q {
		k := &q[i]
		x := k.s - shore // beyond the shore on the way down
		if !down {
			x = -x
		}
		k.z = float32(p.Alt * (1 - smooth((x+16)/28)))
		k.phase, k.dom = ramp, wire.Ground
		if x >= -0.01 && down || x > 0.01 {
			k.dom = wire.Maritime
		}
	}
	q.grade()
	return q
}

// channel is the way from the ramp's front to open water.
func channel(p *place, slot int) [][2]float64 {
	o := p.Slots[slot].O
	var way [][2]float64
	for k := 6; k+2 < len(o); k += 3 {
		lon, lat := p.ll(o[k], o[k+1])
		way = append(way, [2]float64{lon, lat})
	}
	for i, a := range p.Approach {
		if i > 0 {
			way = append(way, [2]float64{a[0], a[1]})
		}
	}
	return way
}

func (f *flyingBoat) next(w *World, m *mover, st *State) {
	h := w.localHour(m.now(w), st.Lon)
	if h > 5.5 && h < 18 {
		for range 10 {
			if f.fly(w, m, st) {
				return
			}
		}
	}
	m.queue = append(m.queue, stay(1500+1500*m.r.Float64(), parked, wire.Ground, f.at))
}

func (f *flyingBoat) fly(w *World, m *mover, st *State) bool {
	r, e := m.r, &w.entities[f.num]
	c := w.harbours()
	if r.Float64() < 0.25 {
		c = w.fields(false, f.airframe, e.Width*0.92)
	}
	to := c[r.IntN(len(c))]
	p, q := w.geo.Sites[f.at], w.geo.Sites[to]
	if to == f.at || geo.Distance(p.Lon, p.Lat, q.Lon, q.Lat) > 450e3 {
		return false
	}
	var s spot
	if q.Air != nil {
		s = w.stand(to, e, m)
	} else {
		s = w.find(to, "ramp", e.Length, r)
	}
	if s == nowhere {
		return false
	}
	fl := flight{f: f.airframe, level: f.floor + (f.top-f.floor)*r.Float64(), surface: wire.Maritime, surface2: wire.Maritime}
	var before, after []act
	at := f.at
	if p.Air == nil {
		fl.from = w.lagoon(p)
		fl.start = -fl.from.length/2 + 90
		way := channel(p, m.have.slot)
		for _, x := range way {
			fl.out = append(fl.out, taxiCorner(x, 40, 5))
		}
		a := fl.from.at(-fl.from.length/2-60, -160)
		b := fl.from.at(-fl.from.length/2-60, 0)
		if !wetWay(way[len(way)-1], a) || !wetWay(a, b) {
			return false
		}
		fl.out = append(fl.out, taxiCorner(a, 70, 5), taxiCorner(b, 60, 5))
		down := move(f.slip(p, m.have.slot, true))
		down.site, down.leave, down.free = at, far, far
		head := w.slot(m.have).Heading
		before = []act{{turn: true, head: head, z: st.Alt, dur: 90, phase: taxi, dom: wire.Ground, site: at}, down, stay(120, moored, wire.Maritime, at)}
	} else {
		way := w.into(p, false)
		fl.from, fl.surface = p.runway(way), wire.Ground
		fl.start = -p.Air.Len/2 + lineUp
		var push path
		push, fl.out = w.taxiOut(p, m.have.slot, e.Length, way)
		b := move(push)
		b.site, b.leave, b.free = at, far, far
		before = []act{b, stay(90, pushback, wire.Ground, at)}
	}
	if q.Air == nil {
		fl.to = w.lagoon(q)
		fl.exit = -fl.to.length/2 + 384 + f.final*f.final/(2*f.stop) + 250
		way := channel(q, s.slot)
		slices.Reverse(way)
		a := fl.to.at(fl.exit+80, -170)
		if !wetWay(fl.to.at(fl.exit, 0), a) || !wetWay(a, way[0]) {
			return false
		}
		fl.back = []corner{taxiCorner(a, 70, 5)}
		for _, x := range way {
			fl.back = append(fl.back, taxiCorner(x, 40, 5))
		}
		up := move(f.slip(q, s.slot, false))
		up.site, up.leave = to, far
		after = []act{stay(60, moored, wire.Maritime, to), {turn: true, head: w.slot(s).Heading + math.Pi, z: 0, dur: 40, phase: moored, dom: wire.Maritime, site: to}, up}
	} else {
		way := w.into(q, true)
		fl.to, fl.surface2 = q.runway(way), wire.Ground
		fl.exit, fl.back = w.taxiIn(q, s.slot, e.Length, way, 900+f.final*f.final/(2*f.stop))
	}
	path := fl.build(w)
	if path == nil {
		return false
	}
	if p.Air == nil {
		// Off the ramp it lies across the way out: turn on the water first.
		before = append(before, act{turn: true, head: float64(path[0].course), dur: 40, phase: moored, dom: wire.Maritime, site: at})
	}
	fly := move(path)
	fly.site, fly.to, fly.arrive = at, to, far
	for i := range path {
		if fly.leave == 0 && path[i].dom == wire.Air {
			fly.leave = path[i].s
		}
		if path[i].dom == wire.Air {
			fly.arrive = path[min(i+1, len(path)-1)].s
		}
	}
	w.take(m, f.num, s)
	m.queue = append(append(append(m.queue, before...), fly), after...)
	m.queue = append(m.queue, stay(3600*(0.6+2*r.Float64()), parked, wire.Ground, to))
	f.at = to
	return true
}

// wetWay reports whether a straight way lies on water.
func wetWay(a, b [2]float64) bool {
	n := int(geo.Distance(a[0], a[1], b[0], b[1])/60) + 1
	for i := 0; i <= n; i++ {
		u := float64(i) / float64(n)
		if !IsWater(a[0]+(b[0]-a[0])*u, a[1]+(b[1]-a[1])*u) {
			return false
		}
	}
	return true
}

func (w *World) settleSeaplane(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	a := airframes["seaplane"]
	c := w.harbours()
	for range 200 {
		k := c[m.r.IntN(len(c))]
		s := w.find(k, "ramp", e.Length, m.r)
		if s == nowhere {
			continue
		}
		w.place(m, st, s)
		st.Alt = w.sites[k].Alt
		m.plan = &flyingBoat{airframe: &a, num: num, at: k}
		m.act = stay(3600*2*m.r.Float64(), parked, wire.Ground, k)
		return nil
	}
	return fmt.Errorf("no ramp for another seaplane")
}

// settle gives an entity its place and its planner. It returns how many hours
// before the run it begins to live.
func (w *World) settle(num int) (hours float64, err error) {
	st := &w.states[num]
	st.Phase = "parked"
	switch w.entities[num].Class.ID {
	case "tracked_vehicle":
		return 10, w.settleTracked(num)
	case "radar_vehicle":
		return 10, w.settleRadar(num)
	case "amphibious_vehicle":
		return 10, w.settleAmphibian(num)
	case "helicopter":
		return 10, w.settleHelicopter(num)
	case "seaplane":
		return 12, w.settleSeaplane(num)
	}
	switch w.entities[num].Class.Kind {
	case wire.Ground:
		return 10, w.settleRoadUser(num)
	case wire.Maritime:
		return 44, w.settleShip(num)
	}
	return 12, w.settleAircraft(num)
}
