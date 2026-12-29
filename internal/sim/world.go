package sim

import (
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/akhenakh/sgp4"

	"github.com/jmbrittain25/in-cluster-viz/internal/basemap"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// World is the hidden ground truth and the satellites that look at it. It moves
// in steps of one second.
type World struct {
	cfg     Config
	now     int64 // Unix seconds
	objects []object
	sats    []satellite
	regions []region
	grid    [skyW * skyH][]uint16 // satellites that may see each patch of ground
	chart   *basemap.World
	cities  []basemap.Place
	seq     uint64
	noise   *rand.Rand
}

const (
	skyW, skyH = 36, 18 // 10 degree patches
	chunk      = 512
)

type object struct {
	id            int
	kind          wire.Kind
	lon, lat, alt float64
	speed, target float64 // m/s
	hdg, want     float64 // radians from north
	sh, ch        float64
	climb         float64
	cruise        float64
	homeLon       float64 // destination for aircraft, centre of roaming for others
	homeLat       float64
	nextTurn      int64
	nextLook      float64
	tasked        bool
	rng           rand.PCG
}

type satellite struct {
	name   string
	el     *orbit.Elements
	pos    geo.Vec3
	unit   geo.Vec3 // direction of the geodetic sub-satellite point
	lon    float64
	lat    float64
	cosFOV float64
}

func NewWorld(cfg Config, start time.Time) *World {
	w := &World{cfg: cfg, now: start.Unix(), chart: basemap.Get(), noise: rand.New(rand.NewPCG(cfg.Seed, 99))}
	w.cities = w.chart.Places[:min(1200, len(w.chart.Places))]
	n := 0
	add := func(k wire.Kind, count int) {
		for i := 0; i < count; i++ {
			n++
			o := object{id: n, kind: k, rng: *rand.NewPCG(cfg.Seed, uint64(n)*7919)}
			w.place(&o)
			o.nextLook = float64(w.now) + o.f64()*cfg.RevisitSec
			w.objects = append(w.objects, o)
		}
	}
	add(wire.Ground, cfg.Ground)
	add(wire.Maritime, cfg.Maritime)
	add(wire.Air, cfg.Air)
	for i := 0; i < cfg.Satellites; i++ {
		w.sats = append(w.sats, satellite{name: fmt.Sprintf("SIM-%03d", i+1)})
	}
	return w
}

func (o *object) f64() float64 { return float64(o.rng.Uint64()>>11) / (1 << 53) }

func (o *object) norm() float64 {
	// Box-Muller, one of the pair.
	return math.Sqrt(-2*math.Log(1-o.f64())) * math.Cos(2*math.Pi*o.f64())
}

func (o *object) face(h float64) { o.hdg = h; o.sh, o.ch = math.Sincos(h) }

func (w *World) city(o *object) basemap.Place {
	return w.cities[int(math.Pow(o.f64(), 1.3)*float64(len(w.cities)))]
}

func (w *World) place(o *object) {
	switch o.kind {
	case wire.Ground:
		for {
			c := w.city(o)
			lon, lat, _ := geo.GreatCircle(c.Lon, c.Lat, o.f64()*2*math.Pi, 60e3*o.f64())
			if w.chart.IsLand(lon, lat) {
				o.lon, o.lat, o.homeLon, o.homeLat = lon, lat, lon, lat
				break
			}
		}
		o.alt = 20 + 300*o.f64()
		o.target = 5 + 25*o.f64()
	case wire.Maritime:
		for {
			c := w.city(o)
			lon, lat, _ := geo.GreatCircle(c.Lon, c.Lat, o.f64()*2*math.Pi, 100e3+3000e3*o.f64()*o.f64())
			if math.Abs(lat) < 72 && !w.chart.IsLand(lon, lat) {
				o.lon, o.lat, o.homeLon, o.homeLat = lon, lat, lon, lat
				break
			}
		}
		o.target = 3 + 9*o.f64()
	case wire.Air:
		c := w.city(o)
		w.newRoute(o, c.Lon, c.Lat)
		// Start part of the way along the route.
		f := o.f64() * 0.9
		d := geo.Distance(c.Lon, c.Lat, o.homeLon, o.homeLat)
		o.lon, o.lat, _ = geo.GreatCircle(c.Lon, c.Lat, geo.Bearing(c.Lon, c.Lat, o.homeLon, o.homeLat), f*d)
		o.alt = math.Min(o.cruise, 500+f*d*0.06)
		o.want = geo.Bearing(o.lon, o.lat, o.homeLon, o.homeLat)
		o.face(o.want)
		o.speed = o.target
		return
	}
	o.speed = o.target
	o.want = o.f64() * 2 * math.Pi
	o.face(o.want)
	o.nextTurn = w.now + int64(o.f64()*600)
}

func (w *World) newRoute(o *object, lon, lat float64) {
	for i := 0; ; i++ {
		c := w.city(o)
		d := geo.Distance(lon, lat, c.Lon, c.Lat)
		if (d > 300e3 && d < 6000e3) || i > 50 {
			o.homeLon, o.homeLat = c.Lon, c.Lat
			break
		}
	}
	o.target = 180 + 80*o.f64()
	o.cruise = 7000 + 5000*o.f64()
}

func angleDiff(a, b float64) float64 { return math.Remainder(a-b, 2*math.Pi) }

// step advances one object by a second.
func (w *World) step(o *object, now int64) {
	if now >= o.nextTurn {
		w.decide(o, now)
	}
	if d := angleDiff(o.want, o.hdg); d != 0 {
		rate := 0.05
		switch o.kind {
		case wire.Maritime:
			rate = 0.01
		case wire.Air:
			rate = 0.03
		}
		if math.Abs(d) <= rate {
			o.face(o.want)
		} else {
			o.face(o.hdg + math.Copysign(rate, d))
		}
	}
	if o.speed != o.target {
		o.speed += math.Max(-1, math.Min(1, o.target-o.speed))
	}
	o.alt += o.climb
	o.lon, o.lat = geo.Step(o.lon, o.lat, o.speed*o.sh, o.speed*o.ch)
}

func (w *World) decide(o *object, now int64) {
	switch o.kind {
	case wire.Air:
		d := geo.Distance(o.lon, o.lat, o.homeLon, o.homeLat)
		if d < 8e3 {
			w.newRoute(o, o.lon, o.lat)
			d = geo.Distance(o.lon, o.lat, o.homeLon, o.homeLat)
		}
		o.want = geo.Bearing(o.lon, o.lat, o.homeLon, o.homeLat)
		goal := math.Min(o.cruise, 500+math.Max(0, d-8e3)*0.06)
		o.climb = math.Max(-12, math.Min(10, (goal-o.alt)/60))
		o.nextTurn = now + 10
	case wire.Ground:
		o.nextTurn = now + 60 + int64(o.f64()*600)
		o.target = 5 + 25*o.f64()
		if o.f64() < 0.1 {
			o.target = 0
		}
		o.want = o.hdg + (o.f64()-0.5)*2.4
		if geo.Distance(o.lon, o.lat, o.homeLon, o.homeLat) > 150e3 {
			o.want = geo.Bearing(o.lon, o.lat, o.homeLon, o.homeLat)
		}
		w.avoid(o, true, o.target*float64(o.nextTurn-now)+3e3)
	case wire.Maritime:
		o.nextTurn = now + 600 + int64(o.f64()*2400)
		o.want = o.hdg + (o.f64()-0.5)*0.9
		w.avoid(o, false, o.target*float64(o.nextTurn-now)+10e3)
	}
}

// avoid turns the planned course until the way ahead stays on the right side
// of the coast.
func (w *World) avoid(o *object, land bool, dist float64) {
	for i := 0; i < 24; i++ {
		h := o.want + float64((i+1)/2)*0.27*float64(1-2*(i%2))
		clear := true
		for f := 0.25; f <= 1; f += 0.25 {
			lon, lat, _ := geo.GreatCircle(o.lon, o.lat, h, dist*f)
			if w.chart.IsLand(lon, lat) != land || math.Abs(lat) > 75 {
				clear = false
				break
			}
		}
		if clear {
			o.want = h
			return
		}
	}
	o.target = 0 // boxed in: wait and try again later
	if o.kind == wire.Maritime {
		o.target = 1
	}
}

// Orbits returns fresh elements for every satellite, as an orbit service would
// publish them, and makes the simulated satellites follow them.
func (w *World) Orbits() []sgp4.OMM {
	epoch := time.Unix(w.now, 0).UTC()
	out := make([]sgp4.OMM, 0, len(w.sats))
	for i := range w.sats {
		s := &w.sats[i]
		var o sgp4.OMM
		if s.el == nil {
			// Planes at a few inclinations, spread evenly in node and phase.
			incs := []float64{53, 53, 70, 97.4}
			plane := i % 20
			o = sgp4.OMM{ObjectName: s.name, ObjectID: fmt.Sprintf("2026-001%c", 'A'+i%26), NoradCatID: 90001 + i,
				ClassificationType: "U", Inclination: incs[plane%4], Eccentricity: 0.0005,
				RAOfAscNode:     math.Mod(float64(plane)*18, 360),
				ArgOfPericenter: 90,
				MeanAnomaly:     math.Mod(float64(i/20)*360/math.Ceil(float64(len(w.sats))/20)+float64(plane)*13, 360)}
			a := geo.A + (w.cfg.AltitudeKm+0.7*float64(plane-10))*1000
			o.MeanMotion = math.Sqrt(3.986004418e14/(a*a*a)) * 86400 / (2 * math.Pi)
		} else {
			o = advance(s.el, epoch)
		}
		o.EpochStr = epoch.Format("2006-01-02T15:04:05.000000")
		o.ElementSetNo++
		el, err := orbit.FromOMM(o, epoch)
		if err != nil {
			panic(err) // the simulator made these elements itself
		}
		s.el = el
		s.cosFOV = math.Cos(geo.FootprintAngle(w.cfg.AltitudeKm*1000, w.cfg.HalfFOVDeg))
		out = append(out, o)
	}
	return out
}

// advance moves mean elements to a new epoch with the main (J2) drift rates.
func advance(e *orbit.Elements, to time.Time) sgp4.OMM {
	o := e.OMM
	dt := to.Sub(e.Epoch).Seconds()
	n := o.MeanMotion * 2 * math.Pi / 86400
	a := math.Cbrt(3.986004418e14 / (n * n))
	ci := math.Cos(o.Inclination * geo.Deg)
	p := a * (1 - o.Eccentricity*o.Eccentricity)
	k := 1.5 * 1.08262998905e-3 * (6378135.0 / p) * (6378135.0 / p) * n
	norm := func(d float64) float64 { d = math.Mod(d, 360); return math.Mod(d+360, 360) }
	o.RAOfAscNode = norm(o.RAOfAscNode - k*ci*dt/geo.Deg)
	o.ArgOfPericenter = norm(o.ArgOfPericenter + k*(2-2.5*(1-ci*ci))*dt/geo.Deg)
	o.MeanAnomaly = norm(o.MeanAnomaly + n*dt/geo.Deg)
	return o
}

func (w *World) Sensors() []wire.Sensor {
	out := make([]wire.Sensor, len(w.sats))
	for i, s := range w.sats {
		out[i] = wire.Sensor{Satellite: s.name, HalfFOVDeg: w.cfg.HalfFOVDeg}
	}
	return out
}

// SetTasks replaces the plan that steers the sensors.
func (w *World) SetTasks(tasks []wire.Task) {
	w.regions = w.regions[:0]
	for i := range tasks {
		if tasks[i].Status == "planned" && tasks[i].End.Unix() > w.now {
			w.regions = append(w.regions, newRegion(&tasks[i]))
		}
	}
}

func (w *World) Now() time.Time { return time.Unix(w.now, 0).UTC() }

func unit(lon, lat float64) geo.Vec3 {
	sl, cl := math.Sincos(lat * geo.Deg)
	so, co := math.Sincos(lon * geo.Deg)
	return geo.Vec3{cl * co, cl * so, sl}
}

func (w *World) moveSatellites() {
	t := time.Unix(w.now, 5e8)
	parallel(len(w.sats), 32, func(i int) {
		s := &w.sats[i]
		p, err := s.el.ECEF(t)
		if err != nil {
			s.unit = geo.Vec3{}
			return
		}
		s.pos = p
		s.lon, s.lat, _ = geo.FromECEF(p)
		s.unit = unit(s.lon, s.lat)
	})
	if w.now%4 != 0 && w.seq > 0 {
		return
	}
	// Any point of a patch is within 7.1 degrees of its centre, and a satellite
	// moves under 0.3 degrees before the next refresh.
	pad := 7.5 * geo.Deg
	for i := range w.grid {
		c := unit(float64(i%skyW)*10-175, float64(i/skyW)*10-85)
		l := w.grid[i][:0]
		for j := range w.sats {
			if s := &w.sats[j]; c.Dot(s.unit) > math.Cos(math.Acos(s.cosFOV)+pad) {
				l = append(l, uint16(j))
			}
		}
		w.grid[i] = l
	}
}

// Step moves the world through one second and returns the measurements made in
// it, sorted by time. The slice is the caller's to keep.
func (w *World) Step() []wire.Measurement {
	w.moveSatellites()
	w.seq++
	now := w.now
	chunks := (len(w.objects) + chunk - 1) / chunk
	parts := make([][]wire.Measurement, chunks)
	parallel(chunks, 1, func(c int) {
		var out []wire.Measurement
		for i := c * chunk; i < min(len(w.objects), (c+1)*chunk); i++ {
			o := &w.objects[i]
			if (now+int64(o.id))%20 == 0 {
				o.tasked = false
				for r := range w.regions {
					if g := &w.regions[r]; g.start <= now && g.end > now && g.contains(o.lon, o.lat) {
						o.tasked = true
						break
					}
				}
			}
			for o.nextLook < float64(now+1) {
				if m, ok := w.look(o, o.nextLook); ok {
					out = append(out, m)
				}
				gap := w.cfg.RevisitSec
				if o.tasked {
					gap = w.cfg.TaskedSec
				}
				o.nextLook += gap * (0.8 + 0.4*o.f64())
			}
			w.step(o, now)
		}
		parts[c] = out
	})
	w.now++
	all := slices.Concat(parts...)
	all = w.clutter(all, now)
	slices.SortStableFunc(all, func(a, b wire.Measurement) int { return int(a.T - b.T) })
	return all
}

func (w *World) look(o *object, t float64) (wire.Measurement, bool) {
	dt := t - math.Floor(t)
	lon, lat := geo.Step(o.lon, o.lat, o.speed*o.sh*dt, o.speed*o.ch*dt)
	alt := o.alt + o.climb*dt
	u := unit(lon, lat)
	cell := min(skyH-1, int((lat+90)/10))*skyW + min(skyW-1, int((lon+180)/10))
	var seen [16]uint16
	n := 0
	for _, j := range w.grid[cell] {
		if s := &w.sats[j]; n < len(seen) && u.Dot(s.unit) > s.cosFOV {
			seen[n] = j
			n++
		}
	}
	if n == 0 {
		return wire.Measurement{}, false
	}
	s := &w.sats[seen[int(o.f64()*float64(n))]]
	scale := 1.0
	if o.tasked {
		scale = w.cfg.TaskedFactor
	}
	return w.measure(s, geo.ToECEF(lon, lat, alt), o.kind, t, scale, o.norm, 18+4*o.norm()), true
}

// measure adds noise shaped by the viewing geometry: small across the line of
// sight, larger along it.
func (w *World) measure(s *satellite, p geo.Vec3, k wire.Kind, t, scale float64, norm func() float64, value float64) wire.Measurement {
	los := p.Sub(s.pos)
	rng := los.Norm()
	los = los.Scale(1 / rng)
	sc, sr := w.cfg.AngleSigma*rng*scale, w.cfg.RangeSigma*scale
	g := geo.Vec3{norm(), norm(), norm()}
	err := g.Scale(sc).Add(los.Scale((sr - sc) * g.Dot(los)))
	lon, lat, alt := geo.FromECEF(p.Add(err))
	a, b := sc*sc, sr*sr-sc*sc
	return wire.Measurement{
		T: int64(t * 1000), Lon: lon, Lat: lat, Alt: float32(alt), Kind: k, Sensor: s.name, Value: float32(value),
		Cov: [6]float32{
			float32(a + b*los[0]*los[0]), float32(b * los[0] * los[1]), float32(b * los[0] * los[2]),
			float32(a + b*los[1]*los[1]), float32(b * los[1] * los[2]), float32(a + b*los[2]*los[2])},
	}
}

// clutter adds false detections at random places the satellites can see.
func (w *World) clutter(all []wire.Measurement, now int64) []wire.Measurement {
	r := w.noise
	for n := float64(len(all)) * w.cfg.FalseAlarms; n > 0 && len(w.sats) > 0; n-- {
		if n < 1 && r.Float64() > n {
			break
		}
		s := &w.sats[r.IntN(len(w.sats))]
		ang := math.Acos(1 - r.Float64()*(1-s.cosFOV))
		lon, lat, _ := geo.GreatCircle(s.lon, s.lat, r.Float64()*2*math.Pi, ang*6371008.8)
		k, alt := wire.Maritime, 0.0
		if w.chart.IsLand(lon, lat) {
			k, alt = wire.Ground, 100
		}
		if r.Float64() < 0.3 {
			k, alt = wire.Air, 12000*r.Float64()
		}
		all = append(all, w.measure(s, geo.ToECEF(lon, lat, alt), k, float64(now)+r.Float64(), 1, r.NormFloat64, 10+4*r.NormFloat64()))
	}
	return all
}

// Truth returns the exact state of every object at the current second.
func (w *World) Truth() []wire.Truth {
	out := make([]wire.Truth, len(w.objects))
	for i := range w.objects {
		o := &w.objects[i]
		out[i] = wire.Truth{Object: fmt.Sprintf("OBJ-%05d", o.id), Kind: o.kind, T: w.now * 1000,
			Lon: o.lon, Lat: o.lat, Alt: float32(o.alt),
			VE: float32(o.speed * o.sh), VN: float32(o.speed * o.ch), VU: float32(o.climb)}
	}
	return out
}

// parallel runs f for 0..n-1 on every core, handing out work in batches.
func parallel(n, batch int, f func(int)) {
	p := min(runtime.GOMAXPROCS(0), (n+batch-1)/batch)
	if p <= 1 {
		for i := 0; i < n; i++ {
			f(i)
		}
		return
	}
	var wg sync.WaitGroup
	for g := 0; g < p; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := g * batch; b < n; b += p * batch {
				for i := b; i < min(n, b+batch); i++ {
					f(i)
				}
			}
		}()
	}
	wg.Wait()
}
