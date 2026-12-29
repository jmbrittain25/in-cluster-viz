// Package space holds the satellites of the simulation and the geometry between
// them and the ground.
package space

import (
	"fmt"
	"math"
	"time"

	"github.com/akhenakh/sgp4"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
)

const (
	mu = 3.986004418e14
	// OrbitEvery is how often new elements are published. The simulated
	// satellites follow the newest ones.
	OrbitEvery = 6 * time.Hour
)

// Satellite moves by SGP4 from mean elements that are renewed every OrbitEvery.
type Satellite struct {
	Name string
	// HalfFOV is the half-angle, from straight down, of the cone the sensor can
	// use. The map draws it.
	HalfFOV float64
	el      *orbit.Elements
}

// Shell describes a Walker pattern: Total satellites over Planes planes.
type Shell struct {
	Prefix      string  `yaml:"prefix"`
	Total       int     `yaml:"total"`
	Planes      int     `yaml:"planes"`
	Phasing     float64 `yaml:"phasing"`
	Inclination float64 `yaml:"inclination_deg"`
	AltitudeKm  float64 `yaml:"altitude_km"`
	HalfFOV     float64 `yaml:"half_fov_deg"`
	RAAN        float64 `yaml:"raan_deg"`    // of the first plane
	Anomaly     float64 `yaml:"anomaly_deg"` // of the first satellite
}

// Make returns the satellites of a pattern with elements at epoch. first is the
// catalogue number of the first one, and must leave room for all.
func (p Shell) Make(epoch time.Time, first int) ([]*Satellite, error) {
	if p.Planes < 1 || p.Total%p.Planes != 0 {
		return nil, fmt.Errorf("%s: %d satellites do not divide over %d planes", p.Prefix, p.Total, p.Planes)
	}
	out := make([]*Satellite, 0, p.Total)
	per := p.Total / p.Planes
	a := geo.A + p.AltitudeKm*1000
	for i := range p.Total {
		plane, slot := i/per, i%per
		o := sgp4.OMM{ObjectName: fmt.Sprintf("%s-%02d", p.Prefix, i+1), ObjectID: fmt.Sprintf("2026-%03dA", first%1000), NoradCatID: first + i,
			ClassificationType: "U", Inclination: p.Inclination, Eccentricity: 0.0005, ArgOfPericenter: 90,
			RAOfAscNode: math.Mod(p.RAAN+float64(plane)*360/float64(p.Planes), 360),
			MeanAnomaly: math.Mod(p.Anomaly+float64(slot)*360/float64(per)+float64(plane)*p.Phasing*360/float64(p.Total), 360),
			MeanMotion:  math.Sqrt(mu/(a*a*a)) * 86400 / (2 * math.Pi), ElementSetNo: 1,
			EpochStr: epoch.UTC().Format("2006-01-02T15:04:05.000000")}
		el, err := orbit.FromOMM(o, epoch)
		if err != nil {
			return nil, err
		}
		out = append(out, &Satellite{Name: o.ObjectName, HalfFOV: p.HalfFOV, el: el})
	}
	return out, nil
}

// Renew gives the satellite elements at a new epoch, moved on by the main drifts.
func (s *Satellite) Renew(epoch time.Time) error {
	if !epoch.After(s.el.Epoch) {
		return nil
	}
	o := s.el.OMM
	dt := epoch.Sub(s.el.Epoch).Seconds()
	n := o.MeanMotion * 2 * math.Pi / 86400
	a := math.Cbrt(mu / (n * n))
	ci := math.Cos(o.Inclination * geo.Deg)
	p := a * (1 - o.Eccentricity*o.Eccentricity)
	k := 1.5 * 1.08262998905e-3 * (6378135.0 / p) * (6378135.0 / p) * n
	norm := func(d float64) float64 { return math.Mod(math.Mod(d, 360)+360, 360) }
	o.RAOfAscNode = norm(o.RAOfAscNode - k*ci*dt/geo.Deg)
	o.ArgOfPericenter = norm(o.ArgOfPericenter + k*(2-2.5*(1-ci*ci))*dt/geo.Deg)
	o.MeanAnomaly = norm(o.MeanAnomaly + n*dt/geo.Deg)
	o.EpochStr = epoch.UTC().Format("2006-01-02T15:04:05.000000")
	o.ElementSetNo++
	el, err := orbit.FromOMM(o, epoch)
	if err == nil {
		s.el = el
	}
	return err
}

// OMM returns the elements as published.
func (s *Satellite) OMM() sgp4.OMM { return s.el.OMM }

// At returns the Earth-fixed position and velocity.
func (s *Satellite) At(t time.Time) (pos, vel geo.Vec3) {
	p, err := s.el.ECEF(t)
	if err != nil {
		return geo.Vec3{0, 0, 1}, geo.Vec3{}
	}
	const h = 100 * time.Millisecond
	a, e1 := s.el.ECEF(t.Add(-h))
	b, e2 := s.el.ECEF(t.Add(h))
	if e1 != nil || e2 != nil {
		return p, geo.Vec3{}
	}
	return p, b.Sub(a).Scale(1 / (2 * h.Seconds()))
}

// Elevation of a sensor above the horizon at a place, in degrees, with the
// bearing to it and the distance in metres.
func Elevation(target, sensor geo.Vec3) (el, bearing, dist float64) {
	lon, lat, _ := geo.FromECEF(target)
	r := geo.ENU(lon, lat)
	d := sensor.Sub(target)
	dist = d.Norm()
	v := d.Scale(1 / dist).Mul(&r)
	b := math.Atan2(v[0], v[1]) / geo.Deg
	return math.Asin(max(-1, min(1, v[2]))) / geo.Deg, math.Mod(b+360, 360), dist
}

// OffNadir is the angle at the sensor between straight down and the target, in degrees.
func OffNadir(target, sensor geo.Vec3) float64 {
	lon, lat, _ := geo.FromECEF(sensor)
	up := geo.ENU(lon, lat)[2]
	d := target.Sub(sensor)
	return math.Acos(max(-1, min(1, -d.Dot(geo.Vec3(up))/d.Norm()))) / geo.Deg
}

// Sun gives its elevation and bearing at a place, in degrees, to about 0.02.
func Sun(lon, lat float64, t time.Time) (el, bearing float64) {
	d := float64(t.UnixMilli())/86400e3 + 2440587.5 - 2451545.0
	g := (357.529 + 0.98560028*d) * geo.Deg
	q := 280.459 + 0.98564736*d
	l := (q + 1.915*math.Sin(g) + 0.020*math.Sin(2*g)) * geo.Deg
	e := (23.439 - 0.00000036*d) * geo.Deg
	ra := math.Atan2(math.Cos(e)*math.Sin(l), math.Cos(l))
	dec := math.Asin(math.Sin(e) * math.Sin(l))
	gmst := math.Mod(280.46061837+360.98564736629*d, 360) * geo.Deg
	h := gmst + lon*geo.Deg - ra
	sl, cl := math.Sincos(lat * geo.Deg)
	el = math.Asin(sl*math.Sin(dec) + cl*math.Cos(dec)*math.Cos(h))
	az := math.Atan2(-math.Sin(h)*math.Cos(dec), math.Sin(dec)*cl-math.Cos(dec)*math.Cos(h)*sl)
	return el / geo.Deg, math.Mod(az/geo.Deg+360, 360)
}
