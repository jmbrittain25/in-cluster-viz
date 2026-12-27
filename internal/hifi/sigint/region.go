package sigint

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// cone cuts the ellipsoid with a cone of a half-angle in degrees around an axis
// from a satellite and gives the outline as lon, lat; nil if it reaches past the
// edge of the Earth.
func cone(sat, axis geo.Vec3, half float64, n int) [][2]float64 {
	axis = axis.Scale(1 / axis.Norm())
	side := geo.Vec3{-axis[1], axis[0], 0}
	if side.Norm() < 1e-6 {
		side = geo.Vec3{1, 0, 0}
	}
	side = side.Scale(1 / side.Norm())
	up := geo.Vec3{axis[1]*side[2] - axis[2]*side[1], axis[2]*side[0] - axis[0]*side[2], axis[0]*side[1] - axis[1]*side[0]}
	sh, ch := math.Sincos(half * geo.Deg)
	out := make([][2]float64, 0, n)
	for i := range n {
		s, c := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		p, ok := hit(sat, axis.Scale(ch).Add(side.Scale(sh*c)).Add(up.Scale(sh*s)))
		if !ok {
			return nil
		}
		lon, lat, _ := geo.FromECEF(p)
		out = append(out, [2]float64{round(lon, 3), round(lat, 3)})
	}
	return out
}

// hit finds where a ray first meets the ellipsoid.
func hit(from, dir geo.Vec3) (geo.Vec3, bool) {
	const k = 1 / (1 - geo.F)
	a, d := geo.Vec3{from[0], from[1], from[2] * k}, geo.Vec3{dir[0], dir[1], dir[2] * k}
	qa, qb, qc := d.Dot(d), a.Dot(d), a.Dot(a)-geo.A*geo.A
	disc := qb*qb - qa*qc
	if disc < 0 {
		return geo.Vec3{}, false
	}
	t := (-qb - math.Sqrt(disc)) / qa
	return from.Add(dir.Scale(t)), t > 0
}

// down is the direction to the centre of the Earth.
func down(sat geo.Vec3) geo.Vec3 { return sat.Scale(-1 / sat.Norm()) }

// lineOut is a line of bearing from below a satellite out to a distance in metres.
func lineOut(lon, lat, azimuth, far float64) [][2]float64 {
	const n = 9
	out := make([][2]float64, n)
	for i := range n {
		x, y, _ := geo.GreatCircle(lon, lat, azimuth*geo.Deg, far*float64(i)/(n-1))
		out[i] = [2]float64{round(x, 4), round(y, 4)}
	}
	return out
}
