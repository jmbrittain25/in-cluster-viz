package signature

import "math"

// hullSkin is the side of a steel ship. Plates between frames are dented by
// about half a degree, and the sides are not quite upright. The sea at its foot
// is a rough floor: the slopes of small waves (Cox and Munk 1954: 0.1 to 0.2
// radians) spread the double bounce.
var hullSkin = skin{tile: 8, along: 0.07, steep: 0.12, gain: 0.5, corner: sea, floor: 15}

// houseSkin is a deckhouse: thinner plates, and a steel deck as its floor.
var houseSkin = skin{tile: 5, along: 0.012, steep: 0.012, gain: 0.8, top: 0.02, floor: 3}

// hull is the ship's body from the waterline to the deck, with a bow that comes
// to a point over the given share of the length. Flare is how much the bow leans.
func (b *builder) hull(deck, bow float64, s skin) block {
	bl := bow * b.L
	mid := box(-bl/2, 0, 0, b.L-bl, b.W, deck)
	b.solid(mid)
	// The sides and the stern; the front face is hidden by the bow.
	at := len(b.parts)
	b.walls(mid, s)
	kept := b.parts[:at]
	for _, q := range b.parts[at:] {
		if q.n != ahead {
			kept = append(kept, q)
		}
	}
	b.parts = kept
	// The bow in steps, each side turned a little more towards the nose.
	const steps = 4
	x, half := b.L/2-bl, b.W/2
	for i := range steps {
		f := float64(i+1) / steps
		x1, half1 := b.L/2-bl*(1-f), b.W/2*(1-f*f)
		l := math.Hypot(x1-x, half-half1)
		b.solid(box((x+x1)/2, 0, 0, x1-x, half+half1, deck))
		for _, side := range [2]float64{-1, 1} {
			along := vec{(x1 - x) / l, side * (half1 - half) / l, 0}
			n := vec{(half - half1) / l, side * (x1 - x) / l, -0.15}.unit() // flare
			m := vec{(x + x1) / 2, side * (half + half1) / 2, deck / 2}
			b.face(m, n, along, up, l, deck, s.tile, s.along, s.steep, s.gain)
			m[2] = 0
			b.add(part{kind: dihedral, on: sea, p: m, n: vec{n[0], n[1], 0}.unit(), a: along, b: up,
				la: l, lb: deck, lc: s.floor, sa: s.along, sb: 0.25, gain: s.gain, cross: 0.01})
		}
		x, half = x1, half1
	}
	return block{vec{-b.L / 2, -b.W / 2, deck}, vec{b.L/2 - bl/2, b.W / 2, deck}}
}

// house is a deckhouse with bridge wings, a mast with radars and a funnel.
func (b *builder) house(x, z, l, w, top float64, fittings int, mean float64) {
	s := houseSkin
	if b.L < 150 { // smaller ships have few plane walls
		s.along, s.steep = 0.04, 0.06
	}
	k := box(x, 0, z, l, w, top-z)
	b.solid(k)
	b.walls(k, s)
	h := top - z
	// Balconies at each deck make long rows of corners with the front and sides.
	levels := max(1, int(h/3))
	for i := range levels {
		zi := z + h*float64(i)/float64(levels)
		y := b.between(-0.4, 0.4) * w
		b.corner(vec{x + l/2 + 0.2, y, zi}, b.between(-0.7, 0.7), 0.025*h+0.25)
		b.corner(vec{x - l/2 - 0.2, -y, zi}, math.Pi+b.between(-0.7, 0.7), 0.025*h+0.25)
		b.corner(vec{x, w/2 + 0.2, zi}, math.Pi/2+b.between(-0.6, 0.6), 0.025*h+0.25)
		b.corner(vec{x, -w/2 - 0.2, zi}, -math.Pi/2+b.between(-0.6, 0.6), 0.025*h+0.25)
	}
	b.details(fittings, block{k.lo, k.hi.add(vec{0, 0, 1})}, mean, 0)
}

// mast carries lattice, lamps and radars at the top.
func (b *builder) mast(x, foot, r float64, mean float64) {
	b.tube(vec{x, 0, foot}, vec{x, 0, b.H}, r, 2, 0.004, 1, vec{})
	b.details(14, box(x, 0, foot, 2.5*r+1, 5*r+1.5, b.H-foot), mean, 0)
}

// pipes run fore and aft or across on a deck.
func (b *builder) pipes(from, to, z, y, r float64, n, pieces int) {
	for i := range n {
		yi := y + 2.6*r*(float64(i)-float64(n-1)/2)
		b.tube(vec{from, yi, z + r}, vec{to, yi, z + r}, r, pieces, 0.01, 0.8, up)
	}
}

func (b *builder) containerShip() {
	deck := 0.3 * b.H
	b.hull(deck, 0.16, hullSkin)
	houseX := -0.27 * b.L
	house := 0.05 * b.L
	b.house(houseX, deck, house, 0.92*b.W, 0.9*b.H, 40, 40)
	b.mast(houseX, 0.9*b.H, 0.5, 25)
	// Bays of forty-foot boxes, as high as the cargo of this arrangement goes.
	const bay, gap, tier = 12.2, 1.8, 2.6
	full := b.between(4, 7)
	for x := -b.L/2 + 8; x+bay < b.L/2-0.11*b.L; x += bay + gap {
		if x+bay > houseX-house/2-1.5 && x < houseX+house/2+1.5 {
			continue
		}
		width := b.W
		if ahead := x + bay - (b.L/2 - 0.16*b.L); ahead > 0 {
			width *= 1 - math.Pow(ahead/(0.16*b.L), 2)
		}
		for _, s := range [2]float64{-1, 1} {
			tiers := math.Round(min(8, max(0, full+b.rng.NormFloat64()*1.4)))
			if tiers == 0 {
				b.corners(6, box(x+bay/2, s*width/4, deck, bay, width/2, 0.2), 0.9)
				continue
			}
			k := box(x+bay/2, s*width/4, deck+1, bay, width/2-0.1, tiers*tier)
			b.solid(k)
			at := len(b.parts)
			// Corrugated sides, and steps between boxes that are not in line.
			b.walls(k, skin{tile: 10, along: 0.02, steep: 0.02, gain: 0.4, top: 0.01})
			kept := b.parts[:at]
			for _, q := range b.parts[at:] {
				if q.n[1]*s >= 0 { // the inner side touches the other half
					kept = append(kept, q)
				}
			}
			b.parts = kept
			// Corner posts, locking bars and lashing bridges in the gaps, and the
			// steps between boxes of a stack, along its edges and over its top.
			b.corners(3, box(x-gap/2, s*width/4, deck+1, gap*0.6, width/2, 0.8*tiers*tier), 0.75)
			b.corners(3, box(x+bay/2, s*(width/2-0.2), k.hi[2]-0.6*tiers*tier, bay, 0.3, 0.6*tiers*tier), 0.55)
			b.corners(4, box(x+bay/2, s*width/4, k.hi[2], bay, width/2, 0.1), 0.6)
			b.details(14, k, 60, 0)
		}
	}
	b.details(24, box(0.44*b.L, 0, deck, 0.08*b.L, 0.4*b.W, 3), 25, 0) // winches at the bow
}

func (b *builder) bulkCarrier() {
	deck := 0.3 * b.H
	b.hull(deck, 0.13, hullSkin)
	b.house(-0.41*b.L, deck, 0.07*b.L, 0.85*b.W, 0.88*b.H, 34, 30)
	b.mast(-0.41*b.L, 0.88*b.H, 0.4, 18)
	// Holds with raised covers, and a crane between each two on geared ships.
	const holds = 6
	geared := b.rng.Float64() < 0.7
	from, to := -0.35*b.L, 0.4*b.L
	pitch := (to - from) / holds
	open := b.rng.Float64() < 0.2
	for i := range holds {
		x := from + pitch*(float64(i)+0.5)
		k := box(x, 0, deck, 0.68*pitch, 0.55*b.W, 1.9)
		b.solid(k)
		b.walls(k, skin{tile: 5, along: 0.012, steep: 0.012, gain: 0.7, top: 0.015, floor: 4})
		if open {
			b.hollow(vec{x, 0, deck + 2}, up, 0.6*pitch*0.5*b.W, 12, 0.15)
		}
		b.corners(9, box(x, 0, deck, pitch, 0.9*b.W, 0.3), 0.75)
		b.details(12, box(x, 0, deck, pitch, 0.9*b.W, 2.5), 40, 0)
		if geared && i > 0 {
			c := x - pitch/2
			b.solid(box(c, 0, deck, 2.4, 2.4, 0.4*b.H))
			b.tube(vec{c, 0, deck}, vec{c, 0, deck + 0.4*b.H}, 1.3, 2, 0.006, 1, vec{})
			b.rim(vec{c, 0, deck + 0.38*b.H}, vec{c + 0.85*pitch, 0, deck + 0.3*b.H}, 3, 0.006, 1, vec{})
			b.details(10, box(c+0.4*pitch, 0, deck+0.28*b.H, 0.9*pitch, 1.5, 0.12*b.H), 35, 0)
			b.corners(3, box(c, 0, deck, 3.5, 3.5, 0.1), 0.9)
		}
	}
	b.details(20, box(0.44*b.L, 0, deck, 0.07*b.L, 0.5*b.W, 3), 20, 0)
}

func (b *builder) tanker() {
	deck := 0.28 * b.H
	b.hull(deck, 0.12, hullSkin)
	b.house(-0.41*b.L, deck, 0.09*b.L, 0.88*b.W, 0.85*b.H, 44, 40)
	b.mast(-0.4*b.L, 0.85*b.H, 0.5, 20)
	b.tube(vec{-0.47 * b.L, 0, deck}, vec{-0.47 * b.L, 0, 0.8 * b.H}, 3, 2, 0.01, 0.8, vec{}) // funnel
	b.solid(box(-0.47*b.L, 0, deck, 5, 5, 0.8*b.H-deck))
	// Pipes along the middle of a flat deck, and the manifold across it.
	b.pipes(-0.35*b.L, 0.36*b.L, deck+1, 0, 0.35, 5, 14)
	mid := b.between(-0.02, 0.04) * b.L
	for i := range 5 {
		x := mid + 2.5*float64(i-2)
		b.tube(vec{x, -0.45 * b.W, deck + 2}, vec{x, 0.45 * b.W, deck + 2}, 0.3, 4, 0.01, 0.8, vec{})
	}
	b.corners(26, box(mid, 0, deck, 16, 0.9*b.W, 0.6), 0.9)
	b.details(50, box(mid, 0, deck, 16, 0.92*b.W, 4), 90, 0)
	b.details(20, box(mid, 0, deck+2, 3, 6, 14), 25, 0) // hose crane
	b.corners(46, box(0.01*b.L, 0, deck, 0.72*b.L, 0.9*b.W, 0.3), 0.75)
	b.details(80, box(0.01*b.L, 0, deck, 0.72*b.L, 0.9*b.W, 1.5), 30, 0)
	b.details(24, box(0.44*b.L, 0, deck, 0.07*b.L, 0.5*b.W, 3), 30, 0)
}

func (b *builder) ferry() {
	deck := 0.34 * b.H
	b.hull(deck, 0.14, hullSkin)
	// A tall house over most of the length, stepped at both ends, boats on its sides.
	front, back := b.between(0.3, 0.35)*b.L, -0.44*b.L
	house := block{vec{back, -b.W / 2, deck}, vec{front, b.W / 2, 0.72 * b.H}}
	b.solid(house)
	s := houseSkin
	s.along, s.steep = 0.03, 0.05
	b.walls(house, s)
	b.house(front-0.12*b.L, 0.72*b.H, 0.13*b.L, 0.95*b.W, 0.83*b.H, 24, 16)
	b.house(-0.2*b.L, 0.72*b.H, 0.09*b.L, 0.3*b.W, 0.95*b.H, 14, 12) // funnel casing
	b.mast(front-0.12*b.L, 0.83*b.H, 0.4, 12)
	for _, side := range [2]float64{-1, 1} {
		for i := range 6 {
			x := back + (front-back)*(float64(i)+0.7)/6.4
			b.hollow(vec{x, side * b.W / 2, 0.55 * b.H}, vec{0, side, 0.3}, 14, 3, 0.25) // boat recesses
			b.corner(vec{x + 4, side * (b.W/2 + 0.1), 0.5 * b.H}, side*math.Pi/2, 0.8)
		}
		b.details(46, box((front+back)/2, side*(b.W/2+0.2), deck, front-back, 0.4, 0.35*b.H), 18, 0)
	}
	b.hollow(vec{-b.L / 2, 0, 0.2 * b.H}, vec{-1, 0, 0.1}, 60, 40, 0.08) // stern door
	b.corners(26, box((front+back)/2, 0, 0.72*b.H, front-back, 0.95*b.W, 0.2), 0.7)
	b.details(40, box((front+back)/2, 0, 0.72*b.H, front-back, 0.95*b.W, 2.5), 16, 0)
	b.details(16, box(0.42*b.L, 0, deck, 0.12*b.L, 0.5*b.W, 2), 14, 0)
	b.corners(6, box(0.4*b.L, 0, deck, 0.1*b.L, 0.5*b.W, 0.2), 0.7)
}

// smallHull is wood, plastic or thin steel that is far from flat.
func smallHull(gain float64) skin {
	return skin{tile: 3, along: 0.08, steep: 0.15, gain: gain, corner: sea, floor: 4}
}

func (b *builder) fishingBoat() {
	deck := 0.2 * b.H
	b.hull(deck, 0.3, smallHull(0.3))
	x := 0.12 * b.L
	if b.rng.Float64() < 0.4 { // the wheelhouse is aft on some
		x = -0.25 * b.L
	}
	b.house(x, deck, 0.22*b.L, 0.65*b.W, 0.52*b.H, 16, 0.8)
	b.mast(x-1, 0.52*b.H, 0.08, 0.7)
	// A gantry with net gear at the stern and a boom.
	g := -0.42 * b.L
	for _, s := range [2]float64{-1, 1} {
		b.tube(vec{g, s * 0.35 * b.W, deck}, vec{g, s * 0.3 * b.W, 0.6 * b.H}, 0.09, 1, 0.005, 1, vec{})
	}
	b.tube(vec{g, -0.3 * b.W, 0.6 * b.H}, vec{g, 0.3 * b.W, 0.6 * b.H}, 0.09, 1, 0.005, 1, vec{})
	b.rim(vec{x, 0, 0.4 * b.H}, vec{g, 0, 0.75 * b.H}, 2, 0.006, 1, vec{})
	b.details(34, box(-0.05*b.L, 0, deck, 0.85*b.L, 0.85*b.W, 1.4), 1.3, 0)
	b.details(16, box(g, 0, deck, 2.5, 0.8*b.W, 0.4*b.H), 1.5, 0)
	b.corners(12, box(-0.05*b.L, 0, deck, 0.8*b.L, 0.8*b.W, 0.2), 0.3)
}

// The sides of patrol boats and frigates lean by some 10 degrees, so that less
// comes back by way of the sea.
func (b *builder) patrolBoat() {
	deck := 0.22 * b.H
	b.hull(deck, 0.3, skin{tile: 4, along: 0.06, steep: 0.16, gain: 0.25, corner: sea, floor: 6})
	b.house(0.05*b.L, deck, 0.34*b.L, 0.75*b.W, 0.5*b.H, 26, 2)
	b.house(0.1*b.L, 0.5*b.H, 0.14*b.L, 0.6*b.W, 0.68*b.H, 10, 1.5)
	b.mast(0.04*b.L, 0.68*b.H, 0.2, 2.5)
	gun := box(0.31*b.L, 0, deck, 2.2, 1.8, 1.7)
	b.solid(gun)
	b.walls(gun, skin{tile: 2, along: 0.05, steep: 0.2, gain: 0.9, top: 0.06, floor: 1})
	b.tube(vec{0.31*b.L + 1, 0, deck + 1.2}, vec{0.31*b.L + 3.4, 0, deck + 1.4}, 0.06, 1, 0.003, 1, vec{})
	boat := box(-0.3*b.L, 0, deck+0.6, 6, 2.2, 1)
	b.walls(boat, skin{tile: 2, along: 0.1, steep: 0.2, gain: 0.3})
	b.corners(10, box(-0.3*b.L, 0, deck, 0.3*b.L, 0.8*b.W, 0.2), 0.45)
	b.corners(8, box(0.3*b.L, 0, deck, 0.25*b.L, 0.5*b.W, 0.2), 0.4)
	b.details(40, box(0, 0, deck, 0.9*b.L, 0.8*b.W, 2), 2.5, 0)
}

func (b *builder) frigate() {
	deck := 0.24 * b.H
	b.hull(deck, 0.28, skin{tile: 6, along: 0.05, steep: 0.16, gain: 0.25, corner: sea, floor: 10})
	b.house(0.1*b.L, deck, 0.2*b.L, 0.85*b.W, 0.52*b.H, 30, 6)
	b.house(-0.02*b.L, deck, 0.09*b.L, 0.5*b.W, 0.5*b.H, 10, 5) // funnel
	b.house(-0.2*b.L, deck, 0.22*b.L, 0.9*b.W, 0.42*b.H, 30, 6) // hangar
	b.mast(0.07*b.L, 0.52*b.H, 0.7, 14)
	b.mast(-0.14*b.L, 0.42*b.H, 0.4, 8)
	gun := box(0.29*b.L, 0, deck, 4, 3, 2.6)
	b.solid(gun)
	b.walls(gun, skin{tile: 2, along: 0.03, steep: 0.15, gain: 0.9, top: 0.05, floor: 2})
	b.tube(vec{0.29*b.L + 2, 0, deck + 2}, vec{0.29*b.L + 7, 0, deck + 2.3}, 0.1, 1, 0.003, 1, vec{})
	b.hollow(vec{-0.31 * b.L, 0, deck + 2.5}, vec{-1, 0, 0.1}, 25, 14, 0.1) // hangar door
	b.corners(10, box(-0.4*b.L, 0, deck, 0.17*b.L, 0.9*b.W, 0.1), 0.35)     // flight deck
	b.corners(22, box(0.02*b.L, 0, deck, 0.6*b.L, 0.95*b.W, 0.2), 0.6)
	b.details(70, box(0, 0, deck, 0.9*b.L, 0.9*b.W, 3), 7, 0)
}

func (b *builder) fastBoat() {
	deck := 0.36 * b.H
	b.hull(deck, 0.42, smallHull(0.15)) // glass fibre lets most of it through
	b.walls(box(-0.05*b.L, 0, deck, 0.8, 0.9, 1.1), skin{tile: 1, along: 0.06, steep: 0.12, gain: 0.3, floor: 1})
	for _, s := range [2]float64{-1, 1} { // outboard engines
		e := box(-0.48*b.L, s*0.2*b.W, 0.3, 0.5, 0.45, 1.3)
		b.solid(e)
		b.walls(e, skin{tile: 1, along: 0.12, steep: 0.2, gain: 0.6, top: 0.15})
	}
	b.rim(vec{-0.1 * b.L, -0.3 * b.W, 0.95 * b.H}, vec{-0.1 * b.L, 0.3 * b.W, 0.95 * b.H}, 1, 0.01, 1, vec{})
	b.details(18, box(-0.1*b.L, 0, deck-0.4, 0.75*b.L, 0.8*b.W, 1), 0.22, 0)
	b.details(8, box(-0.46*b.L, 0, 0.3, 0.8, 0.7*b.W, 1), 0.3, 0)
	b.details(6, box(0.3*b.L, 0, deck, 0.3*b.L, 0.4*b.W, 0.3), 0.12, 0)
	b.details(4, box(-0.1*b.L, 0, 0.8*b.H, 0.4, 0.6*b.W, 0.2*b.H), 0.25, 0)
	b.corners(5, box(-0.1*b.L, 0, deck-0.4, 0.6*b.L, 0.7*b.W, 0.2), 0.13)
}
