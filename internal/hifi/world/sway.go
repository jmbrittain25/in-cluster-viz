package world

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// sway is how the sea moves a ship about its path: roll, pitch and heave as sums
// of two waves each, and the angle it holds against wind and current.
type sway struct {
	length, beam float64
	rate         [6]float64 // radians a second: roll, pitch, heave, twice each
	lag          [6]float64
	amp          [3]float64 // now: roll and pitch in radians, heave in metres
	goal         [3]float64
	drift, crab  float64 // now and goal, radians
	due          float64 // when to look at the weather next
}

func newSway(length, beam float64, r *rand.Rand) *sway {
	s := &sway{length: length, beam: beam}
	// Natural roll period 0.8 B / sqrt(GM) with GM about 0.05 B (IMO weather
	// criterion: T = 2 C B / sqrt(GM), C near 0.4). Pitch and heave follow the
	// waves that are about as long as the ship.
	roll := 0.8 * beam / math.Sqrt(0.05*beam)
	pitch := max(2.8, 0.55*math.Sqrt(length))
	for i, t := range [6]float64{roll, pitch, pitch * 1.1, roll * 1.17, pitch * 1.23, pitch * 1.31} {
		s.rate[i] = 2 * math.Pi / (t * (0.95 + 0.1*r.Float64()))
		s.lag[i] = 2 * math.Pi * r.Float64()
	}
	s.due = -1e9
	return s
}

// look sets the goals from the weather at the ship.
func (s *sway) look(w *World, m *mover, st *State, now float64) {
	s.due = now + 90 + float64(st.Num%60)
	o := w.sky.at(st.Lon, st.Lat, w.at(now), true)
	hs := waveHeight(o.SeaState)
	v := math.Hypot(st.VE, st.VN)
	open := 1.0
	if st.Domain != wire.Maritime {
		open = 0
	}
	switch st.Phase {
	case "berthed", "manoeuvring", "moored":
		open = 0.1
	case "anchored":
		open = 0.5
	}
	hs *= open
	s.goal[0] = min(12, 1.4*hs*math.Pow(10/s.beam, 0.6)) * geo.Deg / 1.5
	s.goal[1] = min(7, 1.3*hs*math.Pow(50/s.length, 0.8)) * geo.Deg / 1.5
	s.goal[2] = 0.25 * hs * math.Exp(-s.length/150) / 1.5
	s.crab = 0
	if v > 1.5 && open == 1 && m.path != nil {
		// Leeway of about 3 % of the wind, and a current of up to 0.3 m/s in
		// eddies of some 80 km.
		e := 0.03*o.WindE + 0.3*w.sky.noise(st.Lon*1.1, st.Lat*1.4, now/86400)
		n := 0.03*o.WindN + 0.3*w.sky.noise(st.Lon*1.1+50, st.Lat*1.4, now/86400)
		course := math.Atan2(st.VE, st.VN)
		side := e*math.Cos(course) - n*math.Sin(course) // pushed to the right
		s.crab = -math.Asin(max(-0.25, min(0.25, side/v)))
	}
}

func (s *sway) settle(w *World, m *mover, st *State) {
	s.look(w, m, st, 0)
	s.amp, s.drift = s.goal, s.crab
	s.move(m, st, 0)
}

func (s *sway) step(w *World, m *mover, st *State, now float64) {
	if now >= s.due {
		s.look(w, m, st, now)
	}
	for i := range s.amp {
		s.amp[i] += (s.goal[i] - s.amp[i]) * 0.01
	}
	s.drift += (s.crab - s.drift) * 0.01
	s.move(m, st, now)
}

func (s *sway) move(m *mover, st *State, now float64) {
	if m.path == nil && !m.turn {
		st.Heading, st.Alt, st.VU = m.from.Heading, m.from.Alt, 0
		st.Pitch, st.Roll = m.from.Pitch, m.from.Roll
	}
	wave := func(i int) float64 {
		return math.Sin(s.rate[i]*now+s.lag[i]) + 0.5*math.Sin(s.rate[i+3]*now+s.lag[i+3])
	}
	st.Roll += s.amp[0] * wave(0)
	st.Pitch += s.amp[1] * wave(1)
	st.Alt += s.amp[2] * wave(2)
	st.VU += s.amp[2] * (s.rate[2]*math.Cos(s.rate[2]*now+s.lag[2]) + 0.5*s.rate[5]*math.Cos(s.rate[5]*now+s.lag[5]))
	st.Heading += s.drift
}
