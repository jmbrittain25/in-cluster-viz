package selfreport

import (
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Systems that entities report through.
const (
	AIS   = "AIS"
	ADSB  = "ADS-B"
	FLEET = "FLEET"
)

// Share says how faithfully an entity reports.
type Share string

const (
	Always    Share = "always"
	Sometimes Share = "sometimes" // with gaps of hours, or silent in some places
	Never     Share = "never"
)

// Policy is how one entity reports.
type Policy struct {
	Share  Share
	System string // empty if never
	ClassB bool   // AIS of small craft: weaker and rarer
	// HidesFishing and HidesInZones are where those who report sometimes switch
	// off besides their gaps in time.
	HidesFishing, HidesInZones bool
}

// String is the policy in short, such as "sometimes AIS".
func (p Policy) String() string {
	if p.Share == Never {
		return string(Never)
	}
	s := string(p.Share) + " " + p.System
	if p.ClassB {
		s += " class B"
	}
	return s
}

// shares are the parts that report always and sometimes; the rest never does.
type shares struct{ always, sometimes float64 }

// civil shares by class. Ships over 300 t and passenger ships must carry AIS
// (SOLAS V/19) and most airliners ADS-B; the rest is a judgement: small craft
// carry it by choice, and private cars report to nobody.
var civil = map[string]shares{
	"container_ship": {0.98, 0.02}, "bulk_carrier": {0.96, 0.04}, "tanker": {0.93, 0.07}, "ferry": {0.98, 0.02},
	"fishing_boat": {0.35, 0.45}, "patrol_boat": {0.5, 0.5}, "fast_boat": {0.2, 0.2},
	"airliner": {0.98, 0.02}, "widebody": {1, 0}, "turboprop": {0.93, 0.07}, "business_jet": {0.85, 0.1},
	"light_aircraft": {0.5, 0.2}, "helicopter": {0.65, 0.2}, "transport": {0.8, 0.2}, "drone": {0.3, 0.3}, "seaplane": {0.7, 0.2},
	"pickup": {0.08, 0.04}, "box_truck": {0.4, 0.15}, "tractor_trailer": {0.5, 0.2}, "bus": {0.6, 0.15},
}

// PolicyOf gives the policy of an entity in a run with some seed. Use it to
// inspect the truth; the reports themselves never tell.
func PolicyOf(seed uint64, e *world.Entity) Policy {
	r := rand.New(rand.NewPCG(seed^0x90711c, uint64(e.Num)))
	c := e.Class
	sh := civil[c.ID]
	p := Policy{System: FLEET}
	switch c.Kind {
	case wire.Maritime:
		p.System = AIS
		p.ClassB = c.ID == "fast_boat" || (c.ID == "fishing_boat" && r.Float64() < 0.6)
	case wire.Air:
		p.System = ADSB
	}
	switch e.Persona {
	case world.Government:
		if c.Kind == wire.Ground {
			sh = shares{0.1, 0.1}
		} else {
			sh = shares{0.25, 0.5}
		}
	case world.Military:
		sh = shares{}
		if c.ID == "transport" || c.ID == "frigate" {
			sh = shares{0.1, 0.3} // among civil traffic they show themselves
		}
	case world.Covert:
		sh = shares{0, 0.75}
		if c.Kind == wire.Ground || c.ID == "fast_boat" {
			sh = shares{0, 0.1}
		}
	}
	switch u := r.Float64(); {
	case u < sh.always:
		p.Share = Always
	case u < sh.always+sh.sometimes:
		p.Share = Sometimes
		p.HidesFishing = c.ID == "fishing_boat" && r.Float64() < 0.5
		p.HidesInZones = c.Kind == wire.Maritime && (e.Persona == world.Covert || r.Float64() < 0.3)
	default:
		return Policy{Share: Never}
	}
	return p
}

// statedType is the kind as the transmitter states it: the ship type of AIS
// message 5, the emitter category of ADS-B, or what a fleet operator wrote.
func statedType(e *world.Entity, p Policy, r *rand.Rand) string {
	if p.System == AIS && (r.Float64() < 0.03 || e.Persona == world.Covert) {
		return "Other"
	}
	if e.Class.ID == "helicopter" {
		return "Rotorcraft (A7)"
	}
	return map[string]string{
		"container_ship": "Cargo", "bulk_carrier": "Cargo", "tanker": "Tanker", "ferry": "Passenger", "fishing_boat": "Fishing",
		"patrol_boat": "Law enforcement", "frigate": "Military operations", "fast_boat": "Pleasure craft",
		"airliner": "Large (A3)", "widebody": "Heavy (A5)", "turboprop": "Small (A2)", "business_jet": "Small (A2)",
		"light_aircraft": "Light (A1)", "transport": "Large (A3)", "fighter": "High performance (A6)", "drone": "Unmanned (B6)", "seaplane": "Small (A2)",
		"pickup": "Light goods vehicle", "box_truck": "Truck", "tractor_trailer": "Truck", "bus": "Bus",
	}[e.Class.ID]
}
