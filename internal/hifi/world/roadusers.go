package world

import (
	"fmt"
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// roadUser is a car, lorry or bus that goes between towns and sites.
type roadUser struct {
	driver
	num   int
	at    int // number of the stop it is at
	home  int
	reach float64 // metres: how far trips go
	rest  float64 // seconds between trips at the busiest time
	kerb  bool    // can park in a street
	night float64 // activity at night as a share of the busiest time
}

// rhythm is how busy the roads are at a local solar hour, 0 to 1: two rush
// hours, less at midday and little at night.
func rhythm(hour, night float64) float64 {
	b := func(at, wide float64) float64 {
		d := math.Abs(math.Remainder(hour-at, 24))
		return math.Exp(-d * d / (2 * wide * wide))
	}
	return min(1, night+(1-night)*(0.8*b(8, 1.5)+0.85*b(17.5, 2)+0.55*b(12.8, 2.8)))
}

func (w *World) localHour(sec, lon float64) float64 {
	t := w.at(sec)
	return math.Mod(float64(t.Hour())+float64(t.Minute())/60+lon/15+24, 24)
}

// pause draws a time to stand, longer at night.
func (w *World) pause(m *mover, lon, rest, night float64) float64 {
	const step = 600.0
	t := 240 + step*m.r.Float64()
	for t < 86400 && m.r.Float64() > step/rest*rhythm(w.localHour(m.now(w)+t, lon), night) {
		t += step
	}
	return t
}

func (m *mover) now(w *World) float64 { return float64(w.sec) }

// park looks for a free place at a stop.
func (w *World) park(stop int, length float64, kerb bool, m *mover) spot {
	s := &w.geo.roads.stops[stop]
	if s.site >= 0 {
		return w.find(s.site, "parking", length, m.r)
	}
	if kerb {
		for range 12 {
			if k := m.r.IntN(len(w.kerbs[stop])); !w.kerbs[stop][k] {
				return spot{-1, -1, stop, k}
			}
		}
	}
	return nowhere
}

// place stands an entity in a spot.
func (w *World) place(m *mover, st *State, s spot) {
	w.take(m, st.Num, s)
	st.Domain, st.Site = wire.Ground, s.site
	if s.site >= 0 {
		p, l := w.geo.Sites[s.site], w.slot(s)
		st.Lon, st.Lat = p.ll(l.E, l.N)
		st.Heading, st.Alt = l.Heading, ground().relief(st.Lon, st.Lat)
	} else {
		st.Lon, st.Lat, st.Heading, _, _ = w.kerbAt(s)
		st.Alt = max(1, ground().relief(st.Lon, st.Lat))
	}
}

// drive plans a way by road from the present spot to another. It books that spot.
func (w *World) drive(m *mover, d *driver, num int, to spot) []act {
	t := trip{w: w, d: d}
	a, not := t.leave(m.have)
	b, next := w.door(to)
	if a < 0 || b < 0 {
		return nil
	}
	nodes := w.router.route(a, b, not)
	if nodes == nil || len(nodes) > 1 && nodes[len(nodes)-2] == next {
		return nil
	}
	if len(nodes) == 1 && m.have.site < 0 && to.site < 0 && not == next {
		return nil // it would have to turn round in the street
	}
	t.roads(nodes, m.r)
	t.enter(to)
	from := m.have.site
	w.take(m, num, to)
	return t.finish(from, to.site, m.r)
}

func (u *roadUser) next(w *World, m *mover, st *State) {
	n := w.geo.roads
	e := &w.entities[u.num]
	for range 6 {
		to := u.home
		if u.at == u.home || m.r.Float64() < 0.55 {
			to = n.pick(u.at, u.reach, m.r, func(s *stop) bool { return u.kerb || s.site >= 0 })
		}
		if to < 0 || to == u.at {
			continue
		}
		s := w.park(to, e.Length, u.kerb, m)
		if s == nowhere {
			continue
		}
		if acts := w.drive(m, &u.driver, u.num, s); acts != nil {
			u.at = to
			m.queue = append(m.queue, acts...)
			m.queue = append(m.queue, stay(w.pause(m, n.stops[to].lon, u.rest, u.night), parked, wire.Ground, s.site))
			return
		}
	}
	m.queue = append(m.queue, stay(900+1800*m.r.Float64(), parked, wire.Ground, m.have.site))
}

// settleRoadUser gives a vehicle its home and habits.
func (w *World) settleRoadUser(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	r, n := m.r, w.geo.roads
	u := &roadUser{num: num, driver: driver{factor: 0.88 + 0.24*r.Float64(), top: min(0.92*e.Class.Max, 1.45*e.Class.Cruise), side: 2.2, up: 1.6, down: 2.0, tight: 6}}
	u.kerb, u.night = true, 0.05
	switch e.Class.ID {
	case "car", "pickup":
		u.reach, u.rest = 16e3, 3300
		if r.Float64() < 0.2 {
			u.reach = 60e3
		}
	case "bus":
		u.reach, u.rest, u.side, u.up, u.down, u.tight = 45e3, 1500, 1.2, 0.9, 1.2, 9
	case "box_truck":
		u.reach, u.rest, u.night, u.side, u.up, u.down, u.tight = 40e3, 3600, 0.12, 1.6, 0.9, 1.5, 8
	default:
		u.reach, u.rest, u.night, u.side, u.up, u.down, u.tight, u.kerb = 130e3, 4200, 0.3, 1.2, 0.5, 1.2, 9, false
	}
	if e.Class.ID == "bus" {
		u.kerb = r.Float64() < 0.8
	}
	for range 400 {
		k := r.IntN(len(n.stops))
		if len(n.reach[k]) < 4 || r.Float64()*6 > n.stops[k].weight {
			continue
		}
		if s := w.park(k, e.Length, u.kerb, m); s != nowhere {
			u.home, u.at = k, k
			w.place(m, st, s)
			m.plan = u
			m.act = stay(w.pause(m, st.Lon, u.rest, 0.3), parked, wire.Ground, s.site)
			return nil
		}
	}
	return fmt.Errorf("no parking place for another %s", e.Class.Title)
}

// ---- military vehicles

// column is a group of tracked vehicles that belong together.
type column struct {
	driver
	members []int
	at      int // stop
	home    int
	orders  map[int][]act
	idle    map[int]bool
}

type tracked struct {
	num int
	c   *column
}

func (w *World) garrisons() []int {
	var o []int
	for i, s := range w.geo.roads.stops {
		if s.site >= 0 && w.geo.Sites[s.site].Use == "garrison" {
			o = append(o, i)
		}
	}
	return o
}

func (t *tracked) next(w *World, m *mover, st *State) {
	c := t.c
	if o := c.orders[t.num]; o != nil {
		delete(c.orders, t.num)
		c.idle[t.num] = false
		m.queue = append(m.queue, o...)
		return
	}
	c.idle[t.num] = true
	wait := stay(500+200*m.r.Float64(), parked, wire.Ground, m.have.site)
	if t.num == c.members[0] {
		h := w.localHour(m.now(w), st.Lon)
		switch x := m.r.Float64(); {
		case x < 0.035 && h > 4:
			c.march(w, m)
		case x < 0.05 && h > 6 && h < 17:
			c.exercise(w, m)
		}
	}
	m.queue = append(m.queue, wait)
}

func (c *column) ready() bool {
	for _, k := range c.members {
		if !c.idle[k] || c.orders[k] != nil {
			return false
		}
	}
	return true
}

// march moves the whole column to another place by road, some 60 m apart.
func (c *column) march(w *World, lead *mover) {
	n := w.geo.roads
	if !c.ready() {
		return
	}
	to := c.home
	if c.at == c.home {
		to = n.pick(c.at, 60e3, lead.r, func(s *stop) bool { return s.site >= 0 && w.geo.Sites[s.site].Kind == "ground" })
	}
	if to < 0 || to == c.at {
		return
	}
	var acts [][]act
	var reach []float64 // seconds from setting off to the gate
	most := 0.0
	for _, k := range c.members {
		m := &w.movers[k]
		s := w.park(to, w.entities[k].Length, false, m)
		if s == nowhere {
			break
		}
		a := w.drive(m, &c.driver, k, s)
		if a == nil {
			break
		}
		acts = append(acts, a)
		reach = append(reach, a[0].path.duration(0, a[0].leave))
		most = max(most, reach[len(reach)-1])
	}
	gap := 60 / (c.top * c.factor)
	for i, a := range acts {
		k := c.members[i]
		begin := float64(w.sec) + 900 + most - reach[i] + gap*float64(i)
		c.orders[k] = c.after(w, k, begin, a)
	}
	c.at = to
	// Those who found no room stay behind and drop out of the column.
	c.members = c.members[:len(acts)]
}

// after makes the orders to set off at a moment and then stand by.
func (c *column) after(w *World, num int, begin float64, a []act) []act {
	return append(append([]act{{wait: true, until: begin, phase: parked, dom: wire.Ground, site: w.states[num].Site}}, a...), stay(3600, parked, wire.Ground, w.movers[num].have.site))
}

// exercise sends the column across country near its garrison for an hour or two.
func (c *column) exercise(w *World, lead *mover) {
	if !c.ready() {
		return
	}
	p := w.geo.Sites[w.geo.roads.stops[c.at].site]
	for i, k := range c.members {
		m := &w.movers[k]
		t := trip{w: w, d: &c.driver}
		s := m.have
		t.inside(p, p.Slots[s.slot].O)
		lon, lat := p.ll(p.Gate[0], p.Gate[1])
		pts := w.wander(m, lon, lat, 3500, 6+m.r.IntN(8))
		if pts == nil {
			continue
		}
		for _, q := range pts {
			t.add(q[0], q[1], 25, 4+3*m.r.Float64(), markField)
		}
		t.inside(p, p.Slots[s.slot].I)
		a := t.finish(s.site, s.site, m.r)
		for j := range a {
			a[j].free = far
		}
		c.orders[k] = c.after(w, k, float64(w.sec)+900+30*float64(i), a)
	}
}

// wander draws points of a way over dry open land around a place, or nil.
func (w *World) wander(m *mover, lon, lat, within float64, n int) [][2]float64 {
	var o [][2]float64
	at := [2]float64{lon, lat}
	for range n * 12 {
		if len(o) == n {
			break
		}
		a, d := m.r.Float64()*2*math.Pi, within*math.Sqrt(m.r.Float64())
		if d < 400 {
			continue
		}
		x, y := geo.Step(lon, lat, d*math.Sin(a), d*math.Cos(a))
		if geo.Distance(at[0], at[1], x, y) > 250 && w.open(at, [2]float64{x, y}) {
			o = append(o, [2]float64{x, y})
			at = o[len(o)-1]
		}
	}
	for len(o) > 0 && !w.open(at, [2]float64{lon, lat}) {
		o = o[:len(o)-1]
		if len(o) > 0 {
			at = o[len(o)-1]
		}
	}
	if len(o) == 0 {
		return nil
	}
	return o
}

// open reports whether a vehicle can cross the ground between two places: dry,
// not steep, and clear of sites.
func (w *World) open(a, b [2]float64) bool {
	d := geo.Distance(a[0], a[1], b[0], b[1])
	n := int(d/60) + 1
	last := ground().relief(a[0], a[1])
	for i := 1; i <= n; i++ {
		u := float64(i) / float64(n)
		x, y := a[0]+(b[0]-a[0])*u, a[1]+(b[1]-a[1])*u
		if IsWater(x, y) {
			return false
		}
		h := ground().relief(x, y)
		if math.Abs(h-last) > 0.25*d/float64(n) {
			return false
		}
		last = h
		if i < n {
			for k := range w.sites {
				s := &w.sites[k]
				if math.Abs(s.Lat-y) < 0.03 && math.Abs(s.Lon-x) < 0.04 && geo.Distance(s.Lon, s.Lat, x, y) < s.Radius*0.9 && (i > 5 || s.Kind != Ground) {
					return false
				}
			}
		}
	}
	return true
}

func (w *World) settleTracked(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	g := w.garrisons()
	var c *column
	// Fill the last column up to its size first.
	if num > 0 {
		if t, ok := w.movers[num-1].plan.(*tracked); ok && len(t.c.members) < 4+int(t.c.factor*1000)%7 {
			c = t.c
		}
	}
	for range 60 {
		k := g[m.r.IntN(len(g))]
		if c != nil {
			k = c.at
		}
		s := w.park(k, e.Length, false, m)
		if s == nowhere {
			c = nil
			continue
		}
		if c == nil {
			c = &column{at: k, home: k, orders: map[int][]act{}, idle: map[int]bool{},
				driver: driver{factor: 0.9 + 0.1*m.r.Float64(), top: 1.25 * e.Class.Cruise, side: 1.2, up: 0.5, down: 1, tight: 6, calm: true}}
		}
		c.members = append(c.members, num)
		w.place(m, st, s)
		m.plan = &tracked{num, c}
		m.act = stay(600*m.r.Float64(), parked, wire.Ground, s.site)
		return nil
	}
	return fmt.Errorf("the garrisons are full")
}

// radarTruck drives to a place off the road, sets up, and stands there with its
// radar on for hours. Then it packs up and goes somewhere else.
type radarTruck struct {
	driver
	num  int
	node int32 // of the road next to it
	back [][2]float64
}

func (u *radarTruck) next(w *World, m *mover, st *State) {
	n := w.geo.roads
	for range 40 {
		// Another road place 8 to 60 km away.
		k := int32(m.r.IntN(len(n.lon)))
		if d := geo.Distance(st.Lon, st.Lat, n.lon[k], n.lat[k]); d < 8e3 || d > 60e3 {
			continue
		}
		site, ok := w.verge(m, k)
		if !ok {
			continue
		}
		nodes := w.router.route(u.node, k, -1)
		if nodes == nil {
			continue
		}
		t := trip{w: w, d: &u.driver}
		t.add(st.Lon, st.Lat, 12, 2, markField)
		// It stands across the way out: move ahead first, then turn to the road.
		s, c := math.Sincos(st.Heading)
		lo, la := geo.Step(st.Lon, st.Lat, 14*s, 14*c)
		t.add(lo, la, 10, 3, markField)
		t.roads(nodes, m.r)
		t.add(site[0], site[1], 12, 3, markField)
		a := t.finish(-1, -1, m.r)
		u.node = k
		hours := 3 + 9*m.r.Float64()
		m.queue = append(m.queue, stay(600, setup, wire.Ground, -1))
		m.queue = append(m.queue, a...)
		m.queue = append(m.queue, stay(900, setup, wire.Ground, -1), stay(hours*3600, halted, wire.Ground, -1))
		return
	}
	m.queue = append(m.queue, stay(3600, halted, wire.Ground, -1))
}

// verge finds a dry and fairly level spot 90 to 220 m from a road node, away from
// other roads.
func (w *World) verge(m *mover, k int32) ([2]float64, bool) {
	n := w.geo.roads
	if len(n.arcs[k]) != 2 || n.arcs[k][0].kind >= street || n.arcs[k][1].kind >= street {
		return [2]float64{}, false
	}
	in := dir(n.lon[k], n.lat[k], n.lon[n.arcs[k][0].to], n.lat[n.arcs[k][0].to])
	out := dir(n.lon[k], n.lat[k], n.lon[n.arcs[k][1].to], n.lat[n.arcs[k][1].to])
	mid := in + wrap(out-in)/2 + math.Pi // on the outside of the bend
	d := 90 + 130*m.r.Float64()
	lon, lat := geo.Step(n.lon[k], n.lat[k], d*math.Sin(mid), d*math.Cos(mid))
	return [2]float64{lon, lat}, w.open([2]float64{n.lon[k], n.lat[k]}, [2]float64{lon, lat})
}

func (w *World) settleRadar(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	n := w.geo.roads
	for range 4000 {
		k := int32(m.r.IntN(len(n.lon)))
		if n.lon[k] < West+0.2 || n.lon[k] > East-0.2 || n.lat[k] < South+0.2 || n.lat[k] > North-0.2 || len(n.reach[0]) == 0 {
			continue
		}
		p, ok := w.verge(m, k)
		if !ok {
			continue
		}
		st.Lon, st.Lat, st.Alt = p[0], p[1], max(1, ground().relief(p[0], p[1]))
		st.Heading = dir(n.lon[k], n.lat[k], p[0], p[1])
		m.plan = &radarTruck{num: num, node: k, driver: driver{factor: 0.95, top: 0.9 * e.Class.Max, side: 1.3, up: 0.6, down: 1.2, tight: 9, calm: true}}
		m.act = stay(m.r.Float64()*8*3600, halted, wire.Ground, -1)
		return nil
	}
	return fmt.Errorf("no place for a radar")
}
