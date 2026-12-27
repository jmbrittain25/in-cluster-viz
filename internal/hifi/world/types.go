// Package world is the hidden truth: entities that move over real terrain, sea
// lanes and airways of the eastern Mediterranean, the places they visit, and
// the weather. It moves in steps of one second and is the same each time for the
// same settings. Sensors read it; the tracker never does.
package world

import (
	"math"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// The region in which entities live.
const (
	West, East   = 22.0, 37.0
	South, North = 30.0, 41.0
)

type Config struct {
	Seed  uint64    `yaml:"-"` // from the run
	Start time.Time `yaml:"-"`
	// Scale multiplies the number of entities of every class.
	Scale float64 `yaml:"scale"`
	// Counts replaces the number for single classes, by class ID.
	Counts map[string]int `yaml:"counts"`
}

// Persona says who runs an entity. Self reports and emitters depend on it.
type Persona string

const (
	Civil      Persona = "civil"
	Government Persona = "government" // coast guard, police, state aircraft
	Military   Persona = "military"
	Covert     Persona = "covert" // looks civil and would rather not be seen
)

// Entity is what does not change about a thing.
type Entity struct {
	Num      int    // index in Entities and States
	ID       string // such as E-00042; only truth files hold it
	Class    *class.Class
	Persona  Persona
	Name     string // a ship's or an operator's name
	Callsign string
	Address  string // MMSI, ICAO address or device number
	// Length, Width and Height are its own: a little off those of the class.
	Length, Width, Height float64
}

// State is where an entity is at one moment.
type State struct {
	Num        int
	Domain     wire.Kind // where it is now: an aircraft on an apron is on the ground
	Lon, Lat   float64
	Alt        float64  // of its reference point, above sea level
	Pos        geo.Vec3 // the middle of the entity at ground, wheel or water level
	VE, VN, VU float64
	// Attitude in radians. Heading is of the nose, clockwise from north, and may
	// differ from the course over ground. Pitch is nose up, Roll right side down.
	Heading, Pitch, Roll float64
	Phase                string // see Phases below
	Site                 int    // index in Sites of the place it is at, or -1
}

// Phases, as written in State.Phase:
//
//	on the road   parked, driving, stopped (in traffic), off_road, setup (a radar
//	              truck putting its mast up or down), halted (a radar truck that
//	              stands in the field with its radar ON; no other class halts),
//	              ramp (on a beach or slipway), swimming
//	at sea        berthed, anchored, manoeuvring (in harbour), underway, fishing,
//	              patrol, drifting (stopped at sea), moored (a seaplane at rest
//	              on the water)
//	in the air    parked, pushback (and starting engines), taxi, takeoff (from the
//	              start of the run to 100 m), climb, cruise, descent, approach,
//	              landing (from touchdown until it leaves the runway), hover,
//	              training, loiter, patrol
//	away          has left the region. Sensors must skip it: State.Away. It stands
//	              at 30 W on the equator until it comes back over the edge.
//
// Engines run in every phase but parked, berthed, anchored and moored; ships there
// keep their AIS and hotel load on.

// Away reports whether the entity is outside the region, where it is not
// simulated and nothing can see it.
func (s *State) Away() bool { return s.Phase == "away" }

// Speed is over ground, in m/s.
func (s *State) Speed() float64 { return math.Hypot(s.VE, s.VN) }

// VelECEF is the velocity in Earth-fixed axes.
func (s *State) VelECEF() geo.Vec3 {
	r := geo.Transpose(geo.ENU(s.Lon, s.Lat))
	return geo.Vec3{s.VE, s.VN, s.VU}.Mul(&r)
}

// After gives the state dt seconds later, for less than about a second.
func (s *State) After(dt float64) State {
	o := *s
	o.Lon, o.Lat = geo.Step(s.Lon, s.Lat, s.VE*dt, s.VN*dt)
	o.Alt += s.VU * dt
	o.Pos = geo.ToECEF(o.Lon, o.Lat, o.Alt)
	return o
}

// Body returns the rotation from Earth-fixed axes to the entity's own axes:
// x to the nose, y to the right side, z up.
func (s *State) Body() [3][3]float64 {
	e := geo.ENU(s.Lon, s.Lat)
	sh, ch := math.Sincos(s.Heading)
	sp, cp := math.Sincos(s.Pitch)
	sr, cr := math.Sincos(s.Roll)
	// Rows are the body axes in east, north, up.
	f := geo.Vec3{sh * cp, ch * cp, sp}
	r0 := geo.Vec3{ch, -sh, 0}
	u0 := geo.Vec3{-sh * sp, -ch * sp, cp}
	// Right side down: the right axis turns towards minus up.
	r := r0.Scale(cr).Add(u0.Scale(-sr))
	u := u0.Scale(cr).Add(r0.Scale(sr))
	var o [3][3]float64
	for i, a := range [3]geo.Vec3{f, r, u} {
		for j := range 3 {
			o[i][j] = a[0]*e[0][j] + a[1]*e[1][j] + a[2]*e[2][j]
		}
	}
	return o
}

// Aspect is the direction to a sensor as seen from the entity, in degrees:
// azimuth from the nose, positive to the right side, -180 to 180, and elevation
// above its deck plane.
func (s *State) Aspect(sensor geo.Vec3) (az, el float64) {
	b := s.Body()
	d := sensor.Sub(s.Pos)
	v := d.Scale(1 / d.Norm()).Mul(&b)
	return math.Atan2(v[1], v[0]) / geo.Deg, math.Asin(max(-1, min(1, v[2]))) / geo.Deg
}

type SiteKind string

const (
	Port     SiteKind = "port"
	Airfield SiteKind = "airfield"
	Ground   SiteKind = "ground" // depot, garrison, industrial yard or junction
)

// Site is a place that entities visit and that imagery is taken of. Its layout
// is in local metres, east and north of its centre.
type Site struct {
	Num      int
	ID       string
	Name     string
	Kind     SiteKind
	Lon, Lat float64
	Alt      float64
	Radius   float64 // of a circle around everything but the anchorages, metres
	Shapes   []Shape // later ones lie on top of earlier ones
	Slots    []Slot
}

// Shape kinds: water, land, quay, breakwater, runway, taxiway, apron, road,
// yard, building, hangar, tank, containers, crane, trees, field, wall. Water and
// land come first and agree with IsWater to 5 m within Radius.
type Shape struct {
	Kind   string
	Poly   [][2]float64 // east, north; not closed
	Height float64      // above the ground, metres
}

// Slot is where the middle of one entity can stand. Kinds: berth, anchorage (off
// the port, outside Radius), gate, stand, helipad, parking, ramp (above a slipway
// for seaplanes).
type Slot struct {
	Kind      string
	E, N      float64
	Heading   float64 // radians
	MaxLength float64
}

// Weather at one place and time.
type Weather struct {
	Cloud    float64 // fraction of sky, 0 to 1
	Rain     float64 // mm/h
	WindE    float64 // m/s, where it blows to
	WindN    float64
	SeaState float64 // Douglas scale, 0 to 9; 0 over land
}
