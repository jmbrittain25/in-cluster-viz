package world

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// airframe is how a kind of aircraft flies. Speeds are true airspeeds in m/s.
type airframe struct {
	rotate, final float64
	low, cruise   float64 // below 3000 m above the field, and at height
	run, stop     float64 // m/s2 on the runway
	rise          float64 // m/s, rate of climb after take-off
	riseHigh      float64 // and at the ceiling
	bank          float64 // radians in normal turns
	floor, top    float64 // range of cruising heights, metres
	taxi          float64
	attack        float64 // angle of attack at the final speed, radians
	slot          string
}

var airframes = map[string]airframe{
	"airliner":       {75, 70, 128, 230, 1.9, 1.7, 12, 5, 0.44, 8800, 11900, 9, 0.09, "gate"},
	"widebody":       {82, 75, 128, 245, 1.7, 1.7, 10, 4, 0.42, 9500, 12800, 8, 0.09, "gate"},
	"turboprop":      {55, 55, 110, 140, 1.7, 1.6, 7.5, 4, 0.44, 4600, 7300, 8, 0.08, "stand"},
	"business_jet":   {60, 60, 125, 220, 2.3, 1.8, 16, 7, 0.44, 9500, 13200, 8, 0.09, "stand"},
	"light_aircraft": {29, 31, 55, 58, 1.4, 1.2, 4, 2.5, 0.4, 700, 2600, 6, 0.07, "stand"},
	"fighter":        {80, 76, 160, 240, 4.5, 2.4, 55, 30, 0.7, 5000, 10500, 9, 0.14, "stand"},
	"transport":      {57, 58, 110, 150, 1.7, 1.7, 8, 4, 0.44, 5200, 8000, 8, 0.08, "stand"},
	"drone":          {33, 33, 46, 50, 1.2, 1.2, 4, 2.5, 0.35, 4200, 7200, 5, 0.06, "stand"},
	"seaplane":       {38, 38, 72, 75, 1.3, 1.1, 5, 3, 0.4, 900, 2800, 5, 0.08, "ramp"},
}

// radius of a turn at a speed with a bank angle.
func radius(v, bank float64) float64 { return v * v / (gravity * math.Tan(bank)) }

// fix is a point of a flight plan.
type fix struct {
	at    [2]float64
	r     float64 // radius of the turn there
	ph    phase   // on the leg after it, when level
	speed float64 // on that leg, or 0 for the usual one
}

// strip is a runway in use, on land or water: its middle, the way of use, and the
// length.
type strip struct {
	lon, lat float64
	head     float64
	length   float64
	alt      float64
	water    bool
}

func (r *strip) at(x, y float64) [2]float64 {
	s, c := math.Sincos(r.head)
	lon, lat := geo.Step(r.lon, r.lat, x*s+y*c, x*c-y*s)
	return [2]float64{lon, lat}
}

// flight is the plan from one strip to another, or from or to the region's edge.
type flight struct {
	f        *airframe
	from, to *strip
	start    float64   // metres along the strip where the run begins
	out      []corner  // on the ground before it, ending at start
	back     []corner  // after leaving the strip at exit
	exit     float64   // metres along the strip of to
	fixes    []fix     // on the way
	edge     [2]*fix   // instead of from or to
	level    float64   // cruising height
	surface  wire.Kind // domain on the ground or water
	surface2 wire.Kind
}

const glide = 0.0524 // 3 degrees

// build makes the path, or nil when it would hit the ground or is too short.
func (fl *flight) build(w *World) path {
	f := fl.f
	var cs []corner
	add := func(q [2]float64, r, v float64, mark phase) {
		cs = append(cs, corner{lon: q[0], lat: q[1], r: r, ramp: max(r*0.25, 4), v: v, mark: int(mark)})
	}
	rLow := radius(f.low*1.05, f.bank)
	var first, last [2]float64
	lift := 0.0
	if fl.from != nil {
		cs = append(cs, fl.out...)
		run := f.rotate * f.rotate / (2 * f.run)
		lift = fl.start + run
		add(fl.from.at(fl.start, 0), 30, 0, takeoff)
		add(fl.from.at(lift+900+22*f.rotate, 0), rLow, 0, climb)
		first = [2]float64{cs[len(cs)-1].lon, cs[len(cs)-1].lat}
	} else {
		add(fl.edge[0].at, 1, 0, cruise)
	}
	outOf := cs[len(cs)-1]
	mid := fl.fixes
	next := func(i int) [2]float64 {
		if i < len(mid) {
			return mid[i].at
		}
		if fl.to == nil {
			return fl.edge[1].at
		}
		return fl.to.at(-fl.to.length/2-0.6*fl.gate(), 0)
	}
	if fl.from != nil {
		if q, ok := aside(first, fl.from.head, next(0), rLow*2.6); ok {
			add(q, rLow, 0, climb)
		}
	}
	for _, m := range mid {
		cs = append(cs, corner{lon: m.at[0], lat: m.at[1], r: m.r, ramp: m.r * 0.3, v: m.speed, mark: int(m.ph)})
	}
	touch := 0.0
	if fl.to != nil {
		touch = -fl.to.length/2 + min(320, fl.to.length*0.12)
		rf := radius(f.final*1.35, f.bank)
		last = fl.to.at(touch-fl.gate(), 0)
		prev := [2]float64{outOf.lon, outOf.lat}
		if n := len(cs); n > 0 {
			prev = [2]float64{cs[n-1].lon, cs[n-1].lat}
		}
		if q, ok := aside(last, fl.to.head+math.Pi, prev, rf*2.8+1500); ok {
			add(q, rf*1.2, 0, descent)
		}
		add(last, rf, 0, approach)
		add(fl.to.at(fl.exit, 0), 32, 0, taxi)
		cs = append(cs, fl.back...)
	} else {
		add(fl.edge[1].at, 1, 0, cruise)
	}

	// Which corners are on the ground, by index.
	marks := make([]corner, len(cs))
	copy(marks, cs)
	for i := range cs {
		cs[i].mark = i
	}
	d := trace(cs, 9000)
	p := d.path
	find := func(q [2]float64) float64 { // distance along the path of a place on it
		best, at := 1e18, 0.0
		for i := 0; i+1 < len(p); i++ {
			e, n := geo.Offset(p[i].lon, p[i].lat, q[0], q[1])
			s, c := math.Sincos(float64(p[i].course))
			t := max(0, min(p[i+1].s-p[i].s, e*s+n*c))
			if m := math.Hypot(e-t*s, n-t*c); m < best {
				best, at = m, p[i].s+t
			}
		}
		return at
	}
	total := p.length()
	v := vertical{f: f, end: total}
	if fl.from != nil {
		// Search only the first part: the way in may cross the same runway.
		keep := p
		p = p[:p.find(min(total, 9e3+fl.from.length))+1]
		v.lift, v.z0 = find(fl.from.at(lift, 0)), fl.from.alt
		p = keep
	} else {
		v.lift, v.z0, v.high = -1, fl.level, true
	}
	if fl.to != nil {
		// From the end: taxiing takes less than 9 km.
		keep := p
		i := p.find(max(v.lift+1500, total-12e3-fl.to.length))
		p = p[i:]
		v.touch, v.z1 = find(fl.to.at(touch, 0)), fl.to.alt
		p = keep
	} else {
		v.touch, v.z1 = total+1, fl.level
	}
	if !v.plan(fl.level) {
		return nil
	}

	runStart := 0.0
	if fl.from != nil {
		runStart = v.lift - (lift - fl.start)
	}
	exit := total
	if fl.to != nil {
		exit = v.touch + (fl.exit - touch)
	}
	starts := map[int]float64{}
	for i := len(p) - 1; i >= 0; i-- {
		starts[d.leg[i]] = p[i].s
	}
	at := append([]float64{runStart + 40, v.lift - 4*f.rotate, v.lift, v.touch, v.touch + 5*f.final, exit - 60, v.touch - 7e3, v.touch - 18e3, v.touch - 28e3}, v.s...)
	for i := 1; i < 5; i++ {
		at = append(at, runStart+(v.lift-runStart)*float64(i)/5, v.touch+(exit-v.touch)*float64(i)/5)
	}
	p = p.refine(at...)

	leg := 0
	for i := range p {
		k := &p[i]
		for leg+1 < len(cs) && starts[leg+1] > 0 && k.s >= starts[leg+1] {
			leg++
		}
		z, slope := v.at(k.s)
		k.z, k.slope = float32(z), float32(slope)
		c := marks[leg]
		bend := math.Abs(float64(k.bend))
		switch {
		case k.s < runStart || k.s > exit:
			k.phase, k.dom = taxi, fl.surface
			if k.s > exit {
				k.dom = fl.surface2
			}
			u := f.taxi
			if c.v > 0 {
				u = min(u, c.v)
			}
			if bend > 1e-4 {
				u = min(u, math.Sqrt(0.8/bend), 0.21/bend) // 12 degrees a second
			}
			k.v2 = float32(u * u)
			continue
		case k.s < v.lift-0.01:
			k.phase, k.dom, k.v2 = takeoff, fl.surface, float32(min(f.rotate*f.rotate, 0.8/max(1e-9, bend)))
			// The nose comes up over the last four seconds of the run.
			k.nose = float32(f.attack * smooth((k.s-v.lift+4*f.rotate)/(4*f.rotate)))
			continue
		case k.s >= v.touch-0.01:
			k.phase, k.dom, k.v2 = landing, fl.surface2, float32(min(f.final*f.final, 0.8/max(1e-9, bend)))
			k.nose = float32(f.attack * (1 - smooth((k.s-v.touch)/(5*f.final))))
			continue
		}
		// In the air.
		k.dom = wire.Air
		u := f.airspeed(z, min(z-v.z0, z-v.z1), v.touch-k.s, k.s-v.lift)
		if v.high {
			u = f.airspeed(z, z-v.z1, v.touch-k.s, 1e9)
		}
		if c.v > 0 && math.Abs(slope) < 0.02 {
			u = c.v
		}
		k.phase = v.phase(k.s, z)
		if q := phase(c.mark); k.phase == cruise && (q == training || q == loiter || q == patrol) {
			k.phase = q
		}
		k.nose = float32(f.attack * min(1.2, f.final*f.final/(u*u)))
		// Wind turns the nose into it and changes the speed over ground.
		e, n := w.aloft(k.lon, k.lat, z)
		low := smooth(min(z-v.z0, z-v.z1) / 250)
		if v.high {
			low = smooth((z - v.z1) / 250)
		}
		if fl.to == nil && !v.high {
			low = smooth((z - v.z0) / 250)
		}
		s, co := math.Sincos(float64(k.course))
		tail, side := low*(e*s+n*co), low*(e*co-n*s)
		k.off = float32(-math.Asin(max(-0.4, min(0.4, side/u))))
		if c.v == 0 {
			u = u*math.Cos(float64(k.off)) + tail
		}
		if bend > 1e-7 { // never beyond the bank the turn was drawn for
			limit := math.Tan(f.bank) * 1.15
			if f.run > 4 {
				limit = 4.95 // 5 g
			}
			u = min(u, math.Sqrt(limit*gravity/bend))
		}
		k.v2 = float32(u * u)
	}
	v0, v1 := 0.0, 0.0
	if fl.from == nil {
		v0 = 400
	}
	if fl.to == nil {
		v1 = 400
	}
	p.pacePer(v0, v1, func(i int) (float64, float64) {
		switch p[i].phase {
		case taxi:
			return 0.7, 0.8
		case takeoff:
			if p[i].dom != wire.Air {
				return f.run, f.stop
			}
			return 0.8, 0.8
		case landing:
			return 0.5, f.stop
		case training:
			return 4, 4
		}
		return 0.9, 0.7
	})
	if !v.clear(p) {
		return nil
	}
	return p
}

// gate is how far from touchdown the final approach begins.
func (fl *flight) gate() float64 {
	if fl.f.final < 45 {
		return 6500
	}
	return 15000
}

// aside gives an extra point beside a runway's line when the way from there to
// next would turn back sharply.
func aside(at [2]float64, head float64, next [2]float64, d float64) ([2]float64, bool) {
	turn := wrap(dir(at[0], at[1], next[0], next[1]) - head)
	if math.Abs(turn) < 100*geo.Deg {
		return at, false
	}
	h := head + math.Copysign(80*geo.Deg, turn)
	lon, lat := geo.Step(at[0], at[1], d*math.Sin(h), d*math.Cos(h))
	return [2]float64{lon, lat}, true
}

func smooth(u float64) float64 {
	u = max(0, min(1, u))
	return u * u * (3 - 2*u)
}

// airspeed is the usual true airspeed at a height, with left metres to
// touchdown and gone metres since lift-off.
func (f *airframe) airspeed(z, above, left, gone float64) float64 {
	v := f.low + (f.cruise-f.low)*max(0, min(1, (above-3000)/4500))
	if f.floor < 3000 {
		v = f.low + (f.cruise-f.low)*max(0, min(1, above/800))
	}
	switch {
	case left < 7e3 || f.final < 45 && left < 4e3:
		v = f.final
	case left < 18e3:
		v = min(v, f.final+(f.low-f.final)*(left-7e3)/11e3)
	}
	return min(v, f.rotate*1.12+gone/60)
}

// aloft is the wind at height: that near the ground and, higher up, the
// westerlies of winter, which reach 40 m/s near 11 km (subtropical jet).
func (w *World) aloft(lon, lat, z float64) (e, n float64) {
	o := w.sky.at(lon, lat, w.Now(), true)
	k := 1 + min(1, z/3000)*0.5
	return o.WindE*k + 38*min(1.1, z/11000)*math.Min(1, z/2000), o.WindN * k
}

// vertical is the height along a path: the slope is linear between its points,
// so height and rate of climb are smooth.
type vertical struct {
	f           *airframe
	lift, touch float64
	z0, z1      float64
	end         float64
	high        bool // begins at cruising height
	s, slope, z []float64
	top, down   float64 // where level flight begins and ends
}

func (v *vertical) push(s, slope float64) {
	n := len(v.s)
	z := v.z0
	if n > 0 {
		z = v.z[n-1] + (s-v.s[n-1])*(slope+v.slope[n-1])/2
	}
	v.s, v.slope, v.z = append(v.s, s), append(v.slope, slope), append(v.z, z)
}

// plan fits climb, cruise and descent between lift-off and touchdown. It lowers
// the cruising height when the way is short.
func (v *vertical) plan(level float64) bool {
	f := v.f
	least := max(v.z0, v.z1) + 250
	if v.high {
		least = v.z1 - 1
		if v.touch <= v.end {
			least += 500
		}
	}
	for ; level > least; level -= max(60, level*0.03) {
		v.s, v.slope, v.z = nil, nil, nil
		if v.high {
			v.z0 = level
			v.push(0, 0)
			v.top = 0
		} else {
			v.push(v.lift, 0)
			grade := func(z float64) float64 {
				rise := f.rise + (f.riseHigh-f.rise)*min(1, max(0, z)/f.top)
				return rise / f.airspeed(z, z-v.z0, 1e9, 1e9)
			}
			s := v.lift + 8*f.rotate
			v.push(s, min(0.35, f.rise/f.rotate*0.8))
			for {
				n := len(v.z) - 1
				z, g := v.z[n], v.slope[n]
				bend := 0.5 * g * f.climbOut(g) // height gained while levelling off
				if z+bend >= level-1 {
					break
				}
				dz := min(400, level-bend-z)
				g2 := grade(z + dz)
				s += dz / ((g + g2) / 2)
				v.push(s, g2)
			}
			n := len(v.z) - 1
			g := v.slope[n]
			v.top = s + f.climbOut(g)
			v.push(v.top, 0)
		}
		here := v.z[len(v.z)-1]
		if v.z1 >= here && v.touch <= v.end {
			return false
		}
		if v.touch > v.end { // it leaves the region at this height
			v.down = v.end + 1
			return v.top < v.end
		}
		ease, flare := 24*f.cruise, 4.5*f.final
		drop := here - v.z1
		mid := (drop - glide/2*(ease+flare)) / glide
		if mid < 0 {
			ease = max(400, (drop-glide/2*flare)/glide)
			mid = (drop - glide/2*(ease+flare)) / glide
		}
		v.down = v.touch - flare - max(0, mid) - ease
		if v.down < v.top || mid < 0 {
			continue
		}
		v.push(v.down, 0)
		v.push(v.down+ease, -glide)
		v.push(v.touch-flare, -glide)
		v.push(v.touch, 0)
		return true
	}
	return false
}

// climbOut is the distance over which the climb bends to level flight.
func (f *airframe) climbOut(slope float64) float64 { return max(500, slope*f.cruise*f.cruise/0.8) }

func (v *vertical) at(s float64) (z, slope float64) {
	n := len(v.s) - 1
	switch {
	case s <= v.s[0]:
		return v.z[0], 0
	case s >= v.s[n]:
		return v.z[n], 0
	}
	i := 0
	for v.s[i+1] < s {
		i++
	}
	h, u := v.s[i+1]-v.s[i], s-v.s[i]
	d := (v.slope[i+1] - v.slope[i]) / h
	return v.z[i] + u*(v.slope[i]+d*u/2), v.slope[i] + d*u
}

func (v *vertical) phase(s, z float64) phase {
	switch {
	case !v.high && s < v.top:
		if z < v.z0+100 {
			return takeoff
		}
		return climb
	case s < v.down:
		return cruise
	case v.touch-s < 15e3:
		return approach
	}
	return descent
}

// clear checks the height over the ground beyond the first and last 5 km.
func (v *vertical) clear(p path) bool {
	g := ground()
	var st State
	for s := max(0, v.lift+5e3); s < min(v.touch-5e3, v.end); s += 1500 {
		i := p.find(s)
		p.put(i, s, &st)
		if st.Alt < g.relief(st.Lon, st.Lat)+110 {
			return false
		}
	}
	return true
}
