// Package mti simulates radar satellites that detect what moves, on the ground,
// at sea and in the air, and that measure how it reflects.
package mti

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/signature"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

const (
	catalogue = 61000 // number of the first satellite
	window    = "taylor35"
	viewEvery = 4
	still     = 0.05 // m/s: slower than this counts as standing
)

type System struct {
	env        hifi.Env
	cfg        Config
	sats       []*space.Satellite
	free       []float64 // for each satellite, when it can start the next dwell, in seconds since the start
	cells      []cell
	centre     geo.Vec3 // of the cells, with the distance to the farthest
	radius     float64
	modes      [3]*Mode
	looks      [3]int     // cells of range and coherent intervals that the detector adds up
	limits     [3]float64 // threshold for their sum
	wavelength float64
	power      [3]float64 // what of the radar equation is the same for all dwells of a mode
	enough     [3]float64 // m² that a dwell should be able to see, over the energy that takes
	models     []*signature.Model
	rnd        *rand.Rand
	made       int
	// OnDwell, if set, is told of every dwell. Checks use it.
	OnDwell func(*Dwell)

	// Kept between steps to spare the garbage collector.
	jobs   []job
	view   [][]view // for each satellite, renewed every viewEvery seconds
	active []active
	batch  []*measured // detections of the present dwell
}

// active is an entity that a radar could detect now.
type active struct {
	num int
	pos geo.Vec3
}

// Dwell is one look at one place.
type Dwell struct {
	ID        string
	Sat       int
	Mode      int
	Mid       time.Time
	Lon, Lat  float64 // of the middle of the beam on the ground
	Grazing   float64
	Beams     float64 // receive beams side by side
	Rows      float64 // beam heights stacked in elevation
	truth     frame
	told      frame // as the radar believes it
	u, w      float64
	uHalf     float64
	wHalf     float64
	dist      float64
	gain      float64 // signal to noise for 1 m², at the reference distance, in the middle of the beam
	rain      float64
	seaState  float64
	wind      float64
	cellNum   int
	along     float64 // pointing errors, radians
	elevation float64
	biasRange float64
	biasRate  float64
	biasGain  float64 // dB
}

func New(env hifi.Env, cfg Config) (*System, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	s := &System{env: env, cfg: cfg, rnd: env.Rand("mti")}
	var err error
	if s.sats, err = cfg.Constellation.Make(env.Start, catalogue); err != nil {
		return nil, err
	}
	s.free, s.view = make([]float64, len(s.sats)), make([][]view, len(s.sats))
	r := &s.cfg.Radar
	s.wavelength = lightSpeed / r.Frequency
	s.modes = [3]*Mode{&s.cfg.Ground, &s.cfg.Maritime, &s.cfg.Air}
	for i, m := range s.modes {
		s.looks[i] = len(m.PRFs) * max(1, int(math.Round(m.Cell*2*m.Bandwidth/lightSpeed)))
		s.limits[i] = threshold(s.looks[i], m.PFA)
		area := r.Length * r.Height * r.Efficiency
		s.power[i] = r.Power * m.Dwell() * 4 * math.Pi * area * area / (s.wavelength * s.wavelength) /
			(16 * math.Pi * math.Pi * boltzmann * 290 * undB(r.NoiseFigure+r.Loss))
		s.enough[i] = m.Target / undB(m.Enough)
	}
	for i := range env.World.Entities() {
		e := &env.World.Entities()[i]
		s.models = append(s.models, signature.For(e.Class.ID, uint64(e.Num)))
	}
	s.cells = makeCells(env, &s.cfg)
	for _, c := range s.cells {
		s.centre = s.centre.Add(c.pos.Scale(1 / float64(len(s.cells))))
	}
	for _, c := range s.cells {
		s.radius = max(s.radius, c.pos.Sub(s.centre).Norm())
	}
	return s, nil
}

func (s *System) Name() string                   { return "mti" }
func (s *System) Satellites() []*space.Satellite { return s.sats }

func (s *System) Step(ctx context.Context, emit hifi.Emit) error {
	now := s.env.World.Now()
	t0 := now.Sub(s.env.Start).Seconds()
	s.active = s.active[:0]
	states := s.env.World.States()
	for i := range states {
		if st := &states[i]; st.Phase == "away" { // outside the region
			continue
		} else if moves(st) || rotates(s.env.World.Entities()[i].Class.ID, st) {
			s.active = append(s.active, active{i, st.Pos})
		}
	}
	// The satellites take turns in choosing first.
	for k := range s.sats {
		i := (k + int(t0)) % len(s.sats)
		s.free[i] = max(s.free[i], t0-0.5)
		if (int(t0)+i)%viewEvery == 0 || s.view[i] == nil {
			f := newFrame(s.sats[i].At(now))
			s.view[i] = s.views(&f, append(s.view[i][:0], view{})[:0])
		}
		if len(s.view[i]) == 0 {
			s.free[i] = t0 + 1
			continue
		}
		jobs := s.plan(s.view[i], t0)
		for _, j := range jobs {
			mode := s.modes[j.mode]
			c := &s.cells[j.v.cell]
			mid := s.free[i] + mode.Dwell()/2
			if mid >= t0+1 {
				break
			}
			if (mid-c.last[j.mode])*c.boost < mode.Rest*mode.Goal {
				continue // a wide beam covered it since
			}
			s.free[i] += mode.Dwell() + s.cfg.Radar.Overhead
			// Whole milliseconds, as in the files.
			at := now.Add(time.Duration(math.Round((mid-t0)*1000)) * time.Millisecond)
			d := s.point(i, j, at)
			for _, v := range s.view[i] {
				if math.Abs(v.u-j.v.u) < d.uHalf && math.Abs(v.w-j.v.w) < d.wHalf {
					// A weak look counts in part, but nothing is looked at again at once.
					last := &s.cells[v.cell].last[j.mode]
					*last = max(*last, mid-min(0.15, 1-v.credit[j.mode])*mode.Goal)
				}
			}
			if s.OnDwell != nil {
				s.OnDwell(d)
			}
			s.detect(d, states, now, emit)
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if len(jobs) == 0 || s.free[i] < t0 {
			s.free[i] = t0 + 1 // idle: nothing is due
		}
	}
	return nil
}

// moves leaves out a ship that only heaves at its berth: the notch would take
// nearly all of it, and a tracker of what moves has no use for the rest.
func moves(st *world.State) bool {
	return math.Abs(st.VE)+math.Abs(st.VN) > still || st.Domain == wire.Air && math.Abs(st.VU) > still
}

// rotates reports whether something on a standing entity turns, so that it can
// be detected all the same: the rotor of a hovering helicopter, the antenna of
// an air-surveillance radar at work.
func rotates(class string, st *world.State) bool {
	switch class {
	case "helicopter":
		return st.Domain == wire.Air
	case "radar_vehicle":
		return st.Phase == "halted" && st.Site < 0 // on station, with its radar on
	}
	return false
}

// point aims a satellite at a cell and works out what the beam then does.
func (s *System) point(sat int, j job, at time.Time) *Dwell {
	r, c, e := &s.cfg.Radar, &s.cells[j.v.cell], &s.cfg.Errors
	pos, vel := s.sats[sat].At(at)
	d := &Dwell{Sat: sat, Mode: j.mode, Mid: at, Lon: c.lon, Lat: c.lat, cellNum: j.v.cell, truth: newFrame(pos, vel)}
	d.ID = fmt.Sprintf("%s-%s", s.sats[sat].Name, at.Format("20060102T150405.000"))
	d.dist, d.u, d.w = d.truth.look(c.pos)
	sg := c.pos.Sub(pos).Dot(c.up) / -d.dist
	d.Grazing = math.Asin(sg) / geo.Deg

	d.gain, d.Beams, d.Rows = s.budget(j.mode, c.size, d.dist, d.u, d.w, sg)
	d.uHalf = d.Beams * halfPower * s.wavelength / r.Length / 2
	d.wHalf = d.Rows * halfPower * s.wavelength / (r.Height * math.Cos(d.w)) / 2

	w := s.env.World.Weather(c.lon, c.lat, at)
	d.rain, d.seaState, d.wind = w.Rain, w.SeaState, math.Hypot(w.WindE, w.WindN)

	d.gain *= attenuation(d.Grazing, d.rain)

	n := s.rnd.NormFloat64
	shift := geo.Vec3{n(), n(), n()}.Scale(e.Ephemeris)
	d.told = newFrame(pos.Add(shift), vel.Add(geo.Vec3{n(), n(), n()}.Scale(e.Velocity)))
	d.along, d.elevation = n()*e.Along, n()*e.Elevation
	d.biasRange, d.biasGain = n()*e.Range, n()*e.Gain
	return d
}

// budget is the radar equation for energy: average power times time and two
// gains over noise. It gives the signal to noise that 1 m² returns in the middle
// of a dwell in clear air, without the loss in the air. The transmit beam is
// widened until the footprint holds a cell of the given size, and that many
// receive beams are formed at the same time.
func (s *System) budget(mode int, size, dist, u, w, sinGrazing float64) (gain, beams, rows float64) {
	r := &s.cfg.Radar
	cu, cw := math.Sqrt(1-u*u), math.Cos(w)
	beams = math.Ceil(1.25 * size * cu / dist / (halfPower * s.wavelength / r.Length))
	rows = max(1, 1.25*size*sinGrazing/dist*r.Height*cw/(halfPower*s.wavelength))
	loss := cu * cw // of the scan, on both ways
	loss = loss * loss * math.Sqrt(loss)
	d2 := dist * dist
	return s.power[mode] * loss / (beams * rows * d2 * d2), beams, rows
}

// beamLoss is the loss of a target off the middle of its beam, there and back.
// In elevation the beam is as wide as the footprint; along the track it lies
// between two of the receive beams that stand side by side.
func (d *Dwell) beamLoss(du, dw float64) float64 {
	b := 2 * d.uHalf / d.Beams
	x := math.Mod((du+d.uHalf)/b, 1) - 0.5
	return undB(-3*4*x*x - 2*3*dw*dw/(d.wHalf*d.wHalf))
}

// contact is what reaches one resolution cell: one target or several.
type contact struct {
	members       []member
	dist, u, w    float64 // true, of the strongest
	rate          float64 // true range rate, m/s
	extent        float64 // along the line of sight, metres
	gain          float64 // signal to noise for 1 m²
	energy        float64 // of all intervals, over noise, after clutter
	angle         float64 // the part of it that tells the angle
	kept          float64 // share of energy that clutter leaves
	height, slack float64 // above ground, and how well elevation tells it
}

type member struct {
	state world.State
	num   int
	model *signature.Model // nil for a part that turns
	look  signature.Look
	rcs   float64 // m²
	dist  float64
}

// detect finds what one dwell sees and emits a file for each detection.
func (s *System) detect(d *Dwell, states []world.State, now time.Time, emit hifi.Emit) {
	mode := s.modes[d.Mode]
	dt := d.Mid.Sub(now).Seconds()
	axis := d.truth.direction(d.u, d.w)
	reach := 1.1*d.dist*math.Hypot(d.uHalf/math.Sqrt(1-d.u*d.u), d.wHalf) + 1000
	var found []contact
	p, reach2 := d.truth.pos, reach*reach
	for i := range s.active {
		// Written out, because this runs for every entity and dwell.
		a := &s.active[i]
		x, y, z := a.pos[0]-p[0], a.pos[1]-p[1], a.pos[2]-p[2]
		along := x*axis[0] + y*axis[1] + z*axis[2]
		if x*x+y*y+z*z-along*along > reach2 || along < 0 {
			continue
		}
		found = s.illuminate(d, mode, states[a.num].After(dt), found)
	}
	found = s.merge(d, mode, found)
	for i := range found {
		s.decide(d, mode, &found[i])
	}
	s.falseAlarms(d, mode)
	// Numbered in the order of the entities, IDs would tell which is which and
	// that false alarms come last.
	s.rnd.Shuffle(len(s.batch), func(i, j int) { s.batch[i], s.batch[j] = s.batch[j], s.batch[i] })
	for _, m := range s.batch {
		s.emit(d, m, emit)
	}
	s.batch = s.batch[:0]
}

// illuminate adds what the beam gets back from one entity, if anything.
func (s *System) illuminate(d *Dwell, mode *Mode, st world.State, found []contact) []contact {
	dist, u, w := d.truth.look(st.Pos)
	du, dw := u-d.u, w-d.w
	if math.Abs(du) >= d.uHalf || math.Abs(dw) >= d.wHalf {
		return found
	}
	// The radar knows the coast: it leaves ships to the maritime mode and vehicles
	// to the ground mode, except within half a kilometre of the shore.
	if d.Mode != air && st.Domain != wire.Air && !nearShore(st.Lon, st.Lat, d.Mode == maritime) {
		return found
	}
	if st.Alt < 6000 && !world.Visible(st.Pos, d.truth.pos) {
		return found
	}
	e := &s.env.World.Entities()[st.Num]
	sight := d.truth.direction(u, w) // from the radar to the target
	c := contact{dist: dist, u: u, w: w, rate: st.VelECEF().Dot(sight), gain: d.gain * d.beamLoss(du, dw) * math.Pow(d.dist/dist, 4)}
	az, el := st.Aspect(d.truth.pos)
	look := signature.Look{Az: az, El: el, Frequency: s.cfg.Radar.Frequency, Bandwidth: mode.Bandwidth, Pol: mode.Pol}
	sa, ca := math.Sincos(az * geo.Deg)
	c.extent = (math.Abs(ca)*e.Length + math.Abs(sa)*e.Width) * math.Cos(el*geo.Deg)
	if st.Domain == wire.Air {
		c.height = st.Alt - world.Height(st.Lon, st.Lat)
	}
	model := s.models[st.Num]
	if moves(&st) {
		b := c
		b.members = []member{{state: st, num: st.Num, model: model, look: look, rcs: model.RCS(look), dist: dist}}
		found = append(found, b)
	}
	if rotates(e.Class.ID, &st) {
		c.members = []member{{state: st, num: st.Num, model: nil, look: look, dist: dist}}
		c.extent = 1
		if e.Class.ID == "helicopter" {
			// The hub and the roots of the blades: a fraction of a square metre at
			// up to some tens of metres a second to both sides.
			c.members[0].rcs = 0.4 * s.rnd.ExpFloat64()
			c.rate += 30 * (2*s.rnd.Float64() - 1)
		} else {
			// An antenna 5 m wide at 12 turns a minute: its edges move at 3 m/s. It
			// flashes when it faces the radar, for about a tenth of each turn.
			c.members[0].rcs = 0.3 * s.rnd.ExpFloat64()
			if s.rnd.Float64() < 0.1 {
				c.members[0].rcs = 60 * s.rnd.ExpFloat64()
			}
			c.rate += 3 * math.Cos(st.Heading+float64(d.Mid.UnixMilli()%5000)/5000*2*math.Pi) * math.Cos(el*geo.Deg)
		}
		found = append(found, c)
	}
	return found
}

// nearShore reports whether there is water, or else land, within about 500 m.
func nearShore(lon, lat float64, water bool) bool {
	const d = 0.0045 // degrees of latitude
	for _, o := range [5][2]float64{{0, 0}, {d, 0}, {-d, 0}, {0, d}, {0, -d}} {
		if world.IsWater(lon+o[0]*1.2, lat+o[1]) == water {
			return true
		}
	}
	return false
}

// merge joins contacts that the radar cannot tell apart: next to each other in
// range, with the same Doppler shift, within one receive beam.
func (s *System) merge(d *Dwell, mode *Mode, found []contact) []contact {
	rate := s.wavelength / (2 * mode.CPI)
	beam := 2 * d.uHalf / d.Beams
	for i := 0; i < len(found); i++ {
		for j := i + 1; j < len(found); j++ {
			a, b := &found[i], &found[j]
			if math.Abs(a.dist-b.dist) > (a.extent+b.extent)/2+mode.Cell/3 || math.Abs(a.rate-b.rate) > rate || math.Abs(a.u-b.u) > beam {
				continue
			}
			p, q := a.power(), b.power()
			if q > p {
				*a, *b = *b, *a
				p, q = q, p
			}
			// The angle that comes out lies between them, nearer to the stronger.
			a.u += (b.u - a.u) * q / (p + q)
			a.w += (b.w - a.w) * q / (p + q)
			if a.members[0].num != b.members[0].num { // not a rotor and its own helicopter
				a.extent += b.extent / 2
				a.members = append(a.members, b.members...)
			}
			found = append(found[:j], found[j+1:]...)
			j = i // the joined contact may now touch others
		}
	}
	return found
}

func (c *contact) power() float64 {
	sum := 0.0
	for _, m := range c.members {
		sum += m.rcs
	}
	return sum * c.gain
}

// competing is the clutter around a contact.
func (s *System) competing(d *Dwell, mode *Mode, gain float64) clutter {
	c := &s.cells[d.cellNum]
	// One Doppler bin of one coherent interval, by one cell of resolved range.
	area := lightSpeed / (2 * mode.Bandwidth * math.Cos(d.Grazing*geo.Deg)) *
		d.dist * s.wavelength / (2 * d.truth.speed * mode.CPI) / math.Sqrt(1-d.u*d.u)
	land := landClutter(d.Grazing, c.relief)
	sea := seaClutter(d.Grazing, d.seaState, s.cfg.Radar.Frequency/1e9, mode.Pol)
	o := clutter{noise: undB(s.cfg.Radar.Mismatch)}
	// The mean over a cell that holds both. Trees in the wind move at a few tenths
	// of a metre a second (Billingsley), the sea at about a tenth of the wind.
	o.cnr = area * (c.land*land + (1-c.land)*sea) * gain / float64(len(mode.PRFs))
	if d.Mode == maritime || c.land < 0.5 {
		o.spread = 0.15 + 0.1*d.wind
	} else {
		o.spread = 0.05 + 0.01*d.wind
	}
	return o
}

// decide lets noise and clutter work on a contact and adds it to the batch if it passes.
func (s *System) decide(d *Dwell, mode *Mode, c *contact) {
	r := &s.cfg.Radar
	// A target longer than the detection cell leaves part of its energy outside.
	whole := c.power() * min(1, mode.Cell/max(1, c.extent)) / float64(len(mode.PRFs))
	comp := s.competing(d, mode, c.gain)
	for _, prf := range mode.PRFs {
		kept, info := r.notch(c.rate, prf, d.truth.speed, comp)
		c.kept += kept / float64(len(mode.PRFs))
		c.energy += whole * kept
		c.angle += whole * kept * info
	}
	// What stands still and is bright leaks through where the channels differ, so
	// the detector asks for more than that leak could give.
	if c.kept < 10*undB(r.Mismatch) {
		return
	}
	power := received(s.rnd, s.looks[d.Mode], c.energy)
	if power < s.limits[d.Mode] {
		return
	}
	m := s.measure(d, mode, c, power)
	if v := math.Abs(m.rate); v < mode.MinSpeed || v > mode.MaxSpeed || m.cross > s.cfg.Errors.MaxCross {
		return
	}
	// Elevation tells aircraft from the ground, roughly.
	if above := c.height + s.rnd.NormFloat64()*c.slack; d.Mode == air {
		if above < 2*c.slack && math.Abs(m.rate) < s.cfg.Ground.MaxSpeed {
			return
		}
	} else if above > 2*c.slack {
		return
	}
	s.batch = append(s.batch, m)
}

// falseAlarms adds what noise and the sea make by themselves.
func (s *System) falseAlarms(d *Dwell, mode *Mode) {
	sg, cg := math.Sincos(d.Grazing * geo.Deg)
	swath := 2 * d.wHalf * d.dist * cg / sg // in range
	bins := 2 * mode.MaxSpeed / (s.wavelength / (2 * mode.CPI))
	cells := swath / mode.Cell * bins * d.Beams
	c := &s.cells[d.cellNum]
	add := func(note string, rate, power float64) {
		u, w := d.u+(2*s.rnd.Float64()-1)*d.uHalf, d.w+(2*s.rnd.Float64()-1)*d.wHalf
		p, ok := onSurface(&d.truth, u, w, c.alt)
		if !ok {
			return
		}
		if note == "sea_spike" && !world.IsWater(lonLat(p)) {
			return
		}
		x := contact{u: u, w: w, rate: rate, gain: d.gain * d.beamLoss(u-d.u, w-d.w), kept: 1}
		x.dist, _, _ = d.truth.look(p)
		x.energy = power - float64(s.looks[d.Mode])
		x.angle = x.energy
		m := s.measure(d, mode, &x, power)
		m.note = note
		if math.Abs(m.rate) >= mode.MinSpeed && math.Abs(m.rate) <= mode.MaxSpeed {
			s.batch = append(s.batch, m)
		}
	}
	for range poisson(s.rnd, cells*mode.PFA) {
		add("false_alarm", (2*s.rnd.Float64()-1)*mode.MaxSpeed, receivedNoise(s.rnd, s.looks[d.Mode], s.limits[d.Mode]))
	}
	// Breaking waves give short bright echoes that move with the crests. They
	// matter from about sea state 4 on.
	if d.Mode == maritime && d.seaState > 3.5 {
		for range poisson(s.rnd, 0.004*(1-c.land)*(d.seaState-3.5)*(d.seaState-3.5)) {
			add("sea_spike", s.rnd.NormFloat64()*(1+0.25*d.wind), s.limits[d.Mode]*(1+0.6*s.rnd.ExpFloat64()))
		}
	}
}

// emit hands over one detection, to be written when it is due.
func (s *System) emit(d *Dwell, m *measured, emit hifi.Emit) {
	s.made++
	l := &s.cfg.Latency
	delay := l.Median * math.Exp(l.Spread*s.rnd.NormFloat64())
	if s.rnd.Float64() < l.Late {
		delay += s.rnd.Float64() * (l.Max - delay)
	}
	delay = min(delay, l.Max) + s.modes[d.Mode].Dwell()/2
	m.header = feed.Header{ID: fmt.Sprintf("mti-%07d", s.made), Feed: feed.MTI, Collected: d.Mid,
		Available: d.Mid.Add(time.Duration(delay * float64(time.Second))).Truncate(time.Millisecond), Sensor: s.sats[d.Sat].Name}
	m.seed = s.rnd.Uint64()
	it := hifi.Item{Header: m.header, Ext: "json", Data: m.file, Note: m.note}
	for _, x := range m.members {
		it.Entities = append(it.Entities, s.env.World.Entities()[x.num].ID)
	}
	emit(it)
}

func lonLat(p geo.Vec3) (lon, lat float64) {
	lon, lat, _ = geo.FromECEF(p)
	return
}
