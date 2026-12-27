package sigint

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// Emitter is one transmitter on an entity. Its numbers are its own: typical of
// the kind, with small offsets that stay the same for the whole run, so that one
// set can be told from another of the same make.
type Emitter struct {
	ID     string // entity ID and kind: only for the truth
	Kind   string // name of a Type in Library
	Entity int    // index in World.Entities

	Frequency float64 // MHz
	// Drift is how far the frequency wanders to either side over DriftHours, as
	// a magnetron's does with its temperature. MHz.
	Drift, DriftHours float64
	Modes             []Mode
	Power             float64 // peak, dBm
	Pattern           Pattern
	Scan              string  // circular, sector, track or none
	Period            float64 // s, of one turn, or of one sweep there and back
	Sector            float64 // degrees either side of the nose, for sector scans
	Phase             float64 // where the scan is at time zero, 0 to 1

	// Bursts an hour and their mean length in seconds, for voice and messages.
	// Zero for what transmits all the time while it is on.
	Bursts, BurstLength float64
	// Silent emitters are fitted but never used: their owner does not want them heard.
	Silent bool
}

// Mode is one way of working, such as a range scale of a ship's radar.
type Mode struct {
	Name       string
	PRI        float64 // us between pulses, the mean if they vary; 0 without pulses
	PRIType    string  // constant, stagger, jitter or none
	Jitter     float64 // share of the PRI, one sigma
	PulseWidth float64 // us
	Bandwidth  float64 // MHz
	Shift      float64 // MHz off Frequency
}

// Pattern of the transmitting antenna.
type Pattern struct {
	Gain      float64 // dBi on the axis
	Az, El    float64 // -3 dB beam widths, degrees; 0 is the same in all directions
	Cosec     bool    // the beam reaches up as 1/sin², as for air surveillance
	Sidelobes float64 // mean level off the beam, dB below the axis
	Ripple    float64 // dB, one sigma, of sidelobes from one direction to the next
	Down      bool    // looks straight down
}

// Main is the gain in dBi towards an elevation when the beam points that way in
// azimuth. The beam is taken as Gaussian: 12 (angle/width)² dB down (Skolnik,
// Introduction to Radar Systems).
func (p *Pattern) Main(el float64) float64 {
	switch {
	case p.Az == 0:
		return p.Gain
	case p.Down:
		return p.Side()
	case p.Cosec && el > p.El/2:
		a, b := math.Sin(p.El/2*math.Pi/180), math.Sin(min(el, 45)*math.Pi/180)
		return max(p.Side(), p.Gain-3+20*math.Log10(a/b))
	}
	return max(p.Side(), p.Gain-12*(el/p.El)*(el/p.El))
}

// Side is the mean gain in dBi away from the beam.
func (p *Pattern) Side() float64 {
	if p.Az == 0 {
		return p.Gain
	}
	return p.Gain - p.Sidelobes
}

// ERP towards the elevation of a receiver in dBm, in the beam and beside it.
func (e *Emitter) ERP(el float64) (main, side float64) {
	return e.Power + e.Pattern.Main(el), e.Power + e.Pattern.Side()
}

func dBm(watts float64) float64 { return 10*math.Log10(watts) + 30 }

// Pulsed is a mode with pulses of one kind; the bandwidth is that of a plain
// pulse unless it is given.
func pulsed(name string, prf, pw, bw float64, kind string) Mode {
	if bw == 0 {
		bw = 1.2 / pw
	}
	m := Mode{Name: name, PRI: 1e6 / prf, PRIType: kind, PulseWidth: pw, Bandwidth: bw}
	switch kind {
	case "jitter":
		m.Jitter = 0.015
	case "stagger":
		m.Jitter = 0.08
	}
	return m
}

func steady(bw float64) []Mode { return []Mode{{Name: "on", PRIType: "none", Bandwidth: bw}} }

// EmittersOf gives what an entity carries. It is the same at every call.
func EmittersOf(env hifi.Env, ent *world.Entity) []Emitter {
	r := env.Rand("sigint/emitters/" + ent.ID)
	c := ent.Class.ID
	var out []Emitter
	add := func(chance float64, make func(*rand.Rand, string) Emitter, kind string) {
		// Draw always, so that one emitter's chance does not change the next.
		if e := make(r, c); r.Float64() < chance {
			e.Kind, e.Entity, e.ID = kind, ent.Num, ent.ID+"/"+kind
			out = append(out, e)
		}
	}
	mil := ent.Persona == world.Military
	official := mil || ent.Persona == world.Government
	switch c {
	case "box_truck":
		add(0.12, landMobile, LandMobile)
		add(0.10, assetTerminal, AssetTerminal)
	case "tractor_trailer":
		add(0.15, landMobile, LandMobile)
		add(0.25, assetTerminal, AssetTerminal)
	case "bus":
		add(0.35, landMobile, LandMobile)
	case "tracked_vehicle":
		add(0.8, tacticalRadio, TacticalRadio)
	case "radar_vehicle":
		add(1, airSurveillance, AirSurveillance)
		add(0.8, tacticalRadio, TacticalRadio)
	case "amphibious_vehicle":
		add(0.6, tacticalRadio, TacticalRadio)
		add(0.4, smallBoatRadar, SmallBoatRadar)
	case "container_ship", "bulk_carrier", "tanker", "ferry":
		vsat := map[string]float64{"container_ship": 0.8, "bulk_carrier": 0.35, "tanker": 0.6, "ferry": 0.7}
		add(1, marineX, MarineX)
		add(0.9, marineS, MarineS)
		add(1, marineVoice, MarineVoice)
		add(0.95, lSatcom, LSatcom)
		add(vsat[c], kuSatcom, KuSatcom)
	case "fishing_boat":
		add(0.85, smallBoatRadar, SmallBoatRadar)
		add(0.9, marineVoice, MarineVoice)
		add(0.4, assetTerminal, AssetTerminal)
	case "fast_boat":
		add(0.45, smallBoatRadar, SmallBoatRadar)
		add(0.5, marineVoice, MarineVoice)
	case "patrol_boat":
		add(1, marineX, MarineX)
		add(0.6, navalC, NavalSurveillance)
		add(1, marineVoice, MarineVoice)
		add(0.7, lSatcom, LSatcom)
	case "frigate":
		add(1, marineX, MarineX)
		add(1, navalS, NavalSurveillance)
		add(1, trackingRadar, TrackingRadar)
		add(1, marineVoice, MarineVoice)
		add(1, kuSatcom, KuSatcom)
	case "airliner", "widebody", "turboprop", "business_jet", "transport":
		sat := map[string][2]float64{"airliner": {0.4, 0.4}, "widebody": {0.95, 0.7}, "turboprop": {0.1, 0}, "business_jet": {0.6, 0.3}, "transport": {0.6, 0}}[c]
		add(1, weatherRadar, WeatherRadar)
		add(1, altimeter, Altimeter)
		add(1, transponder, Transponder)
		add(1, airVoice, AirVoice)
		add(sat[0], lSatcom, LSatcom)
		add(sat[1], kuSatcom, KuSatcom)
	case "light_aircraft":
		add(0.92, transponder, Transponder)
		add(1, airVoice, AirVoice)
	case "helicopter", "seaplane":
		add(0.95, transponder, Transponder)
		add(1, airVoice, AirVoice)
		add(0.5, weatherRadar, WeatherRadar)
		add(0.8, altimeter, Altimeter)
	case "fighter":
		add(1, pulseDoppler, PulseDoppler)
		add(1, transponder, Transponder)
		add(1, airVoice, AirVoice)
		add(1, altimeter, Altimeter)
	case "drone":
		add(1, droneLink, Datalink)
		add(0.7, kuDroneLink, Datalink)
		add(0.6, transponder, Transponder)
	case "car", "pickup":
		if official {
			add(0.7, landMobile, LandMobile)
		}
	}
	// Nearly half of the covert ones use nothing at all.
	if silent := r.Float64() < 0.45; ent.Persona == world.Covert && silent {
		for i := range out {
			out[i].Silent = true
		}
	}
	for i := range out {
		if n := i; n > 0 && out[n].Kind == out[n-1].Kind {
			out[n].ID += "-2"
		}
	}
	return out
}

func between(r *rand.Rand, lo, hi float64) float64 { return lo + r.Float64()*(hi-lo) }

func pick[T any](r *rand.Rand, v ...T) T { return v[r.IntN(len(v))] }

// own gives an emitter its fingerprint: an exact pulse interval in each mode, as
// its clock and settings make it, and a small frequency change from mode to mode,
// as magnetrons have.
func own(r *rand.Rand, e Emitter, shift float64) Emitter {
	clock := 1 + r.NormFloat64()*0.008
	e.Drift, e.DriftHours = shift*0.4*math.Abs(r.NormFloat64()), between(r, 8, 30)
	for i := range e.Modes {
		m := &e.Modes[i]
		m.PRI *= clock * (1 + r.NormFloat64()*3e-4)
		m.PulseWidth *= 1 + r.NormFloat64()*0.04
		m.Shift = r.NormFloat64() * shift
	}
	e.Phase = r.Float64()
	return e
}

// Navigation radars: 9410 +-30 MHz and 3050 +-30 MHz, 12 to 30 kW, pulses of
// 0.07, 0.3 and 1 us at about 3000, 1500 and 750 Hz, 24 to 28 turns a minute,
// slotted waveguides of 6 to 8 feet: beam 1.0 to 1.3 by 22 to 25 degrees (public
// data sheets of merchant ships' radars; ITU-R M.1313).
func marineModes(r *rand.Rand) []Mode {
	kind := pick(r, "constant", "constant", "jitter")
	k := pick(r, 1, 1, 0.8, 1.13) // makes differ in the rates they use
	return []Mode{
		pulsed("short range", 3000*k, 0.07, 0, kind),
		pulsed("medium range", 1500*k, 0.3, 0, kind),
		pulsed("long range", 750*k, 1.0, 0, kind),
	}
}

func marineX(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: pick(r, 9375., 9410, 9410, 9445) + r.NormFloat64()*8, Modes: marineModes(r),
		Power: dBm(pick(r, 12e3, 25e3, 25e3)), Pattern: Pattern{Gain: 30, Az: 1.1, El: 22, Sidelobes: 36, Ripple: 5},
		Scan: "circular", Period: 60 / (pick(r, 24., 26, 28, 42) * (1 + r.NormFloat64()*0.01))}, 0.6)
}

func marineS(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: 3050 + r.NormFloat64()*9, Modes: marineModes(r),
		Power: dBm(30e3), Pattern: Pattern{Gain: 27, Az: 1.9, El: 25, Sidelobes: 33, Ripple: 5},
		Scan: "circular", Period: 60 / (pick(r, 22., 24, 26) * (1 + r.NormFloat64()*0.01))}, 0.3)
}

// Boats carry 2 to 6 kW and short antennas, with wide beams and high sidelobes.
func smallBoatRadar(r *rand.Rand, _ string) Emitter {
	k := pick(r, 1, 0.9, 1.2)
	return own(r, Emitter{Frequency: 9410 + r.NormFloat64()*14, Modes: []Mode{
		pulsed("short range", 2100*k, 0.08, 0, "constant"),
		pulsed("medium range", 1200*k, 0.3, 0, "constant"),
		pulsed("long range", 600*k, 0.8, 0, "constant")},
		Power: dBm(pick(r, 2e3, 4e3, 6e3)), Pattern: Pattern{Gain: 25, Az: 3.5, El: 25, Sidelobes: 27, Ripple: 5},
		Scan: "circular", Period: 60 / (pick(r, 24., 24, 36, 48) * (1 + r.NormFloat64()*0.02))}, 1)
}

// Airborne weather radars (ARINC 708A): 9.33 to 9.45 GHz, some with magnetrons of
// 10 kW, newer ones with 150 W and longer pulses; pencil beam of 3 to 4 degrees
// that sweeps +-90 degrees in 4 s.
func weatherRadar(r *rand.Rand, c string) Emitter {
	e := Emitter{Frequency: pick(r, 9333., 9345, 9375) + r.NormFloat64()*3, Scan: "sector", Sector: pick(r, 60., 90, 90), Period: 8 * (1 + r.NormFloat64()*0.01)}
	gain := 34.0
	if c == "helicopter" || c == "business_jet" || c == "turboprop" || c == "seaplane" {
		gain = 29
	}
	e.Pattern = Pattern{Gain: gain, Az: math.Sqrt(27000 / math.Pow(10, gain/10)), Sidelobes: 34, Ripple: 5}
	e.Pattern.El = e.Pattern.Az
	if r.Float64() < 0.5 {
		e.Power = dBm(10e3)
		e.Modes = []Mode{pulsed("weather", 400, 3.5, 0, "constant"), pulsed("turbulence", 1500, 1.5, 0, "constant")}
	} else {
		e.Power = dBm(150)
		e.Modes = []Mode{pulsed("weather", 380, 18, 0.3, "stagger"), pulsed("turbulence", 1450, 6, 0.4, "constant")}
	}
	return own(r, e, 0.05)
}

// Radar altimeters sweep 4.2 to 4.4 GHz with 0.1 to 1 W straight down (ITU-R
// M.2059). Little of it goes up: hearing one from space should all but never work.
func altimeter(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: 4300 + r.NormFloat64()*4, Modes: steady(130), Power: dBm(between(r, 0.1, 1)),
		Pattern: Pattern{Gain: 10, Az: 50, El: 50, Sidelobes: 25, Ripple: 4, Down: true}, Scan: "none"}, 0)
}

// Transponders answer and squitter on 1090 +-1 MHz with 125 to 500 W, a few dozen
// messages a second near busy ground radars, at random moments (ICAO Annex 10 IV).
// PRI here is the mean time between messages.
func transponder(r *rand.Rand, c string) Emitter {
	w := between(r, 200, 500)
	if c == "light_aircraft" || c == "drone" {
		w = between(r, 70, 200)
	}
	m := pulsed("mode S", between(r, 12, 40), 0.5, 2.6, "jitter")
	m.Jitter = 0.5
	return own(r, Emitter{Frequency: 1090 + r.NormFloat64()*0.3, Modes: []Mode{m}, Power: dBm(w), Pattern: Pattern{Gain: 0}, Scan: "none"}, 0)
}

// Naval surveillance radars: generic three-dimensional S-band set of a frigate and
// a C-band set of a patrol boat, with stagger.
func navalS(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 2900, 3300), Modes: []Mode{
		pulsed("volume search", between(r, 480, 620), 25, 2, "stagger"),
		pulsed("surface search", between(r, 1000, 1500), 6, 4, "stagger")},
		Power: dBm(100e3), Pattern: Pattern{Gain: 34, Az: 2, El: 8, Cosec: true, Sidelobes: 42, Ripple: 5},
		Scan: "circular", Period: pick(r, 4., 5, 6) * (1 + r.NormFloat64()*0.01)}, 0.02)
}

func navalC(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 5450, 5850), Modes: []Mode{
		pulsed("surface search", between(r, 1500, 2600), 1.2, 0, "stagger"),
		pulsed("air search", between(r, 800, 1200), 8, 3, "stagger")},
		Power: dBm(30e3), Pattern: Pattern{Gain: 31, Az: 1.6, El: 14, Cosec: true, Sidelobes: 38, Ripple: 5},
		Scan: "circular", Period: pick(r, 2., 3, 4) * (1 + r.NormFloat64()*0.01)}, 0.02)
}

// trackingRadar holds its narrow beam on one target for a short while.
func trackingRadar(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 8700, 9900), Modes: []Mode{pulsed("track", between(r, 4000, 9000), 0.6, 0, "jitter")},
		Power: dBm(40e3), Pattern: Pattern{Gain: 38, Az: 1.8, El: 1.8, Sidelobes: 42, Ripple: 5}, Scan: "track"}, 0.02)
}

// Fighter radars: medium and high pulse rates (Stimson, Introduction to Airborne Radar).
func pulseDoppler(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 8700, 10300), Modes: []Mode{
		pulsed("medium PRF", between(r, 9e3, 18e3), between(r, 2, 6), 2, "stagger"),
		pulsed("high PRF", between(r, 110e3, 220e3), between(r, 0.8, 1.8), 1, "constant")},
		Power: dBm(8e3), Pattern: Pattern{Gain: 34, Az: 3.3, El: 3.3, Sidelobes: 40, Ripple: 5},
		Scan: "sector", Sector: pick(r, 30., 60), Period: between(r, 3, 6)}, 0.02)
}

// airSurveillance is a generic mobile S-band search radar on a truck.
func airSurveillance(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 2720, 3080), Modes: []Mode{
		pulsed("long range", between(r, 250, 380), between(r, 40, 90), 1.5, "stagger"),
		pulsed("medium range", between(r, 650, 1000), between(r, 12, 30), 2, "stagger")},
		Power: dBm(80e3), Pattern: Pattern{Gain: 35, Az: 1.6, El: 5, Cosec: true, Sidelobes: 42, Ripple: 5},
		Scan: "circular", Period: pick(r, 5., 6, 10, 12) * (1 + r.NormFloat64()*0.01)}, 0.02)
}

func voice(r *rand.Rand, mhz, bw, watts, gain, perHour, seconds float64) Emitter {
	return own(r, Emitter{Frequency: mhz * (1 + r.NormFloat64()*2e-6), Modes: steady(bw), Power: dBm(watts), Pattern: Pattern{Gain: gain},
		Scan: "none", Bursts: perHour, BurstLength: seconds}, 0)
}

func marineVoice(r *rand.Rand, _ string) Emitter { // FM, 25 kHz channels from 156 MHz (ITU-R M.1084)
	return voice(r, 156.025+0.025*float64(r.IntN(56)), 0.016, 25, 2, between(r, 4, 20), 5)
}

func airVoice(r *rand.Rand, _ string) Emitter { // AM, 25 kHz channels, 118 to 137 MHz (ICAO Annex 10 III)
	return voice(r, 118+0.025*float64(r.IntN(756)), 0.008, between(r, 8, 25), 0, between(r, 10, 40), 3.5)
}

func landMobile(r *rand.Rand, _ string) Emitter {
	return voice(r, pick(r, between(r, 150, 155.9), between(r, 440, 470)), 0.012, between(r, 5, 25), 0, between(r, 2, 15), 4)
}

func tacticalRadio(r *rand.Rand, _ string) Emitter {
	return voice(r, 30+0.025*float64(r.IntN(2320)), 0.025, between(r, 5, 50), -2, between(r, 4, 25), 4)
}

func assetTerminal(r *rand.Rand, _ string) Emitter { // short messages from a tracking unit
	return voice(r, between(r, 1626.5, 1660.5), 0.004, between(r, 2, 10), 0, between(r, 4, 12), 1.5)
}

// Terminals point at a satellite 36,000 km up; low satellites hear their sidelobes.
func lSatcom(r *rand.Rand, _ string) Emitter { // 10 to 20 dBW (public terminal data sheets)
	return own(r, Emitter{Frequency: between(r, 1626.5, 1660.5), Modes: steady(0.2), Power: dBm(between(r, 5, 15)),
		Pattern: Pattern{Gain: 11, Az: 40, El: 40, Sidelobes: 17, Ripple: 4}, Scan: "none", Bursts: 60, BurstLength: 12}, 0)
}

func kuSatcom(r *rand.Rand, _ string) Emitter { // sidelobes near 29-25 log(angle), so about -8 dBi far out (ITU-R S.580)
	return own(r, Emitter{Frequency: between(r, 14000, 14500), Modes: steady(between(r, 0.5, 4)), Power: dBm(between(r, 6, 25)),
		Pattern: Pattern{Gain: 40, Az: 1.5, El: 1.5, Sidelobes: 46, Ripple: 5}, Scan: "none"}, 0)
}

// droneLink is a narrow control and telemetry link in line of sight, 5030 to
// 5091 MHz, 10 W (RTCA DO-362).
func droneLink(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 5030, 5091), Modes: steady(between(r, 0.03, 0.09)), Power: dBm(10), Pattern: Pattern{Gain: 3}, Scan: "none"}, 0)
}

func kuDroneLink(r *rand.Rand, _ string) Emitter {
	return own(r, Emitter{Frequency: between(r, 14400, 15300), Modes: steady(between(r, 3, 9)), Power: dBm(20),
		Pattern: Pattern{Gain: 37, Az: 2.2, El: 2.2, Sidelobes: 42, Ripple: 5}, Scan: "none"}, 0)
}
