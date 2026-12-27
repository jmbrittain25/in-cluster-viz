package world

import (
	"fmt"
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// lineUp is where along the runway a take-off run starts, from its near end.
const lineUp = 70

// field gives a point of an airfield: x along the runway from its middle, y
// towards the aprons.
func (p *place) field(x, y float64) [2]float64 {
	s, c := math.Sincos(p.Air.Hdg * geo.Deg)
	y *= p.Air.Side
	lon, lat := p.ll(x*s-y*c, x*c+y*s)
	return [2]float64{lon, lat}
}

// runway is the strip in the direction of use: way 1 towards the far end, -1
// back.
func (p *place) runway(way float64) *strip {
	h := p.Air.Hdg * geo.Deg
	if way < 0 {
		h += math.Pi
	}
	return &strip{lon: p.Lon, lat: p.Lat, head: h, length: p.Air.Len, alt: p.Alt}
}

// into picks the direction of use against the wind, unless hills stand in the
// way.
func (w *World) into(p *place, landing bool) float64 {
	o := w.sky.at(p.Lon, p.Lat, w.Now(), false)
	s, c := math.Sincos(p.Air.Hdg * geo.Deg)
	room := p.Air.Leave
	if landing {
		room = p.Air.Land
	}
	a, b := -(o.WindE*s + o.WindN*c), o.WindE*s+o.WindN*c // head wind either way
	if room[0] < 70 {
		a -= 50
	}
	if room[1] < 70 {
		b -= 50
	}
	if a >= b {
		return 1
	}
	return -1
}

func taxiCorner(q [2]float64, r, v float64) corner {
	return corner{lon: q[0], lat: q[1], r: r, ramp: max(3, r*0.4), v: v, mark: int(taxi)}
}

// taxiOut plans the way from a stand to the runway: pushed back first, then
// under its own power.
func (w *World) taxiOut(p *place, slot int, length, way float64) (push path, out []corner) {
	t, a := &p.Slots[slot], p.Air
	ap := a.Aprons[t.A]
	start := -way * (a.Len/2 - 18)
	xa := ap[0]
	if math.Abs(ap[1]-start) < math.Abs(ap[0]-start) {
		xa = ap[1]
	}
	toward := math.Copysign(1, xa-t.X)
	back := t.X - toward*(length/2+14)
	r := max(12, length*0.45)
	d := trace([]corner{taxiCorner(p.field(t.X, t.Y), r, 1.4), taxiCorner(p.field(t.X, a.YL), r, 1.4), taxiCorner(p.field(back, a.YL), r, 1.4)}, 30)
	push = d.path.even(6)
	push.level(1.4, 0.25)
	for i := range push {
		k := &push[i]
		k.off, k.z, k.phase, k.dom = math.Pi, float32(p.Alt), pushback, wire.Ground
	}
	r = max(14, min(32, length*0.8))
	out = []corner{taxiCorner(p.field(back, a.YL), r, 6), taxiCorner(p.field(xa, a.YL), r, 6), taxiCorner(p.field(xa, a.YT), r, 9)}
	if math.Abs(xa-start) > 8 {
		out = append(out, taxiCorner(p.field(start, a.YT), r, 9))
	}
	return push, append(out, taxiCorner(p.field(start, 0), 45, 7))
}

// taxiIn plans the way from the runway to a stand. need is the length of run
// after touchdown; exit is where it turns off, along the runway in use.
func (w *World) taxiIn(p *place, slot int, length, way, need float64) (exit float64, in []corner) {
	t, a := &p.Slots[slot], p.Air
	x := way * (a.Len/2 - 18)
	for _, c := range a.Conn {
		if c*way > -a.Len/2+need && c*way < x*way {
			x = c
		}
	}
	ap := a.Aprons[t.A]
	xa := ap[0]
	if math.Abs(ap[1]-x) < math.Abs(ap[0]-x) {
		xa = ap[1]
	}
	r := max(12, min(32, length*0.8))
	if math.Abs(xa-x) > 8 {
		in = append(in, taxiCorner(p.field(x, a.YT), r, 9), taxiCorner(p.field(xa, a.YT), r, 7))
	}
	return x * way, append(in, taxiCorner(p.field(xa, a.YL), r, 6), taxiCorner(p.field(t.X, a.YL), r, 4), taxiCorner(p.field(t.X, t.Y), 5, 3))
}

// book finds a delay such that the runways are free for take-off and landing.
func (w *World) book(from, to int, off, on float64) (float64, bool) {
	now := float64(w.sec)
	free := func(site int, t float64) bool {
		if site < 0 {
			return true
		}
		for _, b := range w.strips[site] {
			if math.Abs(b-t) < 85 {
				return false
			}
		}
		return true
	}
	for d := 0.0; d < 3600; d += 40 {
		if !free(from, now+d+off) || !free(to, now+d+on) {
			continue
		}
		for _, x := range []struct {
			site int
			t    float64
		}{{from, now + d + off}, {to, now + d + on}} {
			if x.site >= 0 {
				w.strips[x.site] = append(slices.DeleteFunc(w.strips[x.site], func(b float64) bool { return b < now-300 }), x.t)
			}
		}
		return d, true
	}
	return 0, false
}

// aviator flies one aircraft with wheels.
type aviator struct {
	*airframe
	num   int
	at    int // site, or -1 outside the region
	home  int // or -1
	kind  string
	rest  float64 // hours on the ground by day
	night float64
}

// brinks are places outside the region where flights enter and leave.
var brinks = [][2]float64{{20.4, 36.3}, {20.6, 38.2}, {20.6, 34.2}, {21.8, 42.3}, {25.5, 42.4}, {29.2, 42.4}, {33.5, 42.4}, {38.5, 40}, {38.6, 37}, {38.5, 33.2}, {38.2, 31}, {34.4, 28.7}, {31.5, 28.7}, {26.5, 28.7}, {23, 28.8}, {20.5, 31.5}}

func (w *World) fields(military bool, a *airframe, length float64) []int {
	var o []int
	for i, s := range w.geo.Sites {
		if s.Air == nil || military && !s.Air.Mil {
			continue
		}
		// There must be stands that it fits, and the runway must do.
		if need := a.rotate*a.rotate/(2*a.run) + 500; s.Air.Len < need {
			continue
		}
		for _, t := range s.Slots {
			if t.K != "helipad" && t.M >= length && t.M <= 3*length+4 && (a.slot == "gate" || t.K == "stand") && t.Mil == military {
				o = append(o, i)
				break
			}
		}
	}
	return o
}

func (a *aviator) military(e *Entity) bool { return e.Persona == Military }

// stand finds a place to park at an airfield.
func (w *World) stand(site int, e *Entity, m *mover) spot {
	need := e.Length
	if e.Width > e.Length*1.2 { // stands are measured by length; wide wings need more
		need = max(need, e.Width*0.92)
	}
	mil := e.Persona == Military
	got, best := nowhere, 1e9
	for i, t := range w.geo.Sites[site].Slots {
		if t.K != "gate" && t.K != "stand" || w.taken[site][i] != 0 || t.M < need || t.M > 3*need+4 || t.Mil != mil {
			continue
		}
		if score := t.M + 3*m.r.Float64(); score < best {
			got, best = spot{site, i, -1, -1}, score
		}
	}
	return got
}

func (a *aviator) next(w *World, m *mover, st *State) {
	e := &w.entities[a.num]
	if st.Phase == "away" {
		a.at = -1
	}
	for range 8 {
		if a.fly(w, m, st, e) {
			return
		}
	}
	ph := parked
	if a.at < 0 {
		m.queue = append(m.queue, act{gone: true, dur: 1200, phase: away, dom: wire.Air, site: -1})
		return
	}
	m.queue = append(m.queue, stay(1200+1200*m.r.Float64(), ph, wire.Ground, a.at))
}

// fly plans one flight and what follows it. It returns false when the draw does
// not work out.
func (a *aviator) fly(w *World, m *mover, st *State, e *Entity) bool {
	r := m.r
	to, out := -1, false // out: over the edge
	local := false
	switch a.kind {
	case "fighter", "drone":
		local, to = true, a.at
	case "light_aircraft":
		if to = a.at; r.Float64() < 0.35 {
			c := w.fields(false, a.airframe, e.Length)
			to = c[r.IntN(len(c))]
		} else {
			local = true
		}
	default:
		c := w.fields(e.Persona == Military, a.airframe, e.Length)
		to = c[r.IntN(len(c))]
		if a.at >= 0 && r.Float64() < a.abroad() || a.at < 0 && r.Float64() < 0.35 {
			to, out = -1, true
		}
	}
	if to == a.at && !local {
		return false
	}
	fl := flight{f: a.airframe, surface: wire.Ground, surface2: wire.Ground}
	fl.level = a.floor + (a.top-a.floor)*r.Float64()
	if a.floor > 3000 { // whole flight levels
		fl.level = math.Round(fl.level/304.8) * 304.8
	}
	var at, toAt [2]float64
	var push path
	if a.at >= 0 {
		p := w.geo.Sites[a.at]
		way := w.into(p, false)
		fl.from = p.runway(way)
		push, fl.out = w.taxiOut(p, m.have.slot, e.Length, way)
		fl.start = -p.Air.Len/2 + lineUp
		at = [2]float64{p.Lon, p.Lat}
	} else {
		at = brinks[r.IntN(len(brinks))]
		fl.edge[0] = &fix{at: at}
	}
	s := m.have
	if to >= 0 {
		if !local {
			if s = w.stand(to, e, m); s == nowhere {
				return false
			}
		}
		p := w.geo.Sites[to]
		way := w.into(p, true)
		fl.to = p.runway(way)
		run := 900 + a.final*a.final/(2*a.stop)
		fl.exit, fl.back = w.taxiIn(p, s.slot, e.Length, way, run)
		toAt = [2]float64{p.Lon, p.Lat}
	} else {
		toAt = brinks[r.IntN(len(brinks))]
		fl.edge[1] = &fix{at: toAt}
		if a.at < 0 && geo.Distance(at[0], at[1], toAt[0], toAt[1]) < 700e3 {
			return false
		}
	}
	d := geo.Distance(at[0], at[1], toAt[0], toAt[1])
	if !local && d < 90e3 {
		return false
	}
	switch {
	case a.kind == "fighter":
		fl.fixes = a.dogfight(m, at)
	case a.kind == "drone":
		fl.fixes = a.orbit(m, at)
	case local:
		course := r.Float64() * 2 * math.Pi
		q := at
		for range 2 + r.IntN(4) {
			lon, lat, _ := geo.GreatCircle(q[0], q[1], course, 9e3+22e3*r.Float64())
			q = [2]float64{lon, lat}
			fl.fixes = append(fl.fixes, fix{at: q, r: radius(a.cruise, a.bank), ph: cruise})
			course += 0.6 + 1.2*r.Float64()
		}
	case d > 260e3:
		// Airways are not straight: one point to the side.
		b := geo.Bearing(at[0], at[1], toAt[0], toAt[1])
		lon, lat, _ := geo.GreatCircle(at[0], at[1], b, d*(0.35+0.3*r.Float64()))
		off := d * 0.07 * (2*r.Float64() - 1)
		lon, lat, _ = geo.GreatCircle(lon, lat, b+math.Pi/2, off)
		fl.fixes = []fix{{at: [2]float64{lon, lat}, r: radius(a.cruise, a.bank), ph: cruise}}
	}
	for _, q := range fl.fixes {
		if q.at[0] < West+0.05 || q.at[0] > East-0.05 || q.at[1] < South+0.05 || q.at[1] > North-0.05 {
			if a.at >= 0 && to >= 0 {
				return false
			}
		}
	}
	p := fl.build(w)
	if p == nil {
		return false
	}
	// Runway times.
	engines := 60 + 60*r.Float64()
	lead := 0.0
	if push != nil {
		lead = push.duration(0, push.length()) + engines
	}
	mark := func(ph phase) float64 {
		for i := range p {
			if p[i].phase == ph {
				return lead + p.duration(0, p[i].s)
			}
		}
		return lead
	}
	delay, ok := w.book(a.at, to, mark(takeoff), mark(landing))
	if !ok {
		return false
	}
	if a.at >= 0 {
		if delay > 0 {
			m.queue = append(m.queue, stay(delay, parked, wire.Ground, a.at))
		}
		b := move(push)
		b.site, b.leave, b.free = a.at, far, far
		m.queue = append(m.queue, b, stay(engines, pushback, wire.Ground, a.at))
	} else if delay > 0 {
		m.queue = append(m.queue, act{gone: true, dur: delay, phase: away, dom: wire.Air, site: -1})
	}
	f := move(p)
	f.site, f.to = a.at, to
	for i := range p {
		if f.leave == 0 && p[i].dom == wire.Air {
			f.leave = p[i].s
		}
		if p[i].dom == wire.Air {
			f.arrive = p[min(i+1, len(p)-1)].s
		}
	}
	if to < 0 {
		f.arrive = far
	}
	f.free = 300
	if !local {
		w.take(m, a.num, s)
	} else {
		f.free = far
	}
	m.queue = append(m.queue, f)
	a.at = to
	if out {
		m.queue = append(m.queue, act{gone: true, dur: 3600 * (0.5 + 5*r.Float64()), phase: away, dom: wire.Air, site: -1})
		return true
	}
	hours := a.rest * (0.6 + 0.8*r.Float64())
	h := math.Mod(w.localHour(m.now(w), toAt[0])+lead/3600+p.duration(0, p.length())/3600, 24)
	if (h > 22 || h < 4.5) && r.Float64() > a.night {
		hours += math.Mod(29.5-h, 24) + 1.5*r.Float64()
	}
	m.queue = append(m.queue, stay(3600*hours, parked, wire.Ground, to))
	return true
}

// abroad is the share of departures that leave the region.
func (a *aviator) abroad() float64 {
	switch a.kind {
	case "widebody":
		return 0.75
	case "airliner", "business_jet":
		return 0.4
	}
	return 0
}

// dogfight is a training sortie: to an area, hard turns there, and back.
func (a *aviator) dogfight(m *mover, at [2]float64) []fix {
	r := m.r
	course := r.Float64() * 2 * math.Pi
	lon, lat, _ := geo.GreatCircle(at[0], at[1], course, 45e3+60e3*r.Float64())
	mid := [2]float64{lon, lat}
	var o []fix
	n := 10 + r.IntN(14)
	b := r.Float64() * 2 * math.Pi
	for i := range n {
		b += 1.2 + 2.6*r.Float64()
		x, y, _ := geo.GreatCircle(mid[0], mid[1], b, 5e3+13e3*r.Float64())
		v := 205 + 60*r.Float64()
		g := 1.6 + 3.3*math.Pow(r.Float64(), 1.6) // load factor
		o = append(o, fix{at: [2]float64{x, y}, r: v * v / (gravity * math.Sqrt(g*g-1)), ph: training, speed: v})
		if i == n-1 {
			o[i].ph = cruise
			o[i].speed = 0
		}
	}
	return o
}

// orbit is a drone's watch: round and round a place for hours.
func (a *aviator) orbit(m *mover, at [2]float64) []fix {
	r := m.r
	lon, lat, _ := geo.GreatCircle(at[0], at[1], r.Float64()*2*math.Pi, 50e3+130e3*r.Float64())
	turns := 8 + r.IntN(18)
	long, wide := 9e3+16e3*r.Float64(), 5e3+5e3*r.Float64()
	h := r.Float64() * math.Pi
	var o []fix
	for i := range turns * 4 {
		x, y := long/2, wide/2
		if k := i % 4; k == 1 || k == 2 {
			x = -x
		}
		if i%4 > 1 {
			y = -y
		}
		s, c := math.Sincos(h)
		q, z := geo.Step(lon, lat, x*s+y*c, x*c-y*s)
		o = append(o, fix{at: [2]float64{q, z}, r: 1500, ph: loiter})
		if i%4 == 3 { // the place of interest drifts a little
			lon, lat = geo.Step(lon, lat, 2500*(r.Float64()-0.5), 2500*(r.Float64()-0.5))
		}
	}
	o[len(o)-1].ph = cruise
	return o
}

func (w *World) settleAircraft(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	f := airframes[e.Class.ID]
	a := &aviator{airframe: &f, num: num, kind: e.Class.ID, night: 0.15, rest: 1}
	switch a.kind {
	case "airliner", "turboprop":
		a.rest = 0.9
	case "widebody":
		a.rest, a.night = 1.8, 0.5
	case "business_jet":
		a.rest = 4
	case "light_aircraft":
		a.rest, a.night = 2.5, 0.01
	case "fighter":
		a.rest, a.night = 3.5, 0.1
	case "transport":
		a.rest, a.night = 3, 0.3
	case "drone":
		a.rest, a.night = 5, 1
	}
	if (a.kind == "airliner" || a.kind == "widebody") && m.r.Float64() < 0.45 {
		a.at = -1
		w.vanish(st)
		m.plan = a
		m.act = act{gone: true, dur: 3600 * 5 * m.r.Float64(), phase: away, dom: wire.Air, site: -1}
		return nil
	}
	c := w.fields(e.Persona == Military, a.airframe, e.Length)
	for range 200 {
		k := c[m.r.IntN(len(c))]
		s := w.stand(k, e, m)
		if s == nowhere {
			continue
		}
		w.place(m, st, s)
		a.at, a.home = k, k
		m.plan = a
		m.act = stay(3600*a.rest*2*m.r.Float64(), parked, wire.Ground, k)
		return nil
	}
	return fmt.Errorf("no stand for another %s", e.Class.Title)
}
