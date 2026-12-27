package selfreport

import (
	"hash/fnv"
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// station receives AIS at a port or ADS-B at an airfield.
type station struct {
	name    string
	system  string
	pos     geo.Vec3
	height  float64 // of its antenna above its surroundings, m
	outages [][2]float64
}

func newStation(site world.Site, env hifi.Env, r *rand.Rand) []*station {
	st := &station{pos: geo.ToECEF(site.Lon, site.Lat, site.Alt)}
	switch site.Kind {
	case world.Port:
		st.system, st.height = AIS, 60+190*r.Float64() // on hills and towers by the coast
	case world.Airfield:
		st.system, st.height = ADSB, 15+45*r.Float64()
	default:
		return nil
	}
	st.name = st.system + "-" + site.ID
	// Now and then the line to the provider fails; what was received comes later.
	const day = 86400.0
	for t := r.ExpFloat64() * 1.5 * day; t < env.End.Sub(env.Start).Seconds(); t += r.ExpFloat64() * 1.5 * day {
		end := t + 3600*1.5*math.Exp(0.7*r.NormFloat64())
		st.outages = append(st.outages, [2]float64{t, end})
		t = end
	}
	return []*station{st}
}

// hears is the probability that it receives one message.
func (g *station) hears(r *reporter, st *world.State) float64 {
	d := st.Pos.Sub(g.pos).Norm()
	if g.system == ADSB {
		if d > 480e3 {
			return 0
		}
		if st.Domain != wire.Air {
			if d < 8e3 {
				return 0.5
			}
			return 0
		}
		// Line of sight with the usual 4/3 Earth: 4.12 km √m.
		if h := 4120 * (math.Sqrt(g.height) + math.Sqrt(max(0, st.Alt))); d > h {
			return 0
		}
		return 0.6 / (1 + math.Exp((d-350e3)/20e3)) // overlap with other messages, then link margin
	}
	if d > 150e3 {
		return 0
	}
	// AIS at VHF reaches a little past the horizon and fades there. Class B
	// sends 2 W (CS) instead of 12.5 W, from a low antenna.
	mast, power := 0.8*r.e.Height, 1.0
	if r.ClassB {
		mast, power = 4, 0.75
	}
	reach := 4120 * (math.Sqrt(g.height) + math.Sqrt(mast)) * power
	return 0.93 / (1 + math.Exp((d-reach)/(0.06*reach)))
}

func (g *station) available(t float64, s *System) float64 {
	sent := t
	for _, o := range g.outages {
		if t >= o[0] && t < o[1] {
			sent = o[1]
		}
	}
	return s.batch(g.name, sent, s.cfg.StationBatch.Seconds(), 120)
}

// batch gives the moment at which a provider hands over what reached it at a
// moment: at the end of the batch, after some processing, spread over seconds.
func (s *System) batch(name string, sent, every, process float64) float64 {
	h := fnv.New64a()
	h.Write([]byte(name))
	r := rand.New(rand.NewPCG(s.env.Seed, h.Sum64()))
	shift := r.Float64() * every
	k := math.Floor((sent + shift) / every)
	r = rand.New(rand.NewPCG(h.Sum64(), uint64(k+1)))
	return (k+1)*every - shift + process*math.Exp(0.5*r.NormFloat64()) + 20*s.rng.Float64()
}

// receiver is a satellite that hears AIS and ADS-B and sends them down later.
type receiver struct {
	sat  *space.Satellite
	pos  geo.Vec3
	near bool // above the horizon of the region
	// ships in view with AIS, those of the simulation and those around it, and
	// the probability that one message is not lost to others.
	ships   float64
	clear   float64
	contact float64 // start of the next contact with a ground station, s
	missed  bool    // that contact failed
}

// crowds are ships with AIS outside the region, roughly, as density maps of
// public AIS data show them: longitude, latitude and number. What a satellite
// hears at once comes from a circle some 5,000 km wide.
var crowds = [][3]float64{
	{3, 53, 3200}, {18, 57, 1600}, {-4, 48, 900}, {3, 40, 1500}, {14, 43, 900}, {16, 37, 900}, {31, 43.5, 700},
	{33, 28, 450}, {39, 20, 350}, {44, 12.5, 500}, {51, 27, 1300}, {57, 24.5, 900}, {51, 40, 250}, {-7, 36, 700}, {10, 63, 900}, {70, 20, 1100},
}

var crowdPos = func() []geo.Vec3 {
	o := make([]geo.Vec3, len(crowds))
	for i, c := range crowds {
		o[i] = geo.ToECEF(c[0], c[1], 0)
	}
	return o
}()

var middle = geo.ToECEF((world.West+world.East)/2, (world.South+world.North)/2, 0)

// sees says whether a place has the satellite above some sine of elevation.
func sees(place, sat geo.Vec3, sine float64) bool {
	d := sat.Sub(place)
	return d.Dot(place) > sine*d.Norm()*place.Norm()
}

// aisClear is the probability that a message meets no other in its slot. Ships
// agree on slots only with those they hear, so for a satellite that sees many
// such cells they collide at random (Eriksen et al., Acta Astronautica 58, 2006;
// also ITU-R M.2084). There are 37.5 slots a second on each of two channels;
// lateness of far signals makes them overlap with neighbours too. The receiver
// tells apart as much as if several beams shared the load.
func aisClear(ships float64) float64 {
	const (
		perShip = 0.5/8 + 0.5/180 // messages a second: half of them are moored
		slots   = 2 * 37.5
		overlap = 1.3
		beams   = 2.5
	)
	return math.Exp(-overlap * ships * perShip / (slots * beams))
}

// look moves the satellites and tells whether any is near.
func (s *System) look(now time.Time, sec float64) bool {
	any := false
	for _, c := range s.sats {
		if !c.near && math.Mod(sec, 10) != 0 {
			continue // far ones do not come up within seconds
		}
		c.pos, _ = c.sat.At(now)
		// 15 degrees below the horizon of the middle of the region it may still be
		// seen from its edge.
		was := c.near
		c.near = sees(middle, c.pos, -0.2)
		any = any || c.near
		if c.near && (!was || math.Mod(sec, 10) == 0) {
			c.ships = 0
			for i, p := range crowdPos {
				if sees(p, c.pos, 0) {
					c.ships += crowds[i][2]
				}
			}
			if sees(middle, c.pos, 0) {
				for _, r := range s.rs {
					if r.Policy.System == AIS {
						c.ships++
					}
				}
			}
			c.clear = aisClear(c.ships)
		}
	}
	return any
}

// hears is the probability that the satellite receives one message.
func (c *receiver) hears(r *reporter, st *world.State) float64 {
	if !sees(st.Pos, c.pos, 0.09) { // 5 degrees
		return 0
	}
	switch {
	case r.Policy.System == ADSB && st.Domain != wire.Air:
		return 0 // weak and among buildings
	case r.Policy.System == ADSB:
		return 0.06 // crowded frequency over Europe; two tries a second
	case r.ClassB:
		return 0.3 * 0.9 * c.clear // 8 dB weaker: heard only when no strong one overlaps
	}
	return 0.9 * c.clear
}

// downlinks are places with ground stations for polar orbits.
var downlinks = []geo.Vec3{geo.ToECEF(15.4, 78.2, 0), geo.ToECEF(-70.9, -53, 0), geo.ToECEF(168.4, -46.5, 0)}

// available waits for the next contact and the provider's next batch. One
// contact in ten fails, and the data come an orbit later.
func (c *receiver) available(t float64, s *System) float64 {
	if t > c.contact {
		c.contact = t
		for ; c.contact < t+3*3600; c.contact += 30 {
			p, _ := c.sat.At(s.env.Start.Add(time.Duration(c.contact * float64(time.Second))))
			if sees(downlinks[0], p, 0.09) || sees(downlinks[1], p, 0.09) || sees(downlinks[2], p, 0.09) {
				break
			}
		}
		c.missed = s.rng.Float64() < 0.1
	}
	down := c.contact + 240
	if c.missed {
		down += 5800
	}
	return s.batch(c.sat.Name, down, s.cfg.SatelliteBatch.Seconds(), 420)
}
