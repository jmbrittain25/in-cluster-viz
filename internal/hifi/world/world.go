package world

// A STAND-IN with the final interface: entities go straight. The real one
// replaces this file.

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/basemap"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type World struct {
	now      time.Time
	entities []Entity
	states   []State
	sites    []Site
}

func Defaults() Config { return Config{Scale: 1} }

func New(cfg Config) (*World, error) {
	w := &World{now: cfg.Start.UTC()}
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
	box := func(e, n, wd, h float64) [][2]float64 {
		return [][2]float64{{e - wd/2, n - h/2}, {e + wd/2, n - h/2}, {e + wd/2, n + h/2}, {e - wd/2, n + h/2}}
	}
	w.sites = []Site{
		{Num: 0, ID: "P-01", Name: "Limassol port", Kind: Port, Lon: 33.01, Lat: 34.65, Radius: 1500,
			Shapes: []Shape{{"land", box(0, 500, 3000, 1000), 0}, {"water", box(0, -500, 3000, 1000), 0}, {"quay", box(0, 20, 1200, 60), 3}, {"containers", box(100, 200, 400, 150), 12}},
			Slots:  []Slot{{"berth", 0, -35, math.Pi / 2, 300}}},
		{Num: 1, ID: "A-01", Name: "Larnaca airfield", Kind: Airfield, Lon: 33.625, Lat: 34.875, Radius: 1800,
			Shapes: []Shape{{"runway", box(0, 0, 3000, 45), 0}, {"apron", box(300, 300, 600, 200), 0}, {"hangar", box(300, 450, 120, 60), 18}},
			Slots:  []Slot{{"stand", 200, 300, 0, 70}}},
		{Num: 2, ID: "G-01", Name: "Depot", Kind: Ground, Lon: 33.3, Lat: 35.1, Radius: 500,
			Shapes: []Shape{{"yard", box(0, 0, 400, 300), 0}, {"building", box(0, 250, 100, 40), 8}},
			Slots:  []Slot{{"parking", 0, 0, 0, 20}}},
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
	return Weather{Cloud: 0.2, SeaState: 2}
}

// Height of the ground above sea level in metres; 0 on water.
func Height(lon, lat float64) float64 { return 0 }

// IsWater reports whether a place is sea or lake.
func IsWater(lon, lat float64) bool { return !basemap.Get().IsLand(lon, lat) }

// Visible reports whether terrain leaves a clear line between a place near the
// ground and a sensor high above.
func Visible(target, sensor geo.Vec3) bool { return true }
