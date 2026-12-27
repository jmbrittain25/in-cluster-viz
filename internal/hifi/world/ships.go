package world

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// helm is how a ship handles.
type helm struct {
	length float64
	speed  float64 // at sea, m/s
	up     float64 // m/s2
	down   float64
	rate   float64 // fastest turn, radians a second
	wide   float64 // turning radius in ship lengths at speed
	ph     phase   // at sea
	slack  float64 // metres to starboard of the middle of a lane, where there is room
}

func newHelm(c *class.Class, length float64, u func() float64) helm {
	h := helm{length: length, speed: c.Cruise * (0.88 + 0.2*u()), wide: 4, ph: underway, slack: 150 + 1500*u()*u()}
	switch {
	case length > 150: // merchant ships need kilometres to stop
		h.up, h.down, h.rate = 0.012, 0.016, 0.5*geo.Deg
	case length > 80:
		h.up, h.down, h.rate, h.wide = 0.05, 0.06, 1.5*geo.Deg, 3.5
	case length > 30:
		h.up, h.down, h.rate, h.wide = 0.15, 0.2, 4*geo.Deg, 4
	case length > 15:
		h.up, h.down, h.rate, h.wide = 0.12, 0.2, 5*geo.Deg, 4
	default:
		h.up, h.down, h.rate, h.wide = 0.8, 1, 14*geo.Deg, 6
	}
	return h
}

func (h *helm) corner(lon, lat, v float64, ph phase) corner {
	r := max(h.wide*h.length, 60)
	if ph == manoeuvring {
		r = max(1.3*h.length, 15)
	}
	return corner{lon: lon, lat: lat, r: r, ramp: r * 0.5, v: v, mark: int(ph)}
}

// sail turns corners into a path at sea.
func (h *helm) sail(cs []corner, v0, v1 float64) path {
	marks := make([]phase, len(cs))
	for i := range cs {
		marks[i] = phase(cs[i].mark)
		cs[i].mark = i
	}
	d := trace(cs, 9000)
	p := d.path
	// Put knots where speed has to change on long legs.
	brake := h.speed * h.speed / (2 * h.down)
	var at []float64
	var leg []int
	for i := 1; i < len(p); i++ {
		if d.leg[i] != d.leg[i-1] || i == len(p)-1 {
			at = append(at, p[i].s-brake, p[i].s+brake)
		}
	}
	at = append(at, min(brake, p.length()*0.45))
	starts := make([]float64, len(cs))
	for i := len(p) - 1; i >= 0; i-- {
		starts[d.leg[i]] = p[i].s
	}
	p = p.refine(at...)
	k := 0
	for i := range p {
		for k+1 < len(cs) && p[i].s >= starts[k+1] && starts[k+1] > 0 {
			k++
		}
		leg = append(leg, k)
	}
	for i := range p {
		q := &p[i]
		v := cs[leg[i]].v
		if i > 0 {
			v = min(v, cs[leg[i-1]].v)
		}
		if b := math.Abs(float64(q.bend)); b > 1e-7 {
			v = min(v, h.rate/b)
		}
		q.v2, q.phase, q.dom = float32(v*v), marks[leg[i]], wire.Maritime
	}
	p.pace(v0, v1, h.up, h.down)
	return p
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// afloat makes a sea act: harbour parts count as being at the port.
func afloat(p path, from, to int) act {
	a := move(p)
	a.site, a.to = from, to
	first, last := len(p), 0
	for i := range p {
		if p[i].phase != manoeuvring {
			first, last = min(first, i), i
		}
	}
	switch {
	case first == len(p):
		a.leave = far
	default:
		if from >= 0 {
			a.leave = p[first].s
		}
		if to >= 0 {
			a.arrive = p[min(last+1, len(p)-1)].s
		}
	}
	return a
}

// swing turns a ship on the spot, as tugs and thrusters do.
func (h *helm) swing(from, to float64, site int, ph phase) (act, float64) {
	to = from + wrap(to-from)
	rate := h.rate * 0.6
	return act{turn: true, head: to, dur: math.Ceil(max(4, 1.5*math.Abs(to-from)/rate)), phase: ph, dom: wire.Maritime, site: site}, to
}

// dock holds the way between a berth and open water.
type dock struct {
	side act      // sideways between berth and fairway
	more []act    // turns, and going astern in narrow basins
	way  []corner // under way, from the turning place to open water
	head float64
}

func (w *World) wayOut(s spot) (p *place, o [][3]float64) {
	p = w.geo.Sites[s.site]
	v := p.Slots[s.slot].O
	for k := 0; k+2 < len(v); k += 3 {
		lon, lat := p.ll(v[k], v[k+1])
		o = append(o, [3]float64{lon, lat, v[k+2]})
	}
	return
}

// shove moves a ship sideways without turning it.
func (h *helm) shove(a, b [3]float64, head float64, site int) act {
	v := 0.35
	if h.length < 30 {
		v = 0.8
	}
	p := h.sail([]corner{h.corner(a[0], a[1], v, manoeuvring), h.corner(b[0], b[1], v, manoeuvring)}, 0, 0)
	p = p.even(6)
	p.level(v, 0.04)
	for i := range p {
		p[i].off = float32(head - float64(p[i].course))
	}
	m := move(p)
	m.site, m.leave, m.free = site, far, far
	return m
}

// even adds knots so that short manoeuvres have a middle at full speed.
func (p path) even(n int) path {
	var at []float64
	for i := 1; i < n; i++ {
		at = append(at, p.length()*float64(i)/float64(n))
	}
	return p.refine(at...)
}

// level sets one speed and paces the path from rest to rest.
func (p path) level(v, acc float64) {
	for i := range p {
		p[i].v2 = float32(v * v)
	}
	p.pace(0, 0, acc, acc)
}

// undock plans how a ship leaves its berth for open water.
func (w *World) undock(h *helm, s spot) dock {
	p, o := w.wayOut(s)
	head := w.slot(s).Heading
	d := dock{side: h.shove(o[0], o[1], head, s.site), head: head}
	rest := o[1:]
	k, back := h.turning(rest, head)
	if k > 0 {
		// Along the basin first, bow or stern ahead, whichever is nearer.
		c := dir(rest[0][0], rest[0][1], rest[1][0], rest[1][1])
		off := 0.0
		if back {
			off = math.Pi
		}
		a, now := h.swing(d.head, c+off, s.site, manoeuvring)
		d.more = append(d.more, a)
		b := h.basin(rest[:k+1], now-c, s.site)
		d.head = float64(b.path[len(b.path)-1].course + b.path[len(b.path)-1].off)
		d.more = append(d.more, b)
		rest = rest[k:]
	}
	d.way = append(h.fairway(rest), h.offing(p)...)
	a, now := h.swing(d.head, dir(d.way[0].lon, d.way[0].lat, d.way[1].lon, d.way[1].lat), s.site, manoeuvring)
	d.more, d.head = append(d.more, a), now
	return d
}

// turning finds the first place on the way out wide enough to swing the ship. If
// that is not the first, back says whether it gets there stern first.
func (h *helm) turning(way [][3]float64, head float64) (k int, back bool) {
	if len(way) < 2 {
		return 0, false
	}
	c := dir(way[0][0], way[0][1], way[1][0], way[1][1])
	back = math.Abs(wrap(c-head)) > math.Pi/2
	for i := range way {
		if way[i][2] >= 0.55*h.length {
			return i, back
		}
	}
	return len(way) - 1, back
}

// basin follows a way slowly with the heading at a fixed angle to it.
func (h *helm) basin(way [][3]float64, off float64, site int) act {
	v := 1.5
	var cs []corner
	for _, q := range way {
		cs = append(cs, h.corner(q[0], q[1], v, manoeuvring))
	}
	p := h.sail(cs, 0, 0).even(8)
	p.level(v, max(0.02, h.up))
	for i := range p {
		p[i].off = float32(off)
	}
	m := move(p)
	m.site, m.leave = site, far
	return m
}

// fairway is the part of the way inside the port.
func (h *helm) fairway(o [][3]float64) []corner {
	var cs []corner
	for i, q := range o {
		v := min(4.5, h.speed)
		if h.length > 100 {
			v = 3.2
		}
		if q[2] < 60 || i == 0 {
			v = min(v, 2.6)
		}
		cs = append(cs, h.corner(q[0], q[1], v, manoeuvring))
	}
	return cs
}

// offing is the way from the port's mouth to open water.
func (h *helm) offing(p *place) []corner {
	var cs []corner
	for i, q := range p.Approach {
		if i > 0 || len(p.Approach) == 1 {
			cs = append(cs, h.near(q, min(h.speed, 6)))
		}
	}
	return cs
}

// near is a corner close to land: a wide turn back there would go ashore.
func (h *helm) near(q [3]float64, v float64) corner {
	c := h.corner(q[0], q[1], v, h.ph)
	c.r = min(c.r, 0.4*q[2])
	c.ramp = c.r / 2
	return c
}

// moor is undock in reverse: the last part of a way in, and what follows it.
func (w *World) moor(h *helm, s spot) (way []corner, after func(head float64) []act) {
	p, o := w.wayOut(s)
	want := w.slot(s).Heading
	in := o[1:]
	k, back := h.turning(in, want+math.Pi)
	flip := func(c []corner) []corner {
		slices.Reverse(c)
		// Speed and phase belong to the leg that follows a corner.
		for i := 0; i+1 < len(c); i++ {
			c[i].v, c[i].mark, c[i].r, c[i].ramp = c[i+1].v, c[i+1].mark, c[i+1].r, c[i+1].ramp
		}
		return c
	}
	way = flip(append(h.fairway(in[k:]), h.offing(p)...))
	return way, func(head float64) []act {
		var out []act
		if k > 0 {
			leg := slices.Clone(in[:k+1])
			slices.Reverse(leg)
			c := dir(leg[0][0], leg[0][1], leg[1][0], leg[1][1])
			off := 0.0
			if back {
				off = math.Pi
			}
			a, now := h.swing(head, c+off, s.site, manoeuvring)
			b := h.basin(leg, now-c, s.site)
			e := b.path[len(b.path)-1]
			head = float64(e.course + e.off)
			out = append(out, a, b)
		}
		a, now := h.swing(head, want, s.site, manoeuvring)
		return append(out, a, h.shove(o[1], o[0], now, s.site))
	}
}

// lane adds a sea route, keeping to starboard of its middle.
func (w *World) lane(h *helm, a, b int) []corner {
	l := w.geo.lane(a, b)
	var cs []corner
	for i, q := range l {
		v := h.speed
		width := q[2]
		if i > 0 {
			width = min(width, l[i-1][2])
		}
		switch {
		case q[2] < 260: // the canal: 14 to 16 km/h
			v = min(v, 4.2)
		case q[2] < 900:
			v = min(v, 6.5)
		}
		var in, out float64
		if i > 0 {
			in = dir(l[i-1][0], l[i-1][1], q[0], q[1])
		}
		if i+1 < len(l) {
			out = dir(q[0], q[1], l[i+1][0], l[i+1][1])
		}
		if i == 0 || i+1 == len(l) {
			cs = append(cs, h.near(q, v)) // where approaches and gates join
			continue
		}
		half := wrap(out-in) / 2
		side := min(h.slack, 0.33*width)
		s, c := math.Sincos(in + half + math.Pi/2)
		lon, lat := geo.Step(q[0], q[1], side*s, side*c)
		k := h.corner(lon, lat, v, h.ph)
		if width > 1500 {
			k.r = max(k.r, 1500) // no need to turn hard in open water
			k.ramp = k.r / 3
		}
		// A turn cuts its corner by r (1/cos - 1): stay well clear of land there.
		k.r = min(k.r, 0.3*width/max(1e-4, 1/max(0.05, math.Cos(half))-1))
		k.ramp = min(k.ramp, k.r/2)
		cs = append(cs, k)
	}
	return cs
}

// ---- merchant ships and ferries

type trader struct {
	helm
	num   int
	use   string // letters of the ports that take it
	at    int    // site of the port, or -1 when away
	ends  []int  // the ports of a ferry
	waits int
}

func (w *World) ports(use string) []int {
	var o []int
	for i, s := range w.geo.Sites {
		if s.Kind == "port" && strings.ContainsAny(portUse[s.Name], use) {
			o = append(o, i)
		}
	}
	return o
}

// portUse: c containers, b bulk, t tankers, f ferries, n state ships, s small craft.
var portUse = map[string]string{
	"Piraeus containers": "ccb", "Piraeus ferries": "ffs", "Thessaloniki": "cbf", "Heraklion": "cfs", "Souda": "fnb", "Rhodes": "fs", "Kavala": "fs", "Volos": "bfs",
	"Alexandroupoli": "fbs", "Lavrio": "fs", "Izmir": "cbf", "Aliaga": "tbc", "Antalya": "cbs", "Mersin": "cbf", "Iskenderun": "bnt", "Tasucu": "fs", "Bandirma": "bf",
	"Gemlik": "cb", "Limassol": "cfn", "Larnaca": "ts", "Haifa": "cbn", "Ashdod": "cb", "Beirut": "cb", "Tripoli": "bs", "Latakia": "cb", "Tartus": "bt",
	"Alexandria": "cbfn", "Dekheila": "cbt", "Damietta": "cbt", "Port Said East": "cc", "Marsa Matruh": "ns", "Tobruk": "tbs",
}

func (t *trader) next(w *World, m *mover, st *State) {
	e := &w.entities[t.num]
	if st.Phase == "away" {
		t.at = -1
	}
	// Go by the place, too: a phase such as adrift can follow anchoring.
	lying := st.Phase == "anchored" || t.at >= 0 && m.have != nowhere && w.slot(m.have).Kind == "anchorage"
	to, gate := -1, -1
	switch {
	case t.ends != nil:
		to = t.ends[b2i(t.at == t.ends[0])]
	case lying && m.r.Float64() < 0.75 && t.waits < 6:
		to = t.at // it waited for a berth here
	case t.at >= 0 && m.r.Float64() < 0.45, t.at < 0 && m.r.Float64() < 0.4:
		gate = pickGate(m)
	default:
		c := w.ports(t.use)
		to = c[m.r.IntN(len(c))]
	}
	if to == t.at && !lying {
		return
	}
	// A berth if there is one, or a place to wait.
	s := nowhere
	if to >= 0 {
		wait := to != t.at && t.ends == nil && m.r.Float64() < 0.25
		if !wait {
			s = w.find(to, "berth", e.Length, m.r)
		}
		if s == nowhere && to != t.at {
			s = w.find(to, "anchorage", e.Length, m.r)
		}
		if s == nowhere {
			t.waits++
			m.queue = append(m.queue, stay(5400, phaseOf(st.Phase), wire.Maritime, st.Site))
			return
		}
	}
	t.waits = 0

	var cs []corner
	var before []act
	from, v0, start := t.at, 0.0, -1
	switch {
	case t.at < 0:
		start = len(w.ports("cbtfns")) + pickGate(m)
		if gate >= 0 && start == len(w.ports("cbtfns"))+gate {
			return
		}
		v0 = t.speed
	case lying:
		start = w.geo.Sites[t.at].open
		cs = append(cs, t.corner(st.Lon, st.Lat, min(5, t.speed), t.ph))
	default:
		start = w.geo.Sites[t.at].open
		d := w.undock(&t.helm, m.have)
		before = append(append(before, d.side), d.more...)
		cs = d.way
	}
	end, v1 := 0, 0.0
	if gate >= 0 {
		end, v1 = len(w.ports("cbtfns"))+gate, t.speed
	} else {
		end = w.geo.Sites[to].open
	}
	if start != end {
		l := w.lane(&t.helm, start, end)
		if l == nil {
			return
		}
		if n := len(cs); n > 0 {
			if !lying {
				cs[n-1].v = l[0].v
				l = l[1:]
			}
		}
		cs = append(cs, l...)
	} else if lying {
		p := w.geo.Sites[to].Approach
		q := p[len(p)-1]
		cs = append(cs, t.corner(q[0], q[1], min(5, t.speed), t.ph))
	}
	var after func(float64) []act
	switch {
	case gate >= 0:
	case w.slot(s).Kind == "anchorage":
		p := w.geo.Sites[to]
		lon, lat := p.ll(w.slot(s).E, w.slot(s).N)
		cs[len(cs)-1].v = min(5, t.speed)
		cs = append(cs, t.corner(lon, lat, 3, t.ph))
	default:
		var way []corner
		way, after = w.moor(&t.helm, s)
		cs = append(cs[:len(cs)-1], way...)
	}
	if lying {
		a, _ := t.swing(st.Heading, dir(cs[0].lon, cs[0].lat, cs[1].lon, cs[1].lat), t.at, anchored)
		before = append(before, a)
	}
	p := t.sail(cs, v0, v1)
	w.take(m, t.num, s)
	m.queue = append(m.queue, before...)
	m.queue = append(m.queue, afloat(p, from, to))
	last := p[len(p)-1]
	t.at = to
	switch {
	case gate >= 0:
		m.queue = append(m.queue, act{gone: true, dur: math.Ceil(3600 * (2 + 14*m.r.Float64())), phase: away, dom: wire.Maritime, site: -1})
	case after == nil:
		// It comes to lie with the bow into the wind.
		wind := w.sky.at(last.lon, last.lat, w.Now(), true)
		a, _ := t.swing(float64(last.course), math.Atan2(-wind.WindE, -wind.WindN), to, anchored)
		m.queue = append(m.queue, a, stay(3600*(3+12*m.r.Float64()), anchored, wire.Maritime, to))
	default:
		m.queue = append(m.queue, after(float64(last.course))...)
		hours := 8 + 22*m.r.Float64()
		if t.ends != nil {
			hours = 0.8 + 1.5*m.r.Float64()
			if h := w.localHour(m.now(w), last.lon); h > 21 || h < 4 {
				hours += 4
			}
		}
		m.queue = append(m.queue, stay(3600*hours, berthed, wire.Maritime, to))
	}
}

// pickGate draws one of places.Gates (west, north-west, Suez, Black Sea). Suez and the west take most of the traffic.
func pickGate(m *mover) int {
	x := m.r.Float64()
	switch {
	case x < 0.33:
		return 0
	case x < 0.48:
		return 1
	case x < 0.82:
		return 2
	}
	return 3
}

func (w *World) settleShip(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	h := newHelm(e.Class, e.Length, m.r.Float64)
	m.sway = newSway(e.Length, e.Width, m.r)
	use := map[string]string{"container_ship": "c", "bulk_carrier": "b", "tanker": "t", "ferry": "f", "fishing_boat": "sfn", "patrol_boat": "ns", "frigate": "n", "fast_boat": "sfn"}[e.Class.ID]
	c := w.ports(use)
	merchant := use == "c" || use == "b" || use == "t"
	if merchant && m.r.Float64() < 0.5 {
		w.vanish(st)
		m.plan = &trader{helm: h, num: num, use: use, at: -1}
		m.act = act{gone: true, dur: 3600 * 30 * m.r.Float64(), phase: away, dom: wire.Maritime, site: -1}
		return nil
	}
	for range 300 {
		k := c[m.r.IntN(len(c))]
		s := w.find(k, "berth", e.Length, m.r)
		if s == nowhere {
			if !merchant {
				continue
			}
			if s = w.find(k, "anchorage", e.Length, m.r); s == nowhere {
				continue
			}
		}
		var ends []int
		if use == "f" {
			if ends = w.partner(m, k, e.Length); ends == nil {
				continue
			}
		}
		w.place(m, st, s)
		st.Alt, st.Domain = 0, wire.Maritime
		ph := berthed
		if w.slot(s).Kind == "anchorage" {
			ph = anchored
		}
		st.Phase = phaseNames[ph]
		if merchant || use == "f" {
			m.plan = &trader{helm: h, num: num, use: use, at: k, ends: ends}
			m.act = stay(3600*20*m.r.Float64(), ph, wire.Maritime, k)
			return nil
		}
		b := &boat{helm: h, num: num, port: k}
		if !b.fit(w, m) {
			w.take(m, num, nowhere)
			w.release(m)
			continue
		}
		m.plan = b
		m.act = stay(3600*6*m.r.Float64(), berthed, wire.Maritime, k)
		return nil
	}
	return fmt.Errorf("no berth for another %s", e.Class.Title)
}

// partner finds a second port for a ferry, 60 to 420 km away by sea.
func (w *World) partner(m *mover, from int, length float64) []int {
	for range 40 {
		c := w.ports("f")
		k := c[m.r.IntN(len(c))]
		if k == from {
			continue
		}
		l := w.geo.lane(w.geo.Sites[from].open, w.geo.Sites[k].open)
		d := 0.0
		for i := 1; i < len(l); i++ {
			d += geo.Distance(l[i-1][0], l[i-1][1], l[i][0], l[i][1])
		}
		fits := false
		for i := range w.sites[k].Slots {
			q := &w.sites[k].Slots[i]
			fits = fits || q.Kind == "berth" && q.MaxLength >= length
		}
		if fits && d > 60e3 && d < 420e3 {
			return []int{from, k}
		}
	}
	return nil
}

// ---- boats that return to their own berth

type boat struct {
	helm
	num  int
	port int
}

// fit reports whether there is water to work in near the port.
func (b *boat) fit(w *World, m *mover) bool {
	return len(b.roam(w, m, 3, 4e3, 20e3, 300)) == 3
}

func (b *boat) next(w *World, m *mover, st *State) {
	e := &w.entities[b.num]
	h := w.localHour(m.now(w), st.Lon)
	rest := func(hours float64) {
		m.queue = append(m.queue, stay(3600*hours, berthed, wire.Maritime, b.port))
	}
	var legs []leg
	switch e.Class.ID {
	case "fishing_boat":
		// Out before dawn or for the night, seldom in between.
		if !(h > 1.5 && h < 6 || h > 16 && h < 19) && m.r.Float64() < 0.85 {
			rest(0.5 + m.r.Float64())
			return
		}
		ground := b.roam(w, m, 1, 8e3, 40e3, 400)
		if ground == nil {
			ground = b.roam(w, m, 1, 4e3, 15e3, 300)
		}
		if ground == nil {
			rest(3)
			return
		}
		legs = append(legs, leg{ground[0], b.speed * 1.2, underway, 0})
		tow := 1.4 + 0.9*m.r.Float64()
		for _, q := range b.wander(w, m, ground[0], 8+m.r.IntN(16), 700, 4200, 300) {
			l := leg{q, tow, fishing, 0}
			if m.r.Float64() < 0.2 {
				l.wait = 300 + 900*m.r.Float64() // hauling the net
			}
			legs = append(legs, l)
		}
	case "fast_boat":
		if m.r.Float64() < 0.8 && e.Persona != Covert || e.Persona == Covert && h > 5 && h < 20 {
			rest(0.4 + 1.2*m.r.Float64())
			return
		}
		for _, q := range b.roam(w, m, 1+m.r.IntN(4), 3e3, 30e3, 250) {
			l := leg{q, b.speed * (0.8 + 0.9*m.r.Float64()), underway, 0}
			l.v = min(l.v, e.Class.Max)
			if m.r.Float64() < 0.7 {
				l.wait = 300 + 2700*m.r.Float64()
			}
			legs = append(legs, l)
		}
	default:
		n, far := 8+m.r.IntN(12), 30e3
		if e.Class.ID == "frigate" {
			n, far = 14+m.r.IntN(16), 70e3
		}
		for _, q := range b.roam(w, m, n, 5e3, far, 900) {
			l := leg{q, b.speed * (0.75 + 0.4*m.r.Float64()), patrol, 0}
			if m.r.Float64() < 0.08 {
				l.v = 0.9 * e.Class.Max
			}
			if m.r.Float64() < 0.12 {
				l.wait = 900 + 2700*m.r.Float64()
			}
			legs = append(legs, l)
		}
	}
	if len(legs) == 0 {
		rest(2)
		return
	}
	b.voyage(w, m, legs)
	switch e.Class.ID {
	case "fishing_boat":
		rest(5 + 8*m.r.Float64())
	case "fast_boat":
		rest(1 + 5*m.r.Float64())
	default:
		rest(4 + 14*m.r.Float64())
	}
}

type leg struct {
	to   [2]float64
	v    float64
	ph   phase
	wait float64 // seconds to drift there
}

func (b *boat) sea(w *World) [2]float64 {
	a := w.geo.Sites[b.port].Approach
	return [2]float64{a[len(a)-1][0], a[len(a)-1][1]}
}

// roam draws a walk over open water from the port, each point in sight of the
// one before.
func (b *boat) roam(w *World, m *mover, n int, least, most, margin float64) [][2]float64 {
	at := b.sea(w)
	margin = min(margin, room(at[0], at[1])*0.8)
	return b.steps(m, at, n, least, most, margin, 1e9)
}

func (b *boat) wander(w *World, m *mover, at [2]float64, n int, least, most, margin float64) [][2]float64 {
	return b.steps(m, at, n, least, most, margin, 9e3)
}

func (b *boat) steps(m *mover, at [2]float64, n int, least, most, margin, within float64) [][2]float64 {
	var o [][2]float64
	home, course := at, m.r.Float64()*2*math.Pi
	for try := 0; try < n*30 && len(o) < n; try++ {
		c := course + (m.r.Float64()-0.5)*min(2*math.Pi, 2+float64(try%30)*0.3)
		d := least + (most-least)*m.r.Float64()*m.r.Float64()
		lon, lat, _ := geo.GreatCircle(at[0], at[1], c, d)
		q := [2]float64{lon, lat}
		if lon < West+0.1 || lon > East-0.1 || lat < South+0.1 || lat > North-0.1 || geo.Distance(home[0], home[1], lon, lat) > within || !clearSea(at, q, margin) {
			continue
		}
		o, at, course = append(o, q), q, c
	}
	return o
}

// voyage goes out, along the legs, and back to the berth by the way it came,
// taking short cuts where the water allows.
func (b *boat) voyage(w *World, m *mover, legs []leg) {
	sea := b.sea(w)
	margin := min(300, room(sea[0], sea[1])*0.8)
	at := legs[len(legs)-1].to
	pts := [][2]float64{sea}
	for _, l := range legs {
		pts = append(pts, l.to)
	}
	home := legs[len(legs)-1].v
	if legs[0].ph != fishing && legs[len(legs)-1].ph == fishing {
		home = b.speed * 1.2
	}
	for i := len(pts) - 1; i > 0; {
		j := 0
		for j < i-1 && !clearSea(at, pts[j], margin) {
			j++
		}
		if j > 0 {
			legs = append(legs, leg{pts[j], home, legs[0].ph, 0})
		}
		at, i = pts[j], j
	}
	d := w.undock(&b.helm, m.have)
	m.queue = append(append(m.queue, d.side), d.more...)
	cs := d.way
	site := b.port
	flush := func(to int) float64 {
		p := b.sail(cs, 0, 0)
		m.queue = append(m.queue, afloat(p, site, to))
		site = -1
		return float64(p[len(p)-1].course)
	}
	for i, l := range legs {
		// The speed belongs to the leg that leads there.
		cs[len(cs)-1].v, cs[len(cs)-1].mark = l.v, int(l.ph)
		cs = append(cs, b.corner(l.to[0], l.to[1], l.v, l.ph))
		if l.wait == 0 {
			continue
		}
		next := sea
		if i+1 < len(legs) {
			next = legs[i+1].to
		}
		head := flush(-1)
		ph := drifting
		if l.ph == fishing {
			ph = fishing
		}
		a, _ := b.swing(head, dir(l.to[0], l.to[1], next[0], next[1]), -1, ph)
		m.queue = append(m.queue, stay(l.wait, ph, wire.Maritime, -1), a)
		cs = []corner{b.corner(l.to[0], l.to[1], l.v, l.ph)}
	}
	cs[len(cs)-1].v = home
	way, after := w.moor(&b.helm, m.have)
	cs = append(cs, way...)
	m.queue = append(m.queue, after(flush(b.port))...)
}
