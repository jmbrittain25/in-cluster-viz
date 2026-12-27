package sigint

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// regime is what decides whether something transmits: coarser than the phase, so
// that a climb that becomes a cruise switches nothing.
type regime uint8

const (
	unknown regime = iota
	away           // out of the region
	still          // aircraft parked, ship at berth, vehicle in its yard
	halted         // vehicle at a place of work
	anchored
	moving // on the ground
	sea
	flying
)

func regimeOf(s *world.State, kind wire.Kind) regime {
	switch s.Phase {
	case "away":
		return away
	case "parked", "berthed", "moored", "ramp":
		return still
	case "halted":
		return halted
	case "setup": // a radar truck that puts up or takes down its mast
		return moving
	case "anchored":
		return anchored
	}
	switch {
	case s.Domain == wire.Air:
		return flying
	case s.Domain == wire.Maritime:
		return sea
	case s.Speed() < 0.3:
		return still
	}
	return moving
}

// use says how an emitter is used in a regime: the share of time it is on, and
// how long one use lasts on average, in seconds. The rest follows from these.
func use(kind string, p world.Persona, g regime) (duty, on float64) {
	hour := 3600.0
	if g == away {
		return 0, 0
	}
	switch kind {
	case MarineX, MarineS, SmallBoatRadar:
		switch g {
		case still: // alongside it is off but for tests and minutes before leaving
			duty, on = 0.03, 600
		case anchored:
			duty, on = 0.6, hour
		case sea:
			duty, on = 0.97, 8*hour
			if kind == MarineS {
				duty, on = 0.8, 6*hour
			}
		}
		if p == world.Military {
			duty *= 0.65
		}
	case NavalSurveillance:
		if g == sea {
			duty, on = 0.35, 0.7*hour
		} else {
			duty, on = 0.01, 300
		}
	case TrackingRadar:
		if g == sea {
			duty, on = 0.015, 90
		}
	case AirSurveillance:
		if g == halted {
			duty, on = 0.45, 0.6*hour
		}
	case WeatherRadar:
		if g == flying {
			duty, on = 0.93, 4*hour
		}
	case PulseDoppler:
		if g == flying {
			duty, on = 0.25, 180
		}
	case Altimeter, Datalink:
		if g == flying {
			duty, on = 0.99, 10*hour
		}
	case Transponder:
		switch g {
		case flying:
			duty, on = 0.99, 10*hour
		case moving:
			duty, on = 0.9, hour
		}
		if p == world.Military {
			duty *= 0.4
		}
	case AirVoice:
		switch g {
		case flying, moving:
			duty, on = 1, 10*hour
		}
	case MarineVoice:
		duty, on = 1, 10*hour
		if g == still {
			duty, on = 0.2, hour
		}
	case LSatcom, KuSatcom:
		duty, on = 0.95, 10*hour
		if g == still && p != world.Civil {
			duty = 0.3
		}
	default: // radios of vehicles, tracking terminals
		duty, on = 0.9, 8*hour
	}
	switch p {
	case world.Covert: // a few minutes' look, when it must be
		duty, on = duty*0.1, min(on, 400)
	case world.Military:
		if kind == MarineVoice || kind == AirVoice || kind == LSatcom || kind == KuSatcom || kind == TacticalRadio {
			duty *= 0.4
		}
	}
	return min(duty, 0.995), on
}

// unit is an emitter at work.
type unit struct {
	Emitter
	persona world.Persona
	kind    wire.Kind
	rng     *rand.Rand
	regime  regime
	on      bool
	mode    int
	next    int64 // Unix second at which it may change by itself
	turn    int64 // and at which it may go to another mode
}

// step switches the emitter on and off. It draws only from its own source and at
// moments that the world decides, so nothing else changes what it does.
func (u *unit) step(now int64, s *world.State) {
	g := regimeOf(s, u.kind)
	if g == u.regime && now < u.next {
		if u.on && len(u.Modes) > 1 && now >= u.turn {
			u.chooseMode(now, s)
		}
		return
	}
	duty, mean := use(u.Kind, u.persona, g)
	off := mean
	if duty > 0 {
		off = mean * (1 - duty) / duty
	}
	r := u.rng
	switch {
	case u.Silent || duty == 0:
		u.on, u.next = false, math.MaxInt64
		u.regime = g
		return
	case g != u.regime:
		first := u.regime == unknown
		u.regime = g
		u.on = r.Float64() < duty
		if u.Kind == AirSurveillance && !first {
			// It takes some minutes to check everything before it radiates.
			u.on, u.next = false, now+int64(between(r, 120, 600))
			return
		}
	default:
		u.on = !u.on
	}
	last := off
	if u.on {
		last = mean
		u.chooseMode(now, s)
	}
	u.next = now + 1 + int64(last*between(r, 0.4, 1.6))
}

// chooseMode: ships near land use short range scales, at sea mostly long ones.
func (u *unit) chooseMode(now int64, s *world.State) {
	x := u.rng.Float64()
	switch {
	case len(u.Modes) < 3:
		u.mode = int(x * float64(len(u.Modes)))
	case u.regime != sea || s.Site >= 0:
		u.mode = pickAt(x, 0.6, 0.95)
	default:
		u.mode = pickAt(x, 0.1, 0.55)
	}
	u.turn = now + int64(between(u.rng, 900, 5400))
}

func pickAt(x float64, edges ...float64) int {
	for i, e := range edges {
		if x < e {
			return i
		}
	}
	return len(edges)
}
