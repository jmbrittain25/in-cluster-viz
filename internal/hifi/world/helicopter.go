package world

import (
	"fmt"
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// rotor flies a helicopter: straight up to a hover, low over the land, and down
// onto a pad.
type rotor struct {
	num   int
	at    int
	speed float64
}

const hoverHeight = 12.0

func (h *rotor) next(w *World, m *mover, st *State) {
	r := m.r
	hour := w.localHour(m.now(w), st.Lon)
	if (hour < 6 || hour > 20) && r.Float64() < 0.85 {
		m.queue = append(m.queue, stay(1800+3600*r.Float64(), parked, wire.Ground, h.at))
		return
	}
	for range 12 {
		if h.fly(w, m, st) {
			return
		}
	}
	m.queue = append(m.queue, stay(1800, parked, wire.Ground, h.at))
}

func (h *rotor) fly(w *World, m *mover, st *State) bool {
	r := m.r
	e := &w.entities[h.num]
	to, s := h.at, m.have
	if r.Float64() < 0.4 {
		c := w.pads()
		to = c[r.IntN(len(c))]
		if to == h.at {
			return false
		}
		a, b := &w.sites[h.at], &w.sites[to]
		if geo.Distance(a.Lon, a.Lat, b.Lon, b.Lat) > 330e3 {
			return false
		}
		if s = w.find(to, "helipad", e.Length, r); s == nowhere {
			return false
		}
	}
	p, q := w.geo.Sites[to], w.slot(s)
	lon, lat := p.ll(q.E, q.N)
	at, end := [2]float64{st.Lon, st.Lat}, [2]float64{lon, lat}
	cs := []corner{h.corner(at, h.speed, climb)}
	if to == h.at {
		// A patrol or a search: some legs, some low passes in circles.
		course := r.Float64() * 2 * math.Pi
		x := at
		for range 3 + r.IntN(5) {
			lo, la, _ := geo.GreatCircle(x[0], x[1], course, 5e3+18e3*r.Float64())
			x = [2]float64{lo, la}
			if lo < West+0.1 || lo > East-0.1 || la < South+0.1 || la > North-0.1 {
				return false
			}
			cs = append(cs, h.corner(x, h.speed*(0.6+0.45*r.Float64()), patrol))
			course += 0.5 + 1.3*r.Float64()
		}
	}
	cs = append(cs, h.corner(end, 0, patrol))
	marks := make([]corner, len(cs))
	copy(marks, cs)
	for i := range cs {
		cs[i].mark = i
	}
	d := trace(cs, 500)
	path := d.path
	total := path.length()
	if total < 3000 {
		return false
	}
	// Height: over the ground by some 150 to 500 m, no steeper than 1 in 9.
	above := 150 + 350*r.Float64()
	n := len(path)
	z := make([]float64, n)
	g := ground()
	z0, z1 := st.Alt+hoverHeight, p.Alt+hoverHeight
	const grade = 0.09
	for i := range path {
		z[i] = max(0, g.relief(path[i].lon, path[i].lat)) + above
	}
	for i := 1; i < n; i++ {
		z[i] = max(z[i], z[i-1]-grade*(path[i].s-path[i-1].s))
	}
	for i := n - 2; i >= 0; i-- {
		z[i] = max(z[i], z[i+1]-grade*(path[i+1].s-path[i].s))
	}
	for range 4 {
		last := z[0]
		for i := 1; i+1 < n; i++ {
			last, z[i] = z[i], (last+2*z[i]+z[i+1])/4
		}
	}
	for i := range path {
		s := path[i].s
		z[i] = min(z[i], z0+0.13*max(0, s-60), z1+0.11*max(0, total-s-60))
		if s > 3500 && s < total-3500 && z[i] < max(0, g.relief(path[i].lon, path[i].lat))+60 {
			return false
		}
		if z[i] > e.Class.Ceiling*0.9 {
			return false
		}
	}
	for i := range path {
		k := &path[i]
		a, b := max(0, i-1), min(n-1, i+1)
		k.z = float32(z[i])
		if i > 0 && i < n-1 {
			k.slope = float32((z[b] - z[a]) / (path[b].s - path[a].s))
		}
		c := marks[d.leg[i]]
		v := c.v
		if i == n-1 {
			v = 0
		}
		if b := math.Abs(float64(k.bend)); b > 1e-6 {
			v = min(v, math.Sqrt(0.55*gravity/b))
		}
		k.v2, k.dom = float32(v*v), wire.Air
		k.phase = cruise
		switch {
		case k.s < 2500 && z[i] < z0+above*0.9:
			k.phase = climb
		case total-k.s < 4000:
			k.phase = approach
		case phase(c.mark) == patrol && to == h.at:
			k.phase = patrol
		}
	}
	path.pace(0, 0, 1.6, 1.2)
	for i := range path {
		// The nose goes down with speed.
		path[i].nose = float32(-5 * geo.Deg * math.Sqrt(float64(path[i].v2)) / 65)
	}
	first := float64(path[0].course)
	m.queue = append(m.queue,
		stay(150, taxi, wire.Ground, h.at), // rotor turning
		act{turn: true, head: first, z: st.Alt + hoverHeight, dur: 14, phase: hover, dom: wire.Air, site: h.at})
	f := move(path)
	f.site, f.to, f.leave, f.arrive = h.at, to, 200, total-200
	if to != h.at {
		w.take(m, h.num, s)
	} else {
		f.free = far
	}
	h.at = to
	m.queue = append(m.queue, f,
		act{turn: true, head: q.Heading, z: p.Alt, dur: 18, phase: hover, dom: wire.Air, site: to},
		stay(3600*(1+3.5*r.Float64()), parked, wire.Ground, to))
	return true
}

func (h *rotor) corner(q [2]float64, v float64, ph phase) corner {
	return corner{lon: q[0], lat: q[1], r: 900, ramp: 250, v: v, mark: int(ph)}
}

// pads lists the airfields with places for helicopters.
func (w *World) pads() []int {
	var o []int
	for i, s := range w.geo.Sites {
		for _, t := range s.Slots {
			if t.K == "helipad" {
				o = append(o, i)
				break
			}
		}
	}
	return o
}

func (w *World) settleHelicopter(num int) error {
	e, m, st := &w.entities[num], &w.movers[num], &w.states[num]
	c := w.pads()
	for range 200 {
		k := c[m.r.IntN(len(c))]
		s := w.find(k, "helipad", e.Length, m.r)
		if s == nowhere {
			continue
		}
		w.place(m, st, s)
		m.plan = &rotor{num: num, at: k, speed: e.Class.Cruise * (0.85 + 0.2*m.r.Float64())}
		m.act = stay(3600*4*m.r.Float64(), parked, wire.Ground, k)
		return nil
	}
	return fmt.Errorf("no pad for another helicopter")
}
