// Package geo holds the coordinate maths shared by the map, the trackers and the
// simulator: WGS84 conversions, local east-north-up frames, web-mercator
// integer coordinates, covariance rotation and ellipse extraction.
package geo

import "math"

const (
	A  = 6378137.0
	F  = 1 / 298.257223563
	E2 = F * (2 - F)

	Deg = math.Pi / 180

	// MaxMercLat is where web mercator becomes square.
	MaxMercLat = 85.0511287798066
)

type Vec3 [3]float64

func (a Vec3) Sub(b Vec3) Vec3      { return Vec3{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a Vec3) Add(b Vec3) Vec3      { return Vec3{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a Vec3) Scale(s float64) Vec3 { return Vec3{a[0] * s, a[1] * s, a[2] * s} }
func (a Vec3) Dot(b Vec3) float64   { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a Vec3) Norm() float64        { return math.Sqrt(a.Dot(a)) }
func (a Vec3) Mul(m *[3][3]float64) Vec3 {
	return Vec3{
		m[0][0]*a[0] + m[0][1]*a[1] + m[0][2]*a[2],
		m[1][0]*a[0] + m[1][1]*a[1] + m[1][2]*a[2],
		m[2][0]*a[0] + m[2][1]*a[1] + m[2][2]*a[2],
	}
}

// ToECEF converts geodetic degrees and metres to Earth-fixed metres.
func ToECEF(lon, lat, alt float64) Vec3 {
	sl, cl := math.Sincos(lat * Deg)
	so, co := math.Sincos(lon * Deg)
	n := A / math.Sqrt(1-E2*sl*sl)
	return Vec3{(n + alt) * cl * co, (n + alt) * cl * so, (n*(1-E2) + alt) * sl}
}

// FromECEF converts Earth-fixed metres to geodetic degrees and metres
// (Bowring's method, sub-millimetre for the altitudes used here).
func FromECEF(p Vec3) (lon, lat, alt float64) {
	const b = A * (1 - F)
	const ep2 = (A*A - b*b) / (b * b)
	r := math.Hypot(p[0], p[1])
	if r < 1e-6 {
		return 0, math.Copysign(90, p[2]), math.Abs(p[2]) - b
	}
	st, ct := math.Sincos(math.Atan2(p[2]*A, r*b))
	la := math.Atan2(p[2]+ep2*b*st*st*st, r-E2*A*ct*ct*ct)
	s, c := math.Sincos(la)
	n := A / math.Sqrt(1-E2*s*s)
	return math.Atan2(p[1], p[0]) / Deg, la / Deg, r*c + p[2]*s - A*A/n
}

// ENU returns the rotation from Earth-fixed axes to local east, north, up.
func ENU(lon, lat float64) [3][3]float64 {
	sl, cl := math.Sincos(lat * Deg)
	so, co := math.Sincos(lon * Deg)
	return [3][3]float64{
		{-so, co, 0},
		{-sl * co, -sl * so, cl},
		{cl * co, cl * so, sl},
	}
}

// Transpose returns the inverse of a rotation.
func Transpose(m [3][3]float64) [3][3]float64 {
	return [3][3]float64{
		{m[0][0], m[1][0], m[2][0]},
		{m[0][1], m[1][1], m[2][1]},
		{m[0][2], m[1][2], m[2][2]},
	}
}

// Cov3 is a symmetric 3x3 matrix: xx, xy, xz, yy, yz, zz.
type Cov3 [6]float64

// Rotate returns R C Rᵀ.
func (c Cov3) Rotate(r *[3][3]float64) Cov3 {
	m := [3][3]float64{{c[0], c[1], c[2]}, {c[1], c[3], c[4]}, {c[2], c[4], c[5]}}
	var t [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			t[i][j] = r[i][0]*m[0][j] + r[i][1]*m[1][j] + r[i][2]*m[2][j]
		}
	}
	q := func(i, j int) float64 { return t[i][0]*r[j][0] + t[i][1]*r[j][1] + t[i][2]*r[j][2] }
	return Cov3{q(0, 0), q(0, 1), q(0, 2), q(1, 1), q(1, 2), q(2, 2)}
}

// Ellipse returns the one-sigma semi-axes of a 2D covariance and the angle of
// the major axis in radians, anticlockwise from east.
func Ellipse(ee, en, nn float64) (major, minor, angle float64) {
	mid := (ee + nn) / 2
	d := math.Hypot((ee-nn)/2, en)
	return math.Sqrt(math.Max(mid+d, 0)), math.Sqrt(math.Max(mid-d, 0)), 0.5 * math.Atan2(2*en, ee-nn)
}

// Scale2D is how many sigmas hold probability p in two dimensions.
func Scale2D(p float64) float64 { return math.Sqrt(-2 * math.Log(1-p)) }

// Scale1D is how many sigmas either side hold probability p in one dimension.
func Scale1D(p float64) float64 { return math.Sqrt2 * math.Erfinv(p) }

// Step moves a geodetic point by a local displacement in metres. It is meant
// for short steps; use GreatCircle for long ones.
func Step(lon, lat, east, north float64) (float64, float64) {
	s, c := math.Sincos(lat * Deg)
	w := math.Sqrt(1 - E2*s*s)
	m := A * (1 - E2) / (w * w * w)
	n := A / w
	lat += north / m / Deg
	if c < 1e-3 {
		c = 1e-3
	}
	return WrapLon(lon + east/(n*c)/Deg), math.Max(-89.9, math.Min(89.9, lat))
}

// Offset is the inverse of Step: local metres from point 1 to point 2.
func Offset(lon1, lat1, lon2, lat2 float64) (east, north float64) {
	s, c := math.Sincos(lat1 * Deg)
	w := math.Sqrt(1 - E2*s*s)
	m := A * (1 - E2) / (w * w * w)
	n := A / w
	return WrapLon(lon2-lon1) * Deg * n * c, (lat2 - lat1) * Deg * m
}

const meanR = 6371008.8

// GreatCircle moves a point along a great circle. bearing is radians clockwise
// from north. It returns the new point and the bearing on arrival.
func GreatCircle(lon, lat, bearing, dist float64) (lon2, lat2, bearing2 float64) {
	d := dist / meanR
	sd, cd := math.Sincos(d)
	s1, c1 := math.Sincos(lat * Deg)
	sb, cb := math.Sincos(bearing)
	s2 := s1*cd + c1*sd*cb
	la2 := math.Asin(math.Max(-1, math.Min(1, s2)))
	dl := math.Atan2(sb*sd*c1, cd-s1*s2)
	b2 := math.Atan2(sb*c1, c1*cd*cb-s1*sd)
	return WrapLon(lon + dl/Deg), la2 / Deg, b2
}

// Bearing is the initial great-circle bearing in radians from north.
func Bearing(lon1, lat1, lon2, lat2 float64) float64 {
	s1, c1 := math.Sincos(lat1 * Deg)
	s2, c2 := math.Sincos(lat2 * Deg)
	sd, cd := math.Sincos((lon2 - lon1) * Deg)
	return math.Atan2(sd*c2, c1*s2-s1*c2*cd)
}

// Distance is the great-circle distance in metres.
func Distance(lon1, lat1, lon2, lat2 float64) float64 {
	sa := math.Sin((lat2 - lat1) * Deg / 2)
	so := math.Sin((lon2 - lon1) * Deg / 2)
	h := sa*sa + math.Cos(lat1*Deg)*math.Cos(lat2*Deg)*so*so
	return 2 * meanR * math.Asin(math.Min(1, math.Sqrt(h)))
}

// WrapLon brings a longitude into [-180, 180).
func WrapLon(l float64) float64 {
	if l >= -180 && l < 180 {
		return l
	}
	l = math.Mod(l+180, 360)
	if l < 0 {
		l += 360
	}
	return l - 180
}

// MercX and MercY map degrees to the unit square, with y growing southwards.
func MercX(lon float64) float64 { return lon/360 + 0.5 }

func MercY(lat float64) float64 {
	lat = math.Max(-MaxMercLat, math.Min(MaxMercLat, lat))
	return 0.5 - math.Asinh(math.Tan(lat*Deg))/(2*math.Pi)
}

func MercLon(x float64) float64 { return (x - 0.5) * 360 }
func MercLat(y float64) float64 { return math.Atan(math.Sinh((0.5-y)*2*math.Pi)) / Deg }

// FootprintAngle is the Earth-centre half angle (radians) of the circle seen by
// a nadir-pointing sensor with the given half field of view. Beyond the horizon
// the footprint is the horizon circle.
func FootprintAngle(altM, halfFOVdeg float64) float64 {
	r := (meanR + altM) / meanR
	s := r * math.Sin(halfFOVdeg*Deg)
	if s >= 1 || halfFOVdeg >= 90 {
		return math.Acos(1 / r)
	}
	return math.Asin(s) - halfFOVdeg*Deg
}
