package geo

import "math"

// Box is a range of longitude and latitude in degrees. Longitude may run past
// 180, so that a box can lie across the date line.
type Box struct{ Lon0, Lon1, Lat0, Lat1 float64 }

// NoBox holds nothing. Add makes it grow.
func NoBox() Box {
	return Box{Lon0: math.Inf(1), Lon1: math.Inf(-1), Lat0: math.Inf(1), Lat1: math.Inf(-1)}
}

func (b *Box) Add(lon, lat float64) {
	b.Lon0, b.Lon1 = min(b.Lon0, lon), max(b.Lon1, lon)
	b.Lat0, b.Lat1 = min(b.Lat0, lat), max(b.Lat1, lat)
}

// Grow returns the box with a margin, given in degrees of latitude, around it.
func (b Box) Grow(deg float64) Box {
	far := max(math.Abs(b.Lat0), math.Abs(b.Lat1)) + deg
	wide := deg / max(0.01, math.Cos(min(90, far)*Deg))
	return Box{b.Lon0 - wide, b.Lon1 + wide, b.Lat0 - deg, b.Lat1 + deg}
}

// MayShow reports whether a path that stays inside p could be seen in b. It
// says yes to a path wider than half the Earth, which may cross the date line.
func (b Box) MayShow(p Box) bool {
	if p.Lat1 < b.Lat0 || p.Lat0 > b.Lat1 {
		return false
	}
	if p.Lon1-p.Lon0 > 180 {
		return true
	}
	turn := math.Ceil((b.Lon0 - p.Lon1) / 360) // the first copy that is not left of b
	return p.Lon0+turn*360 <= b.Lon1
}
