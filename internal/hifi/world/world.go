package world

// For now entities go straight; terrain, places and weather are the real ones.

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type World struct {
	now      time.Time
	entities []Entity
	states   []State
	sites    []Site
	sky      *weather
}

func Defaults() Config { return Config{Scale: 1} }

func New(cfg Config) (*World, error) {
	w := &World{now: cfg.Start.UTC(), sites: loadPlaces().sites, sky: newWeather(cfg.Seed, cfg.Start.UTC())}
	r := rand.New(rand.NewPCG(cfg.Seed, 1))
	for i := range class.All {
		c := &class.All[i]
		n := int(math.Round(float64(c.Count) * cfg.Scale))
		if v, ok := cfg.Counts[c.ID]; ok {
			n = v
		}
		for range n {
			e := Entity{Num: len(w.entities), Class: c, Persona: Civil, Length: c.Length, Width: c.Width, Height: c.Height}
			e.ID = fmt.Sprintf("E-%05d", e.Num+1)
			e.Address, e.Name, e.Callsign = fmt.Sprint(200000000+e.Num), fmt.Sprintf("%s %d", c.Title, e.Num), fmt.Sprintf("SIM%d", e.Num)
			s := State{Num: e.Num, Domain: c.Kind, Site: -1, Phase: "underway", Heading: r.Float64() * 2 * math.Pi}
			for {
				s.Lon, s.Lat = West+r.Float64()*(East-West), South+r.Float64()*(North-South)
				if c.Kind == wire.Air || IsWater(s.Lon, s.Lat) == (c.Kind == wire.Maritime) {
					break
				}
			}
			if c.Kind == wire.Air {
				s.Alt = c.Ceiling * 0.8
			}
			s.VE, s.VN = c.Cruise*math.Sin(s.Heading), c.Cruise*math.Cos(s.Heading)
			s.Pos = geo.ToECEF(s.Lon, s.Lat, s.Alt)
			w.entities, w.states = append(w.entities, e), append(w.states, s)
		}
	}
	return w, nil
}

func (w *World) Now() time.Time     { return w.now }
func (w *World) Entities() []Entity { return w.entities }

// States are those at Now, in the order of Entities. They change at each Step.
func (w *World) States() []State { return w.states }
func (w *World) Sites() []Site   { return w.sites }

// Step moves everything on by one second.
func (w *World) Step() {
	for i := range w.states {
		w.states[i] = w.states[i].After(1)
	}
	w.now = w.now.Add(time.Second)
}

// Weather at a place, for any time near the run.
func (w *World) Weather(lon, lat float64, t time.Time) Weather {
	return w.sky.at(lon, lat, t, IsWater(lon, lat))
}
