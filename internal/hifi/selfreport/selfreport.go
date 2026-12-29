// Package selfreport simulates positions that entities report themselves: AIS of
// ships, ADS-B of aircraft and the trackers of vehicle fleets.
//
// Transmitters send far more messages than anyone delivers. Each message is
// tried against the receivers in reach (coastal and airfield stations, and
// satellites that store and forward); the first one heard after the last
// delivery's pause becomes a file. Files wait for a downlink and for the
// provider's next batch.
package selfreport

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Config holds the pauses between two delivered reports of one entity through
// one channel (ground stations and satellites are two channels), and the network.
type Config struct {
	ShipEvery         time.Duration `yaml:"ship_every"`
	ShipStillEvery    time.Duration `yaml:"ship_still_every"`
	AircraftEvery     time.Duration `yaml:"aircraft_every"`
	VehicleEvery      time.Duration `yaml:"vehicle_every"`
	VehicleStillEvery time.Duration `yaml:"vehicle_still_every"`
	// StationBatch and SatelliteBatch are how often the providers hand over.
	StationBatch   time.Duration `yaml:"station_batch"`
	SatelliteBatch time.Duration `yaml:"satellite_batch"`
	Receivers      space.Shell   `yaml:"receivers"`
}

func Defaults() Config {
	return Config{ShipEvery: 10 * time.Minute, ShipStillEvery: 40 * time.Minute, AircraftEvery: 5 * time.Minute,
		VehicleEvery: 8 * time.Minute, VehicleStillEvery: time.Hour,
		StationBatch: 10 * time.Minute, SatelliteBatch: 15 * time.Minute,
		Receivers: space.Shell{Prefix: "RELAY", Total: 6, Planes: 3, Phasing: 1, Inclination: 97.6, AltitudeKm: 590, HalfFOV: 62, RAAN: 40}}
}

const knot = 1852.0 / 3600

type System struct {
	env      hifi.Env
	cfg      Config
	rng      *rand.Rand
	rs       []*reporter
	policies []Policy // by entity number
	stations []*station
	sats     []*receiver
	zones    []zone
	air      atmosphere
	count    int
}

// zone is a circle at sea in which those who hide switch off.
type zone struct {
	pos    geo.Vec3
	radius float64
}

func New(env hifi.Env, cfg Config) (*System, error) {
	for _, d := range []time.Duration{cfg.ShipEvery, cfg.ShipStillEvery, cfg.AircraftEvery, cfg.VehicleEvery, cfg.VehicleStillEvery, cfg.StationBatch, cfg.SatelliteBatch} {
		if d < time.Second {
			return nil, fmt.Errorf("self reports: %s is too short an interval", d)
		}
	}
	s := &System{env: env, cfg: cfg, rng: env.Rand("selfreport")}
	s.air = newAtmosphere(env.Rand("selfreport/air"))
	r := env.Rand("selfreport/network")
	for _, site := range env.World.Sites() {
		s.stations = append(s.stations, newStation(site, env, r)...)
	}
	sats, err := cfg.Receivers.Make(env.Start, 63001)
	if err != nil {
		return nil, err
	}
	for _, sat := range sats {
		s.sats = append(s.sats, &receiver{sat: sat, contact: -1})
	}
	for tries := 0; len(s.zones) < 6 && tries < 10000; tries++ {
		lon, lat := world.West+r.Float64()*(world.East-world.West), world.South+r.Float64()*(world.North-world.South)
		if world.IsWater(lon, lat) {
			s.zones = append(s.zones, zone{geo.ToECEF(lon, lat, 0), (40 + 50*r.Float64()) * 1000})
		}
	}
	es := env.World.Entities()
	s.policies = make([]Policy, len(es))
	for i := range es {
		p := PolicyOf(env.Seed, &es[i])
		s.policies[i] = p
		if p.Share != Never {
			s.rs = append(s.rs, newReporter(&es[i], p, rand.New(rand.NewPCG(env.Seed^0x5e1f, uint64(i)))))
		}
	}
	return s, nil
}

func (s *System) Name() string { return "selfreport" }

func (s *System) Satellites() []*space.Satellite {
	out := make([]*space.Satellite, len(s.sats))
	for i, r := range s.sats {
		out[i] = r.sat
	}
	return out
}

// Policies tells how each entity, by number, reports: for inspecting the truth.
func (s *System) Policies() []Policy { return s.policies }

func (s *System) Step(ctx context.Context, emit hifi.Emit) error {
	now := s.env.World.Now()
	sec := now.Sub(s.env.Start).Seconds()
	inView := s.look(now, sec)
	states := s.env.World.States()
	for _, r := range s.rs {
		if sec < r.due[ground] && (sec < r.due[orbit] || !inView) {
			r.next = 0
			continue
		}
		st := &states[r.e.Num]
		if st.Phase == "away" || !r.active(st, sec, s.zones) {
			r.next = 0
			continue
		}
		if r.Policy.System == FLEET {
			s.fleet(r, st, sec, emit)
			continue
		}
		every := r.interval(st, sec)
		if r.next < sec {
			r.next = sec + s.rng.Float64()*every // it sent meanwhile, unseen by us
		}
		for r.next < sec+1 {
			t := r.next
			r.next += every * (0.95 + 0.1*s.rng.Float64())
			s.transmit(r, st, t, sec, emit)
		}
	}
	return ctx.Err()
}

// transmit tries one message against both channels.
func (s *System) transmit(r *reporter, st *world.State, t, sec float64, emit hifi.Emit) {
	if sec >= r.due[ground] {
		for _, g := range s.stations {
			if g.system == r.Policy.System && s.rng.Float64() < g.hears(r, st) {
				s.deliver(r, st, t, sec, ground, g.name, g.available(t, s), emit)
				break
			}
		}
	}
	if sec >= r.due[orbit] {
		for _, c := range s.sats {
			if c.near && s.rng.Float64() < c.hears(r, st) {
				s.deliver(r, st, t, sec, orbit, c.sat.Name, c.available(t, s), emit)
				break
			}
		}
	}
}

// fleet is a tracker that fixes its place on its own clock and sends it by
// mobile phone network; out of coverage it stores and sends later.
func (s *System) fleet(r *reporter, st *world.State, sec float64, emit hifi.Emit) {
	for sec >= r.cellUntil {
		r.offline = !r.offline && s.rng.Float64() < 0.35
		mean := 5 * 3600.0
		if r.offline {
			mean = 1800
		}
		r.cellUntil = max(r.cellUntil, sec) + s.rng.ExpFloat64()*mean
	}
	sent := sec
	if r.offline {
		sent = r.cellUntil
	}
	at := s.batch("fleet"+r.operator, sent, s.cfg.StationBatch.Seconds(), 90)
	s.deliver(r, st, sec+s.rng.Float64(), sec, ground, "FLEET-"+r.operator, at, emit)
}

// deliver makes the file. t is when it was measured and at when it is available,
// both in seconds from the start.
func (s *System) deliver(r *reporter, st *world.State, t, sec float64, channel int, sensor string, at float64, emit hifi.Emit) {
	pause := s.pause(r, st)
	r.due[channel] = t + pause*(0.7+0.6*s.rng.Float64())
	now := st.After(t - sec)
	rep, note := s.encode(r, &now, t)
	s.count++
	abs := func(x float64) time.Time { return s.env.Start.Add(time.Duration(x * float64(time.Second))) }
	rep.Header = feed.Header{ID: fmt.Sprintf("rep-%07d", s.count), Feed: feed.SelfReports,
		Collected: abs(t).Truncate(time.Millisecond), Available: abs(at).Truncate(time.Millisecond), Sensor: sensor}
	emit(hifi.Item{Header: rep.Header, Ext: "json", Data: func() ([]byte, error) { return json.Marshal(rep) }, Entities: []string{r.e.ID}, Note: note})
}

func (s *System) pause(r *reporter, st *world.State) float64 {
	still := st.Speed() < 1 && st.Phase != "stopped" // at a crossing
	switch {
	case r.Policy.System == FLEET && still:
		return s.cfg.VehicleStillEvery.Seconds()
	case r.Policy.System == FLEET:
		return s.cfg.VehicleEvery.Seconds()
	case r.Policy.System == ADSB:
		return s.cfg.AircraftEvery.Seconds()
	case still:
		return s.cfg.ShipStillEvery.Seconds()
	}
	return s.cfg.ShipEvery.Seconds()
}

// channels of delivery
const (
	ground = iota
	orbit
)

// reporter is one entity with a transmitter.
type reporter struct {
	Policy
	e        *world.Entity
	operator string

	due  [2]float64 // when the next report is wanted, by channel
	next float64    // when it sends next; before now if not followed

	// Those who report only sometimes switch on and off.
	off   bool
	until float64
	// The mobile network of a fleet tracker.
	offline   bool
	cellUntil float64

	sigma  float64 // GNSS error on each axis, m
	gnss   [3]float64
	gnssAt float64

	// AIS
	antenna     [2]float64 // metres ahead and to the right of the middle
	stated      [2]float64 // the same from the dimensions entered at installation
	length      float64    // as entered
	beam        float64
	hasHeading  bool
	headingBias float64
	noStatic    bool // the message with the name was not received yet
	status      string
	truly       string // status it should show
	fixAt       float64
	lastHeading float64
	lastAt      float64
	kind        string

	geometric bool // the aircraft also sends its height by GNSS
	odd       bool // which of the two CPR grids comes next
}

func newReporter(e *world.Entity, p Policy, r *rand.Rand) *reporter {
	o := &reporter{Policy: p, e: e, gnssAt: -1e9, fixAt: -1, sigma: 2 + 2*r.Float64(), kind: statedType(e, p, r)}
	o.operator = fmt.Sprintf("%c", 'A'+rune(r.IntN(6)))
	o.due = [2]float64{r.Float64() * 600, r.Float64() * 600}
	o.off = r.Float64() < 0.35
	o.geometric = r.Float64() < 0.88
	for i := range o.gnss {
		o.gnss[i] = r.NormFloat64()
	}
	if p.System == FLEET {
		o.sigma *= 1.4 // streets and roofs
		o.due[orbit] = math.Inf(1)
	}
	// Bridges of cargo ships stand aft, those of ferries and warships forward.
	ahead := map[string]float64{"container_ship": -0.22, "bulk_carrier": -0.38, "tanker": -0.38, "ferry": 0.32, "frigate": 0.12, "fishing_boat": 0.15}[e.Class.ID]
	o.antenna = [2]float64{(ahead + 0.05*r.NormFloat64()) * e.Length, 0.1 * r.NormFloat64() * e.Width}
	// The entered distances to bow, stern, port and starboard are whole metres.
	bow, stern := math.Round(e.Length/2-o.antenna[0]), math.Round(e.Length/2+o.antenna[0])
	port, star := math.Round(e.Width/2+o.antenna[1]), math.Round(e.Width/2-o.antenna[1])
	o.length, o.beam = bow+stern, port+star
	o.stated = [2]float64{(stern - bow) / 2, (port - star) / 2}
	o.hasHeading = !p.ClassB && r.Float64() < 0.95 // class B units rarely have a compass
	o.headingBias = 0.7 * r.NormFloat64()
	o.noStatic = p.ClassB && r.Float64() < 0.06
	return o
}

// active says whether the transmitter is on.
func (r *reporter) active(st *world.State, sec float64, zones []zone) bool {
	if r.Policy.System == ADSB && st.Domain != wire.Air {
		// Transponders go on when an aircraft leaves its stand.
		switch st.Phase {
		case "pushback", "taxi", "takeoff", "landing":
		default:
			if st.Speed() < 1 {
				return false
			}
		}
	}
	if r.Share == Always {
		return true
	}
	for sec >= r.until {
		// On for some hours, off for some hours, with a long tail.
		r.off = !r.off
		mean, mix := 5*3600.0, r.mix()
		if r.off {
			mean = 3 * 3600
		}
		r.until = max(r.until, 0) + mean*math.Exp(0.7*mix)
	}
	if r.off {
		return false
	}
	if r.HidesFishing && st.Phase == "fishing" {
		return false
	}
	if r.HidesInZones {
		for _, z := range zones {
			if st.Pos.Sub(z.pos).Norm() < z.radius {
				return false
			}
		}
	}
	return true
}

// mix is a normal number that depends only on the entity and the switching
// moment, so that gaps are the same whatever else happens.
func (r *reporter) mix() float64 {
	return rand.New(rand.NewPCG(uint64(r.e.Num), math.Float64bits(r.until))).NormFloat64()
}

// interval between two position messages in seconds. AIS: ITU-R M.1371-5, annex
// 1, tables 1 and 2. ADS-B: RTCA DO-260B, two a second in the air.
func (r *reporter) interval(st *world.State, sec float64) float64 {
	if r.Policy.System == ADSB {
		return 0.5
	}
	v := st.Speed() / knot
	if r.ClassB {
		if v <= 2 {
			return 180
		}
		return 30
	}
	r.watch(st, sec)
	turning := false
	if dt := sec - r.lastAt; dt > 0 && dt < 60 {
		d := math.Remainder(st.Heading-r.lastHeading, 2*math.Pi) / geo.Deg
		turning = math.Abs(d)/dt > 0.15
	}
	r.lastHeading, r.lastAt = st.Heading, sec
	switch still := r.status == "at anchor" || r.status == "moored"; {
	case still && v <= 3:
		return 180
	case still:
		return 10
	case v <= 14 && turning:
		return 10.0 / 3
	case v <= 14:
		return 10
	case v <= 23 && !turning:
		return 6
	}
	return 2
}

// watch lets the crew set the navigational status. They do so by hand: mostly
// some minutes late, sometimes hours.
func (r *reporter) watch(st *world.State, sec float64) {
	truly := navStatus(st)
	if r.status == "" {
		r.status, r.truly = truly, truly
	}
	if truly != r.truly {
		r.truly = truly
		n := rand.New(rand.NewPCG(uint64(r.e.Num)+77, uint64(sec)))
		late := 300.0
		if n.Float64() < 0.12 {
			late = 8 * 3600
		}
		r.fixAt = sec + n.ExpFloat64()*late
	}
	if sec >= r.fixAt {
		r.status = r.truly
	}
}

func navStatus(st *world.State) string {
	switch p := st.Phase; {
	case strings.HasPrefix(p, "anchor"):
		return "at anchor"
	case p == "fishing":
		return "engaged in fishing"
	case st.Speed() < 0.3 && p != "drifting":
		return "moored"
	}
	return "under way using engine"
}
