// Package sigint simulates emitters and the satellites that hear them. Emitters
// follow what their entities do; satellites listen to one band after another,
// store what they hear until they pass a ground station, and some can tell where
// it came from.
package sigint

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

type System struct {
	cfg    Config
	env    hifi.Env
	sats   []*space.Satellite
	groups []*group
	units  []unit
	bands  map[Dwell][]int // units by the band in which they send
	ids    int
}

// group is what listens as one: a satellite or a cluster of them.
type group struct {
	Fleet
	sats   []*space.Satellite
	names  []string
	rng    *rand.Rand
	down   downlink
	step   int
	wake   time.Time // nothing to do before this
	inPass bool
	bias   float64 // of the interferometer during this pass, degrees
}

func New(env hifi.Env, cfg Config) (*System, error) {
	s := &System{cfg: cfg, env: env, bands: map[Dwell][]int{}}
	es := env.World.Entities()
	for i := range es {
		for _, e := range EmittersOf(env, &es[i]) {
			s.units = append(s.units, unit{Emitter: e, persona: es[i].Persona, kind: es[i].Class.Kind, rng: env.Rand("sigint/use/" + e.ID)})
		}
	}
	var stations []geo.Vec3
	for _, p := range cfg.Stations {
		stations = append(stations, geo.ToECEF(p.Lon, p.Lat, 0))
	}
	number := 93000
	for _, f := range cfg.Fleets {
		if f.Members < 1 || (f.Level == geolocation) != (f.Members >= 3) || len(f.Plan) == 0 {
			return nil, fmt.Errorf("fleet %s: %d members and %d dwells do not suit %s", f.Prefix, f.Members, len(f.Plan), f.Level)
		}
		// A triangle, or a diamond with a fourth: two behind each other and the
		// others half way, in planes to the left and right.
		offsets := [][2]float64{{0, 0}, {1, 0}, {0.5, 1}, {0.5, -1}}
		if f.Members > len(offsets) {
			return nil, fmt.Errorf("fleet %s: at most %d members", f.Prefix, len(offsets))
		}
		groups := make([]*group, f.Total)
		for m := range f.Members {
			shell := f.Shell
			if f.Members > 1 {
				shell.Prefix += "-" + string(rune('A'+m))
			}
			// Turning the plane by its node also moves a satellite along its orbit,
			// by the cosine of the inclination: taken back here.
			shell.RAAN += offsets[m][1] * f.CrossDeg
			shell.Anomaly += offsets[m][0]*f.AlongDeg - offsets[m][1]*f.CrossDeg*math.Cos(f.Inclination*geo.Deg)
			sats, err := shell.Make(env.Start, number)
			if err != nil {
				return nil, err
			}
			number += len(sats)
			for i, sat := range sats {
				if m == 0 {
					groups[i] = &group{Fleet: f, rng: env.Rand("sigint/" + sat.Name),
						down: downlink{sat: sat, stations: stations, minEl: math.Sin(cfg.StationElevation * geo.Deg), chance: cfg.ContactChance, rng: env.Rand("sigint/contacts/" + sat.Name)}}
				}
				groups[i].sats, groups[i].names = append(groups[i].sats, sat), append(groups[i].names, sat.Name)
				s.sats = append(s.sats, sat)
			}
		}
		s.groups = append(s.groups, groups...)
		for _, d := range f.Plan {
			if _, ok := s.bands[d]; ok {
				continue
			}
			s.bands[d] = []int{}
			for i := range s.units {
				if v := s.units[i].Frequency; v >= d.Lo && v < d.Hi {
					s.bands[d] = append(s.bands[d], i)
				}
			}
		}
	}
	return s, nil
}

func (s *System) Name() string                   { return "sigint" }
func (s *System) Satellites() []*space.Satellite { return s.sats }

func (s *System) Step(ctx context.Context, emit hifi.Emit) error {
	now, states := s.env.World.Now(), s.env.World.States()
	unix := now.Unix()
	for i := range s.units {
		s.units[i].step(unix, &states[s.units[i].Entity])
	}
	for _, g := range s.groups {
		if !now.Before(g.wake) {
			s.listen(g, now, states, emit)
		}
	}
	return ctx.Err()
}

// near says whether a satellite can see any of the region.
func near(g *group, sat geo.Vec3) bool {
	lon, lat, alt := geo.FromECEF(sat)
	x, y := max(world.West, min(world.East, lon)), max(world.South, min(world.North, lat))
	return geo.Distance(lon, lat, x, y) < geo.FootprintAngle(alt, g.HalfFOV)*6371008.8
}

type catch struct {
	u   *unit
	all []heard // by member of the group
	n   int     // how many of them heard it
}

// listen starts one dwell of a group and works out all that comes of it. What
// the emitters do is taken from the first moment, for which bearings and
// positions hold too: a dwell lasts a few seconds only.
func (s *System) listen(g *group, now time.Time, states []world.State, emit hifi.Emit) {
	pos, vel := make([]geo.Vec3, len(g.sats)), make([]geo.Vec3, len(g.sats))
	pos[0], vel[0] = g.sats[0].At(now)
	if !near(g, pos[0]) {
		g.inPass, g.wake = false, now.Add(20*time.Second)
		return
	}
	for i := 1; i < len(g.sats); i++ {
		pos[i], vel[i] = g.sats[i].At(now)
	}
	if !g.inPass {
		g.inPass, g.bias = true, g.Boresite*g.rng.NormFloat64()
		g.step = g.rng.IntN(len(g.Plan))
	}
	d := g.Plan[g.step%len(g.Plan)]
	g.step++
	dwell := float64(d.Seconds)
	end := now.Add(time.Duration(d.Seconds) * time.Second)
	g.wake = end.Add(time.Second) // to tune

	axis := down(pos[0])
	if g.Spot > 0 {
		var ok bool
		if axis, ok = g.aim(pos[0]); !ok {
			return
		}
	}
	since := now.Sub(s.env.Start).Seconds()
	var caught []catch
	for _, i := range s.bands[d] {
		u := &s.units[i]
		if !u.on {
			continue
		}
		st := &states[u.Entity]
		h, ok := view(st, pos[0], g.MinElevation, g.HalfFOV)
		if !ok {
			continue
		}
		if g.Spot > 0 {
			to := st.Pos.Sub(pos[0])
			if to.Dot(axis) < math.Cos(g.Spot*geo.Deg)*to.Norm() {
				continue
			}
		}
		heardFor := dwell
		if u.Bursts > 0 {
			// The chance that one of many bursts at random moments falls in the dwell.
			rate := u.Bursts / 3600
			if g.rng.Float64() > 1-math.Exp(-rate*(dwell+u.BurstLength)) {
				continue
			}
			heardFor = min(dwell, u.BurstLength)
		}
		if h.el < 25 && st.Alt < 4000 && !world.Visible(st.Pos, pos[0]) {
			continue
		}
		c := catch{u: u}
		for m := range pos {
			if m > 0 {
				if h, ok = view(st, pos[m], g.MinElevation, g.HalfFOV+5); !ok {
					c.all = append(c.all, heard{})
					continue
				}
			}
			h, ok = receive(u, st, h, g.Gain, since, heardFor)
			if ok {
				c.n++
			} else {
				h.pulses, h.steady = -1, false
			}
			c.all = append(c.all, h)
		}
		if c.n > 0 {
			caught = append(caught, c)
		}
	}
	for len(caught) > g.Capacity { // lose any
		i := g.rng.IntN(len(caught))
		caught = slices.Delete(caught, i, i+1)
	}
	// In any order, or IDs would rise with the entities' numbers and end with the ghost.
	g.rng.Shuffle(len(caught), func(i, j int) { caught[i], caught[j] = caught[j], caught[i] })
	ghost := -1
	if g.rng.Float64() < s.cfg.Ghosts*float64(len(caught)) {
		ghost = g.rng.IntN(len(caught))
	}
	for i := range caught {
		if i == ghost {
			s.ghost(g, d, now, end, pos, vel, axis, emit)
		}
		s.report(g, &caught[i], &states[caught[i].u.Entity], now, end, pos, vel, axis, emit)
	}
}

// aim points the beam at a random place of the region that the satellite sees.
func (g *group) aim(pos geo.Vec3) (geo.Vec3, bool) {
	for range 40 {
		p := geo.ToECEF(between(g.rng, world.West, world.East), between(g.rng, world.South, world.North), 0)
		if space.OffNadir(p, pos) < g.HalfFOV-g.Spot {
			a := p.Sub(pos)
			return a.Scale(1 / a.Norm()), true
		}
	}
	return geo.Vec3{}, false
}

func (g *group) region(pos, axis geo.Vec3) [][2]float64 {
	if g.Spot > 0 {
		return cone(pos, axis, g.Spot, 24)
	}
	return cone(pos, axis, g.HalfFOV, 36)
}

// signal starts a file.
func (s *System) signal(g *group, now, end time.Time, pos, vel geo.Vec3) feed.Signal {
	s.ids++
	return feed.Signal{Header: feed.Header{ID: fmt.Sprintf("sig-%07d", s.ids), Feed: feed.Signals, Collected: now, Sensor: g.names[0]},
		Level: detection, Platform: feed.Platform{Pos: roundVec(pos, 1), Vel: roundVec(vel, 3)}, End: end}
}

func roundVec(v geo.Vec3, digits int) geo.Vec3 {
	return geo.Vec3{round(v[0], digits), round(v[1], digits), round(v[2], digits)}
}

func (s *System) send(g *group, f feed.Signal, entities []string, note string, emit hifi.Emit) {
	f.Available = g.down.deliver(f.End, s.cfg.Processing[f.Level], g.rng)
	emit(hifi.Item{Header: f.Header, Ext: "json", Entities: entities, Note: note, Data: func() ([]byte, error) { return json.Marshal(f) }})
}

// report makes the file for one emitter that was heard.
func (s *System) report(g *group, c *catch, st *world.State, now, end time.Time, pos, vel []geo.Vec3, axis geo.Vec3, emit hifi.Emit) {
	first := slices.IndexFunc(c.all, func(h heard) bool { return h.pulses >= 0 })
	h := c.all[first]
	dwell := end.Sub(now).Seconds()
	if c.u.Bursts > 0 {
		dwell = min(dwell, c.u.BurstLength)
		end = now.Add(time.Duration(dwell * 1e9))
	}
	f := s.signal(g, now, end, pos[first], vel[first])
	f.Region = g.region(pos[0], axis)
	for i, x := range c.all {
		if x.pulses >= 0 {
			f.Collectors = append(f.Collectors, g.names[i])
		}
	}
	f.Sensor = f.Collectors[0]

	// Frequency and pulse intervals arrive shifted by the satellite's motion. A
	// detection is corrected as if it came from the middle of the region.
	v := st.VelECEF()
	_, rate := observe([]receiver{{pos: pos[first], vel: vel[first]}}, st.Pos, v)
	doppler, sigma := 0.0, 1e-7
	switch {
	case g.Level == geolocation && c.steady() >= 3:
		// Solved for together with the place; decided below.
	case g.Level == bearing:
		sigma = 3e-6
		doppler = sigma * g.rng.NormFloat64()
	default:
		mid, _ := hit(pos[0], axis)
		_, r0 := observe([]receiver{{pos: pos[first], vel: vel[first]}}, mid, geo.Vec3{})
		doppler, sigma = -(rate[0]-r0[0])/light, 1.2e-5
		if g.Spot > 0 {
			sigma = 5e-6
		}
	}
	f.Params = measure(c.u, h, now.Sub(s.env.Start).Hours(), dwell, doppler, sigma, g.rng)
	f.Emitters = guess(&f.Params)
	note := c.u.Kind // tells the truth files which emitter of the entity it was
	if m := f.Params.PRI; m > 0 && g.rng.Float64() < s.cfg.WrongPRI {
		// Pulse trains get taken apart wrongly: every other pulse missed, or two
		// trains of the same emitter taken for one.
		k, name := 2.0, " pri_doubled"
		if g.rng.Float64() < 0.4 {
			k, name = 0.5, " pri_halved"
		}
		f.Params.PRI, f.Params.PRISigma, note = round(m*k, 4), roundTo(f.Params.PRISigma*k, 2), note+name
		f.Emitters = guess(&f.Params)
	}
	switch g.Level {
	case bearing:
		g.direction(&f, st, h, pos[0])
	case geolocation:
		g.position(&f, c, st, v, pos, vel, dwell)
	}
	s.send(g, f, []string{s.env.World.Entities()[c.u.Entity].ID}, note, emit)
}

// steady counts the receivers that heard the emitter all the time: a narrow beam
// reaches the satellites of a cluster one after another, and with different
// pulses, so only what they hear together can be compared.
func (c *catch) steady() (n int) {
	for _, h := range c.all {
		if h.steady {
			n++
		}
	}
	return
}

// direction adds a line of bearing. An interferometer measures the angle at the
// satellite to about wavelength / (2 pi D sqrt(SNR)) and not better than its
// calibration (Skolnik; D is 1 m). On the ground the azimuth is uncertain by
// that over the sine of the angle from straight down.
func (g *group) direction(f *feed.Signal, st *world.State, h heard, pos geo.Vec3) {
	lon, lat, _ := geo.FromECEF(pos)
	noise := light / (f.Params.Frequency * 1e6) / (2 * math.Pi * math.Sqrt(math.Pow(10, h.snr/10))) / geo.Deg
	off := math.Sin(space.OffNadir(st.Pos, pos) * geo.Deg)
	random := math.Hypot(g.Array, noise)
	sigma := math.Hypot(random, g.Boresite) / off
	if sigma > 12 { // nearly straight down: no direction worth telling
		return
	}
	az := geo.Bearing(lon, lat, st.Lon, st.Lat)/geo.Deg + (g.bias+random*g.rng.NormFloat64())/off
	az = math.Mod(az+720, 360)
	_, _, alt := geo.FromECEF(pos)
	f.Level = bearing
	f.Bearing = &feed.Bearing{Azimuth: round(az, 2), Sigma: round(sigma, 2), Line: lineOut(lon, lat, az, geo.FootprintAngle(alt, g.HalfFOV)*6371008.8)}
}

// priorOf turns what the emitter seems to be into how high and how fast it may be.
// If it could be of two sorts, the spreads are mixed.
func priorOf(gs []feed.Guess) prior {
	spread := map[string][3]float64{ // height, speed, climb; one sigma
		"maritime": {30, 6, 0.3}, "ground": {900, 7, 0.3}, "air": {11000, 220, 8}, "any": {5000, 80, 3}}
	var sum float64
	var v [3]float64
	for _, x := range gs {
		if t := TypeOf(x.Name); t != nil && x.Prob >= 0.05 {
			for k, y := range spread[t.Platform] {
				v[k] += x.Prob * y * y
			}
			sum += x.Prob
		}
	}
	if sum == 0 {
		v, sum = [3]float64{5000 * 5000, 80 * 80, 9}, 1
	}
	return prior{height: math.Sqrt(v[0] / sum), speed: math.Sqrt(v[1] / sum), climb: math.Sqrt(v[2] / sum), maxMajor: 60e3, iterLimit: 12}
}

// arrival is how well one receiver measures time and frequency of arrival, as
// metres and metres a second (Stein, IEEE Trans. ASSP 29(3), 1981), with the
// errors of its clock and orbit and, at VHF, of the ionosphere below.
func (g *group) arrival(p *feed.SignalParams, h heard, dwell float64) (sigmaR, sigmaV float64) {
	f, b := p.Frequency*1e6, p.Bandwidth*1e6
	samples := b * dwell // time-bandwidth product
	snr := math.Pow(10, h.snr/10)
	if p.PRI > 0 {
		samples = max(1, b*p.PulseWidth*1e-6) * max(1, math.Min(h.sidePulses, float64(p.Pulses)))
	}
	t := 0.55 / b / math.Sqrt(2*samples*snr)
	v := 0.55 / dwell / math.Sqrt(2*samples*snr)
	// 40.3 TEC / (c f²) is the delay; a tenth of 10 TECU differs from path to path.
	ion := 0.1 * 40.3 * 1e17 / (light * f * f)
	t = math.Sqrt(t*t + g.TimingNS*g.TimingNS*1e-18 + ion*ion)
	v = math.Sqrt(v*v + 0.05*0.05 + g.Clock*g.Clock*f*f)
	return t * light, v * light / f
}

// position adds a place from the differences between three receivers or more.
func (g *group) position(f *feed.Signal, c *catch, st *world.State, v geo.Vec3, pos, vel []geo.Vec3, dwell float64) {
	if c.steady() < 3 {
		return
	}
	var rs []receiver
	f.Collectors = nil
	for i, h := range c.all {
		if h.steady {
			sr, sv := g.arrival(&f.Params, h, dwell)
			rs = append(rs, receiver{pos[i], vel[i], sr, sv})
			f.Collectors = append(f.Collectors, g.names[i])
		}
	}
	rng, rate := observe(rs, st.Pos, v)
	for i := range rs {
		rng[i] += rs[i].sigmaR * g.rng.NormFloat64()
		rate[i] += rs[i].sigmaV * g.rng.NormFloat64()
	}
	// The search starts at the truth: which of several solutions is the right one
	// is taken as settled, which three receivers in a triangle allow.
	x, err := locate(rs, rng, rate, priorOf(f.Emitters), st.Lon, st.Lat)
	if err != nil {
		return
	}
	// With the height unknown, places that fit lie on a curve and not on the
	// straight axis of the ellipsoid. How far it bends away, about L²/2r over a
	// length L at range r, is a further error in every direction.
	bend := (x.cov[0][0] + x.cov[1][1] + x.cov[2][2]) / 2 / c.all[0].dist
	bend *= bend
	p := feed.FromENU(round(x.lon, 6), round(x.lat, 6), round(x.alt, 1), geo.Cov3{x.cov[0][0] + bend, x.cov[0][1], x.cov[0][2], x.cov[1][1] + bend, x.cov[1][2], x.cov[2][2] + bend})
	for i := range p.Cov {
		p.Cov[i] = roundTo(p.Cov[i], 7)
	}
	f.Level, f.Position, f.Method = geolocation, &p, fmt.Sprintf("TDOA/FDOA, %d receivers", len(rs))
}

// ghost makes a file about nothing: noise, reflections and pulses of several
// emitters taken for one.
func (s *System) ghost(g *group, d Dwell, now, end time.Time, pos, vel []geo.Vec3, axis geo.Vec3, emit hifi.Emit) {
	r := g.rng
	f := s.signal(g, now, end, pos[0], vel[0])
	f.Region, f.Collectors = g.region(pos[0], axis), g.names[:1]
	freq := between(r, d.Lo, d.Hi)
	snr := threshold + 3*r.ExpFloat64()
	f.Params = feed.SignalParams{Frequency: round(freq, 4), FrequencySigma: roundTo(freq*2e-5+0.05, 2), PRIType: "none", ScanType: "unknown",
		Bandwidth: roundTo(math.Exp(between(r, -3, 2)), 3), SNR: round(snr, 1)}
	if d.Lo > 1000 {
		pri := math.Exp(between(r, math.Log(50), math.Log(5000)))
		f.Params.PRI, f.Params.PRISigma, f.Params.PRIType = round(pri, 3), roundTo(pri*0.01, 2), "jitter"
		f.Params.PulseWidth, f.Params.Pulses = round(math.Exp(between(r, -2.5, 2)), 3), minPulses+r.IntN(30)
	}
	f.Params.Power = round(snr+noise(freq, f.Params.Bandwidth), 1)
	f.Emitters = guess(&f.Params)
	lon, lat, alt := geo.FromECEF(pos[0])
	far := geo.FootprintAngle(alt, g.HalfFOV) * 6371008.8
	switch g.Level {
	case bearing:
		az := 360 * r.Float64()
		f.Level = bearing
		f.Bearing = &feed.Bearing{Azimuth: round(az, 2), Sigma: round(between(r, 2, 6), 2), Line: lineOut(lon, lat, az, far)}
	case geolocation:
		x, y, _ := geo.GreatCircle(lon, lat, 2*math.Pi*r.Float64(), far*math.Sqrt(r.Float64()))
		a, b := between(r, 2e3, 2e4), between(r, 5e2, 2e3)
		p := feed.FromENU(round(x, 6), round(y, 6), 0, geo.Cov3{a * a, 0, 0, b * b, 0, 1e6})
		f.Level, f.Position, f.Collectors = geolocation, &p, g.names
		f.Method = fmt.Sprintf("TDOA/FDOA, %d receivers", len(g.names))
	}
	s.send(g, f, nil, "spurious", emit)
}
