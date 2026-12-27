package signature

import "math"

// builders has how each class is put together. Sizes of the parts follow common
// proportions of each kind of vehicle, ship or aircraft within the length, width
// and height that the class has.
var builders map[string]func(*builder)

// fits has the factor builder.fit of each class.
var fits = map[string]float64{
	"car": 1.5, "pickup": 1.3, "box_truck": 2.5, "tractor_trailer": 3, "bus": 1.5, "tracked_vehicle": 1.2, "radar_vehicle": 1.2,
	"amphibious_vehicle": 1.2, "container_ship": 6, "bulk_carrier": 8, "tanker": 11, "ferry": 5, "fishing_boat": 1,
	"patrol_boat": 1.3, "frigate": 3, "fast_boat": 0.7, "airliner": 1, "widebody": 1, "turboprop": 0.9, "business_jet": 0.7,
	"light_aircraft": 0.4, "fighter": 0.8, "transport": 0.7, "drone": 0.5, "seaplane": 0.9, "helicopter": 0.7,
}

func init() {
	builders = map[string]func(*builder){
		"car":                (*builder).car,
		"pickup":             (*builder).pickup,
		"box_truck":          (*builder).boxTruck,
		"tractor_trailer":    (*builder).tractorTrailer,
		"bus":                (*builder).bus,
		"tracked_vehicle":    (*builder).trackedVehicle,
		"radar_vehicle":      (*builder).radarVehicle,
		"amphibious_vehicle": (*builder).amphibiousVehicle,

		"container_ship": (*builder).containerShip,
		"bulk_carrier":   (*builder).bulkCarrier,
		"tanker":         (*builder).tanker,
		"ferry":          (*builder).ferry,
		"fishing_boat":   (*builder).fishingBoat,
		"patrol_boat":    (*builder).patrolBoat,
		"frigate":        (*builder).frigate,
		"fast_boat":      (*builder).fastBoat,

		"airliner":       (*builder).airliner,
		"widebody":       (*builder).widebody,
		"turboprop":      (*builder).turboprop,
		"business_jet":   (*builder).businessJet,
		"light_aircraft": (*builder).lightAircraft,
		"fighter":        (*builder).fighter,
		"transport":      (*builder).transport,
		"drone":          (*builder).drone,
		"seaplane":       (*builder).seaplane,
		"helicopter":     (*builder).helicopter,
	}
}

// carBody is pressed sheet: every panel bulges by several degrees, so that its
// echo is wide and low, and the corner with the road is far from square.
var carBody = skin{tile: 1.2, along: 0.05, steep: 0.16, gain: 0.8, top: 0.05, corner: land, floor: 2}

// cargoBody is the flat ribbed wall of a truck body or trailer.
var cargoBody = skin{tile: 2.5, along: 0.02, steep: 0.02, gain: 0.7, top: 0.03, corner: land, floor: 4}

// slope is a plate that leans back from ahead or astern: a windscreen or a hood.
func (b *builder) slope(p vec, lean float64, l, w, bulge, gain float64) {
	s, c := math.Sincos(lean)
	b.face(p, vec{s, 0, math.Abs(c)}, vec{math.Abs(c), 0, -s}, right, l, w, 1.5, bulge, bulge, gain)
}

func (b *builder) car() {
	low := box(0, 0, 0.25, b.L, b.W, 0.65)
	cabin := box(-0.25, 0, 0.9, 0.5*b.L, 0.86*b.W, b.H-0.9)
	b.solid(low)
	b.solid(cabin)
	b.walls(low, carBody)
	b.face(vec{-0.3, 0, b.H}, up, ahead, right, 1.3, 1.2, 1.5, 0.07, 0.07, 0.8)
	b.slope(vec{1.55, 0, 0.92}, 0.12, 1.2, 1.5, 0.08, 0.8)  // hood
	b.slope(vec{0.65, 0, 1.2}, 1.05, 0.9, 1.4, 0.08, 0.3)   // windscreen: glass sends back a third
	b.slope(vec{-1.35, 0, 1.2}, -0.95, 0.8, 1.3, 0.08, 0.3) // rear window
	b.hollow(vec{0.5, 0, 1.2}, vec{0.6, 0, 0.5}, 1.0, 1.5, 0.03)
	b.hollow(vec{b.L / 2, 0, 0.5}, vec{1, 0, 0.3}, 0.5, 0.5, 0.15) // grille
	b.wheels(0.32, 0.3*b.L, -0.29*b.L)
	b.details(26, low, 0.14, 0)
	b.details(14, cabin, 0.1, 0)
	b.corners(5, box(0, 0, 0.3, b.L, b.W, 0.5), 0.1)
}

func (b *builder) pickup() {
	bed := 0.36 * b.L
	front := box(bed/2, 0, 0.35, b.L-bed, b.W, 0.75)
	cabin := box(0.02*b.L, 0, 1.1, 0.33*b.L, 0.88*b.W, b.H-1.1)
	b.solid(front)
	b.solid(cabin)
	b.walls(front, carBody)
	b.walls(cabin, skin{tile: 1.2, along: 0.05, steep: 0.2, gain: 0.4, top: 0.06})
	b.slope(vec{0.33 * b.L, 0, 1.12}, 0.08, 1.2, 1.6, 0.07, 0.8)
	b.slope(vec{0.2 * b.L, 0, 1.4}, 0.95, 0.8, 1.5, 0.08, 0.3)
	// The open bed: thin side walls, a floor, and the corners between them.
	x := -b.L/2 + bed/2
	for _, s := range [2]float64{-1, 1} {
		wall := box(x, s*(b.W/2-0.04), 0.7, bed, 0.08, 0.45)
		b.solid(wall)
		b.walls(wall, skin{tile: 1.2, along: 0.03, steep: 0.1, gain: 0.8})
		b.corner(vec{x + bed/2 - 0.1, s * (b.W/2 - 0.1), 0.72}, math.Atan2(-s, -1), 0.28)
		b.corner(vec{x - bed/2 + 0.1, s * (b.W/2 - 0.1), 0.72}, math.Atan2(-s, 1), 0.25)
		b.add(part{kind: dihedral, p: vec{x, s * (b.W/2 - 0.08), 0.72}, n: right.times(-s), a: ahead, b: up,
			la: bed, lb: 0.45, lc: 1.5, sa: 0.03, sb: 0.06, cross: 0.01})
	}
	b.add(part{kind: dihedral, p: vec{x + bed/2, 0, 0.72}, n: ahead.times(-1), a: right, b: up,
		la: 1.6, lb: 0.6, lc: bed, sa: 0.03, sb: 0.06, cross: 0.01})
	b.hollow(vec{b.L / 2, 0, 0.65}, vec{1, 0, 0.3}, 0.7, 0.5, 0.15)
	b.wheels(0.38, 0.32*b.L, -0.3*b.L)
	b.details(30, box(0, 0, 0.35, b.L, b.W, 0.8), 0.2, 0)
	b.details(10, cabin, 0.12, 0)
	b.corners(6, box(0, 0, 0.35, b.L, b.W, 0.5), 0.12)
}

// frame is what hangs under a truck: beams, tanks, axles and their brackets.
func (b *builder) frame(from, to, height float64, n int, mean float64) {
	k := box((from+to)/2, 0, 0.4, to-from, 0.95*b.W, height-0.4)
	b.details(n, k, mean, 0)
	b.corners(n/5, k, 0.16)
}

// cab is a flat-faced truck cab whose front is at x.
func (b *builder) cab(x, l, h float64) {
	k := box(x-l/2, 0, 0.5, l, 0.97*b.W, h-0.5)
	b.solid(k)
	b.walls(k, skin{tile: 1.3, along: 0.04, steep: 0.07, gain: 0.7, top: 0.06, corner: land, floor: 2})
	b.hollow(vec{x, 0, 0.7 * h}, vec{1, 0, 0.35}, 1.6, 1.5, 0.05) // through the windscreen
	b.hollow(vec{x, 0, 0.35 * h}, vec{1, 0, 0.2}, 1.0, 0.7, 0.15) // grille
	b.details(16, k, 0.35, 0)
	for _, s := range [2]float64{-1, 1} {
		b.add(part{kind: detail, p: vec{x, s * (b.W/2 - 0.05), 0.6 * h}, n: vec{-0.4, s, 0.2}.unit(), gain: 1, cross: 0.1, grow: 1}) // mirrors
	}
}

func (b *builder) boxTruck() {
	cab := 0.24 * b.L
	b.cab(b.L/2, cab, 0.72*b.H)
	body := box(-cab/2-0.15, 0, 1.0, b.L-cab-0.3, b.W, b.H-1.0)
	b.solid(body)
	b.walls(body, cargoBody)
	b.edges(body)
	b.frame(-b.L/2, b.L/2-cab, 1.0, 26, 0.7)
	b.wheels(0.45, 0.36*b.L, -0.28*b.L)
}

// edges are the frame of a cargo body: rails along its top and posts at its ends.
func (b *builder) edges(k block) {
	for _, s := range [2]int{0, 1} {
		y := k.lo[1]
		if s == 1 {
			y = k.hi[1]
		}
		n := vec{0, float64(2*s - 1), 0.6}.unit()
		b.rim(vec{k.lo[0], y, k.hi[2]}, vec{k.hi[0], y, k.hi[2]}, 3, 0.004, 0.6, n)
		for _, x := range [2]float64{k.lo[0], k.hi[0]} {
			b.rim(vec{x, y, k.lo[2]}, vec{x, y, k.hi[2]}, 1, 0.004, 0.6, vec{})
		}
	}
	for _, x := range [2]float64{k.lo[0], k.hi[0]} {
		b.rim(vec{x, k.lo[1], k.hi[2]}, vec{x, k.hi[1], k.hi[2]}, 1, 0.004, 0.6, vec{})
	}
	b.details(18, k, 0.35, 0)
}

func (b *builder) tractorTrailer() {
	cab := 2.3
	b.cab(b.L/2, cab, 0.9*b.H)
	trailer := box(-(cab+0.9)/2, 0, 1.15, b.L-cab-0.9, b.W, b.H-1.15)
	b.solid(trailer)
	b.walls(trailer, cargoBody)
	b.edges(trailer)
	// The gap behind the cab is a deep corner over the coupling.
	gap := b.L/2 - cab - 0.45
	for _, s := range [2]float64{-1, 1} {
		b.hollow(vec{gap, s * b.W / 2, 2}, vec{0, s, 0.5}, 2, 2, 0.2)
	}
	b.corners(5, box(gap, 0, 1, 0.8, 2, 0.3), 0.25)
	b.frame(-b.L/2, b.L/2-cab, 1.15, 50, 0.9)
	b.wheels(0.5, b.L/2-1.4, b.L/2-4.6, b.L/2-5.9, -b.L/2+1.6, -b.L/2+2.9, -b.L/2+4.2)
}

func (b *builder) bus() {
	body := box(0, 0, 0.35, b.L, b.W, b.H-0.35)
	b.solid(body)
	b.walls(body, skin{tile: 2, along: 0.02, steep: 0.05, gain: 0.5, top: 0.03, corner: land, floor: 3})
	for i := range 6 { // windows and seats behind them
		x := b.L * (float64(i)/5 - 0.5) * 0.84
		for _, s := range [2]float64{-1, 1} {
			b.hollow(vec{x, s * b.W / 2, 2}, vec{0, s, 0.2}, 1.5, 2, 0.04)
		}
	}
	b.hollow(vec{b.L / 2, 0, 1.8}, vec{1, 0, 0.2}, 3, 3, 0.05)
	b.hollow(vec{-b.L / 2, 0, 0.9}, vec{-1, 0, 0.2}, 1, 0.6, 0.15)    // engine grille
	b.details(12, box(-1, 0, b.H-0.2, 0.7*b.L, 0.7*b.W, 0.3), 0.6, 0) // roof units
	b.details(36, body, 0.4, 0)
	b.corners(8, box(0, 0, 0.3, b.L, b.W, 0.3), 0.14)
	b.wheels(0.48, 0.28*b.L, -0.25*b.L)
}

func (b *builder) trackedVehicle() {
	hull := box(0, 0, 0.45, 0.92*b.L, 0.62*b.W, 1.2)
	b.solid(hull)
	plates := skin{tile: 1.5, along: 0.008, steep: 0.06, gain: 0.9, top: 0.01, corner: land, floor: 2}
	b.walls(box(0, 0, 0.9, 0.92*b.L, b.W, 0.75), plates)
	b.slope(vec{0.4 * b.L, 0, 1.35}, 1.05, 1.4, 0.8*b.W, 0.008, 0.9) // glacis
	turret := box(b.between(-0.1, 0.02)*b.L, 0, 1.65, 0.42*b.L, 0.6*b.W, b.H-1.65)
	b.solid(turret)
	t := plates
	t.corner, t.steep, t.floor = none, 0.15, 0.6
	b.walls(turret, t)
	b.tube(vec{turret.hi[0], 0, 2}, vec{b.L / 2, 0, 2.05}, 0.07, 1, 0.003, 1, vec{})
	for _, s := range [2]float64{-1, 1} {
		// Tracks: a row of wheels with gaps, and links like a rough strip.
		for i := range 6 {
			x := b.L * 0.42 * (float64(i)/2.5 - 1)
			b.hollow(vec{x, s * b.W / 2, 0.45}, vec{0, s, 0.3}, 0.5, 0.5, 0.25)
		}
		b.details(16, box(0, s*0.42*b.W, 0.1, 0.95*b.L, 0.14*b.W, 0.9), 0.5, 1)
		b.details(6, box(0.46*b.L, s*0.42*b.W, 0.2, 0.3, 0.14*b.W, 0.7), 0.6, 1)
		b.details(6, box(-0.46*b.L, s*0.42*b.W, 0.2, 0.3, 0.14*b.W, 0.7), 0.6, 1)
	}
	b.hollow(vec{-0.45 * b.L, 0, 1.4}, vec{-1, 0, 0.8}, 1, 0.6, 0.15) // engine grilles
	b.corners(18, box(0, 0, 1.65, 0.9*b.L, 0.9*b.W, 0.15), 0.17)
	b.details(20, turret, 0.5, 0)
}

func (b *builder) radarVehicle() {
	b.cab(b.L/2, 2.2, 0.68*b.H)
	shelter := box(0.08*b.L, 0, 1.2, 0.26*b.L, 0.95*b.W, 1.9)
	b.solid(shelter)
	b.walls(shelter, cargoBody)
	b.edges(shelter)
	// The antenna: a flat array on a turntable, leaning back a little. Its face
	// takes in most of what falls on it in band, so the frame does the echoing.
	x := -0.28 * b.L
	turn := b.between(-math.Pi, math.Pi)
	s, c := math.Sincos(turn)
	lean := 0.2
	n := vec{c * math.Cos(lean), s * math.Cos(lean), math.Sin(lean)}
	side := vec{-s, c, 0}
	rise := n.cross(side)
	at := vec{x, 0, 3}
	b.face(at, n, side, rise, 2.4, 2.2, 1.2, 0.004, 0.004, 0.2)
	b.face(at.plus(-0.3, n), n.times(-1), side, rise, 2.4, 2.2, 0.8, 0.05, 0.05, 0.5)
	b.solid(box(x, 0, 2, 1.0, 1.0, 1.8))
	b.details(40, box(x, 0, 1.9, 1.7, 2.3, 2.2), 0.9, 0)
	b.corners(9, box(x, 0, 1.3, 0.35*b.L, 0.9*b.W, 0.3), 0.22)
	b.frame(-b.L/2, b.L/2-2.2, 1.2, 36, 0.8)
	b.wheels(0.55, 0.36*b.L, 0.22*b.L, -0.22*b.L, -0.34*b.L)
}

func (b *builder) amphibiousVehicle() {
	hull := box(0, 0, 0.6, b.L, b.W, 1.4)
	b.solid(hull)
	b.walls(hull, skin{tile: 1.5, along: 0.01, steep: 0.12, gain: 0.9, top: 0.015, corner: land, floor: 2})
	b.slope(vec{0.42 * b.L, 0, 1.7}, 0.7, 1.8, 0.9*b.W, 0.01, 0.9)
	turret := box(-0.05*b.L, 0, 2, 0.24*b.L, 0.5*b.W, b.H-2)
	b.solid(turret)
	b.walls(turret, skin{tile: 1.5, along: 0.03, steep: 0.2, gain: 0.9, top: 0.03, floor: 0.6})
	b.wheels(0.6, 0.37*b.L, 0.13*b.L, -0.13*b.L, -0.37*b.L)
	for _, s := range [2]float64{-1, 1} {
		b.hollow(vec{-b.L / 2, s * 0.35 * b.W, 0.8}, vec{-1, 0, 0.1}, 0.3, 0.5, 0.3) // water jets
	}
	b.corners(14, box(0, 0, 2, 0.9*b.L, 0.9*b.W, 0.1), 0.16)
	b.details(44, box(0, 0, 0.5, b.L, b.W, 1.6), 0.45, 0)
	b.details(12, turret, 0.4, 0)
}
