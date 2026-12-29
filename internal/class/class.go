// Package class lists the kinds of entity in the simulation. They are generic:
// sizes, speeds and signatures are typical of the kind, not of a real model. The
// classifier and trackers name classes by these IDs.
package class

import "github.com/jmbrittain25/in-cluster-viz/internal/wire"

type Class struct {
	ID    string // as written in classification files
	Title string // for people
	// Kind is what sort of thing it is. Where it is now is up to its state: an
	// airliner on an apron is Air by kind and on the ground by domain.
	Kind wire.Kind
	// Also is a second domain it can work in, for the few that cross.
	Also wire.Kind

	Length, Width, Height float64 // metres; width is the wing span of aircraft
	Cruise, Max           float64 // m/s in its main domain
	Slow                  float64 // m/s in the other domain, or the lowest flying speed
	Ceiling               float64 // metres, for aircraft
	Count                 int     // in the default scenario
}

const (
	g = wire.Ground
	m = wire.Maritime
	a = wire.Air
	x = wire.Unknown
)

// All lists the classes. Other packages key their models on ID.
var All = []Class{
	{"car", "Car", g, x, 4.6, 1.8, 1.5, 22, 36, 0, 0, 420},
	{"pickup", "Pickup truck", g, x, 5.4, 1.9, 1.8, 20, 34, 0, 0, 180},
	{"box_truck", "Box truck", g, x, 8.5, 2.5, 3.4, 18, 26, 0, 0, 170},
	{"tractor_trailer", "Tractor-trailer", g, x, 16.5, 2.55, 4.0, 20, 26, 0, 0, 200},
	{"bus", "Bus", g, x, 12, 2.55, 3.2, 18, 28, 0, 0, 60},
	{"tracked_vehicle", "Armoured tracked vehicle", g, x, 7.5, 3.4, 2.5, 10, 18, 0, 0, 80},
	{"radar_vehicle", "Truck with air-surveillance radar", g, x, 11, 2.6, 4.2, 13, 22, 0, 0, 24},

	{"container_ship", "Container ship", m, x, 290, 40, 50, 9, 12, 0, 0, 55},
	{"bulk_carrier", "Bulk carrier", m, x, 190, 32, 35, 6.5, 7.5, 0, 0, 85},
	{"tanker", "Tanker", m, x, 240, 42, 40, 6.5, 8, 0, 0, 65},
	{"ferry", "Ferry", m, x, 170, 26, 32, 11, 14, 0, 0, 40},
	{"fishing_boat", "Fishing boat", m, x, 22, 6.5, 9, 3.5, 6, 0, 0, 170},
	{"patrol_boat", "Patrol boat", m, x, 45, 8, 13, 8, 15, 0, 0, 30},
	{"frigate", "Frigate", m, x, 130, 16, 32, 8.5, 15, 0, 0, 12},
	{"fast_boat", "Fast boat", m, x, 11, 3, 2.5, 13, 25, 0, 0, 45},

	{"airliner", "Airliner", a, x, 38, 35, 12, 230, 250, 70, 11900, 110},
	{"widebody", "Wide-body airliner", a, x, 67, 62, 18, 245, 260, 75, 12800, 35},
	{"turboprop", "Regional turboprop", a, x, 27, 27, 7.6, 140, 155, 55, 7600, 30},
	{"business_jet", "Business jet", a, x, 20, 19, 6.5, 220, 245, 60, 13500, 25},
	{"light_aircraft", "Light aircraft", a, x, 8.3, 11, 2.7, 58, 70, 30, 4000, 45},
	{"helicopter", "Helicopter", a, x, 16, 14, 4.6, 65, 80, 0, 4500, 35},
	{"fighter", "Fighter-size jet", a, x, 15.5, 10, 4.8, 240, 420, 75, 15000, 28},
	{"transport", "Four-engine turboprop transport", a, x, 30, 40, 11.7, 150, 165, 55, 8500, 16},
	{"drone", "Medium-altitude drone", a, x, 8.5, 17, 2.1, 50, 65, 30, 7600, 20},

	{"amphibious_vehicle", "Amphibious vehicle", g, m, 8, 3.2, 3.1, 14, 20, 2.8, 0, 14},
	{"seaplane", "Seaplane", a, m, 20, 28.5, 9, 75, 92, 35, 5000, 8},
}

var byID = func() map[string]*Class {
	o := map[string]*Class{}
	for i := range All {
		o[All[i].ID] = &All[i]
	}
	return o
}()

// Get returns a class, or nil.
func Get(id string) *Class { return byID[id] }
