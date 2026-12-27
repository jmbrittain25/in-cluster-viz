package world

import (
	"math"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// The sea grid says how far open water reaches around a place. It serves ships
// that make their own way, such as fishing boats; lanes come from places.
const roomPer, roomW, roomH = 100, 16 * 100, 12 * 100

var seaRoom = sync.OnceValue(func() []uint16 {
	g := ground()
	o := make([]uint16, roomW*roomH)
	const k = waterPer / roomPer
	lakes := loadPlaces().lake
	for r := range roomH {
		for c := range roomW {
			dry := false
			for i := r * k; i < (r+1)*k && !dry; i++ {
				for j := c * k; j < (c+1)*k; j++ {
					if g.water[i*(waterW/8)+j>>3]>>(j&7)&1 == 0 {
						dry = true
						break
					}
				}
			}
			if _, ok := lakes[r/5*320+c/5]; !dry && !ok {
				o[r*roomW+c] = 60000
			}
		}
	}
	// Chamfer distance in metres; a cell is about 0.9 by 1.11 km here. The first
	// step from land counts half: the shore may be anywhere in the next cell.
	at := func(r, c int) int {
		if r < 0 || c < 0 || r >= roomH || c >= roomW {
			return 60000
		}
		return int(o[r*roomW+c])
	}
	pass := func(r, c, s int) {
		k := r*roomW + c
		if o[k] == 0 {
			return
		}
		b := int(o[k])
		for _, q := range [4]int{at(r, c-s) + 880, at(r-s, c) + 1110, at(r-s, c-s) + 1410, at(r-s, c+s) + 1410} {
			b = min(b, q)
		}
		o[k] = uint16(min(b, 60000))
	}
	for r := range roomH {
		for c := range roomW {
			pass(r, c, 1)
		}
	}
	for r := roomH - 1; r >= 0; r-- {
		for c := roomW - 1; c >= 0; c-- {
			pass(r, c, -1)
		}
	}
	return o
})

// room is a safe lower bound of the distance to land in metres.
func room(lon, lat float64) float64 {
	c, r := int((lon-gridWest)*roomPer), int((lat-gridSouth)*roomPer)
	if lon < gridWest || lat < gridSouth || c >= roomW || r >= roomH {
		return 0
	}
	return max(0, float64(seaRoom()[r*roomW+c])-700)
}

// clearSea reports whether a straight way keeps at least margin from land.
func clearSea(a, b [2]float64, margin float64) bool {
	d := geo.Distance(a[0], a[1], b[0], b[1])
	n := int(math.Ceil(d / 600))
	for i := 0; i <= n; i++ {
		u := float64(i) / float64(max(1, n))
		if room(a[0]+(b[0]-a[0])*u, a[1]+(b[1]-a[1])*u) < margin {
			return false
		}
	}
	return true
}

// lane is the route between two ends (ports by their number, then gates) as
// longitude, latitude and room to land. The routes were checked for land along
// lines that are straight in degrees; over 700 km a straight course leaves such
// a line by kilometres, so long legs get points in between.
func (p *places) lane(a, b int) [][3]float64 {
	r := p.route(a, b)
	var o [][3]float64
	for i, q := range r {
		o = append(o, q)
		if i+1 == len(r) {
			break
		}
		e := r[i+1]
		n := math.Ceil(geo.Distance(q[0], q[1], e[0], e[1]) / 50e3)
		for k := 1.0; k < n; k++ {
			o = append(o, [3]float64{q[0] + (e[0]-q[0])*k/n, q[1] + (e[1]-q[1])*k/n, q[2]})
		}
	}
	return o
}

// route is a stored route in the direction asked for.
func (p *places) route(a, b int) [][3]float64 {
	for i := range p.Routes {
		r := &p.Routes[i]
		if r.A == a && r.B == b {
			return r.P
		}
		if r.A == b && r.B == a {
			n := len(r.P)
			o := make([][3]float64, n)
			for k := range o {
				o[k] = r.P[n-1-k]
				if k+1 < n {
					o[k][2] = r.P[n-2-k][2] // room belongs to the leg that follows
				}
			}
			return o
		}
	}
	return nil
}
