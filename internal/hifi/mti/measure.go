package mti

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// measured is one detection with its random draws. It needs nothing else from
// the simulation, so that file can run much later and on another goroutine.
type measured struct {
	header  feed.Header
	d       *Dwell
	sys     *System // settings only
	mode    *Mode
	members []member // the strongest first; none for a false alarm
	note    string
	seed    uint64

	dist      float64 // true
	u, w      float64 // as measured
	surface   float64 // error of the height that the radar assumes, over its sigma
	noiseR    float64 // standard normal draws
	noiseG    float64
	rate      float64
	power     float64 // over noise, estimated, for the sigmas
	excess    float64 // the same without caution, for the file
	floor     float64 // m² that noise equals in the whole dwell
	sigmaU    float64
	sigmaW    float64
	sigmaRate float64
	cross     float64
}

// rmsAperture: a uniform aperture of length D tells an angle (or a time span T
// a frequency) to 1/(2π rms sqrt(2 SNR)), with rms = D/sqrt(12).
const rmsAperture = 0.5513 // sqrt(12)/(2π)

// measure draws the errors of one detection.
func (s *System) measure(d *Dwell, mode *Mode, c *contact, power float64) *measured {
	r, e := &s.cfg.Radar, &s.cfg.Errors
	wavelength := lightSpeed / r.Frequency
	n := s.rnd.NormFloat64
	m := &measured{d: d, sys: s, mode: mode, members: c.members, dist: c.dist,
		floor: 1 / (c.gain * c.kept), noiseR: n(), noiseG: n()}
	if len(c.members) > 0 && c.members[0].model == nil {
		m.note = "rotating_part"
	}
	// Errors come from the true strength, the stated sigmas from the measured one.
	// Those that pass the threshold are more often lucky than not, so the estimate
	// is held a little low.
	n0 := float64(s.looks[d.Mode])
	m.excess = max(1, power-n0)
	m.power = max(1, power-n0-0.7*math.Sqrt(2*power-n0))
	beam := 2 * d.uHalf / d.Beams
	info := c.angle / c.energy
	sigmas := func(energy float64) (u, w, rate float64) {
		u = min(rmsAperture*wavelength/r.Length/math.Sqrt(2*energy*info), beam/math.Sqrt(12))
		w = min(rmsAperture*wavelength/(r.Height*math.Cos(c.w))/math.Sqrt(2*energy), d.wHalf/d.Rows/math.Sqrt(3))
		return u, w, rmsAperture * wavelength / (2 * mode.CPI) / math.Sqrt(2*energy)
	}
	su, sw, sr := sigmas(max(c.energy, 1))
	du := su*n() + d.along
	m.u, m.w = c.u+du, c.w+sw*n()+d.elevation
	// Taking out the radar's own motion needs the angle, so an error of the angle
	// is one of the range rate too.
	m.rate = c.rate + sr*n() + d.truth.speed*du + e.Velocity*n()
	c.slack = c.dist * math.Hypot(sw, e.Elevation) * math.Cos(d.Grazing*geo.Deg)

	su, sw, sr = sigmas(m.power)
	m.sigmaU, m.sigmaW = math.Hypot(su, e.Along), math.Hypot(sw, e.Elevation)
	m.sigmaRate = math.Sqrt(sr*sr + e.Velocity*e.Velocity + d.truth.speed*d.truth.speed*m.sigmaU*m.sigmaU)
	// Along the arc of equal range on the ground, where squint stretches it.
	m.cross = c.dist * m.sigmaU / max(0.05, d.truth.broadside(c.u, math.Sin(d.Grazing*geo.Deg), s.cells[d.cellNum].up))
	m.surface = n()
	return m
}

// onSurface finds where a direction meets the ellipsoid raised by alt.
func onSurface(f *frame, u, w, alt float64) (geo.Vec3, bool) {
	dir := f.direction(u, w)
	a, b := geo.A+alt, geo.A*(1-geo.F)+alt
	scale := func(v geo.Vec3) geo.Vec3 { return geo.Vec3{v[0] / a, v[1] / a, v[2] / b} }
	p, q := scale(f.pos), scale(dir)
	aa, bb, cc := q.Dot(q), p.Dot(q), p.Dot(p)-1
	disc := bb*bb - aa*cc
	if disc < 0 {
		return geo.Vec3{}, false
	}
	return f.pos.Add(dir.Scale((-bb - math.Sqrt(disc)) / aa)), true
}

// locate turns range and angles into a place with its covariance.
func (m *measured) locate(rng, sigmaR float64) (feed.Position, geo.Vec3) {
	f := &m.d.told
	e := &m.sys.cfg.Errors
	p := f.pos.Add(f.direction(m.u, m.w).Scale(rng))
	if m.d.Mode == air {
		// Three measured axes at right angles: along the line of sight, along the
		// track, and in elevation.
		c := math.Sqrt(1 - m.u*m.u)
		sight := f.direction(m.u, m.w)
		along := unit(f.along.Sub(sight.Scale(m.u)))
		up := cross(sight, along)
		cov := outer(sight, sigmaR).plus(outer(along, rng*m.sigmaU/c)).plus(outer(up, rng*m.sigmaW*c))
		lon, lat, alt := geo.FromECEF(p)
		return feed.Position{Lon: lon, Lat: lat, Alt: alt, Cov: cov}, p
	}
	p = m.ground(rng)
	lon, lat, alt := geo.FromECEF(p)
	axes := geo.ENU(lon, lat)
	normal, sigma := geo.Vec3(axes[2]), e.Sea
	// The height is read at the measured place, not at the true one. What a plane
	// does not follow of the terrain in between grows with the distance.
	rough := 0.5 * m.sys.cells[m.d.cellNum].relief * math.Sqrt(m.cross/14e3)
	if !world.IsWater(lon, lat) {
		se, sn := slopes(lon, lat)
		normal = normal.Sub(geo.Vec3(axes[0]).Scale(se)).Sub(geo.Vec3(axes[1]).Scale(sn))
		sigma = math.Hypot(e.Terrain, rough)
	} else if nearShore(lon, lat, false) {
		sigma = math.Hypot(e.Sea, rough)
	}
	// How the place moves with range, angle to the track and height.
	dist, u, _ := f.look(p)
	sight := p.Sub(f.pos).Scale(1 / dist)
	inv := invert([3][3]float64{sight, f.along.Sub(sight.Scale(u)).Scale(1 / dist), normal})
	var cov covariance
	for k, s := range [3]float64{sigmaR, m.sigmaU, sigma} {
		cov = cov.plus(outer(geo.Vec3{inv[0][k], inv[1][k], inv[2][k]}, s))
	}
	return feed.Position{Lon: lon, Lat: lat, Alt: alt, Cov: cov}, p
}

// ground finds where the arc of equal range and equal angle to the track meets
// the surface as the radar knows it. In mountains there may be several places:
// it takes the one nearest to the measured elevation.
func (m *measured) ground(rng float64) geo.Vec3 {
	f, e := &m.d.told, &m.sys.cfg.Errors
	at := func(w float64) geo.Vec3 { return f.pos.Add(f.direction(m.u, w).Scale(rng)) }
	above := func(w float64) float64 {
		lon, lat, alt := geo.FromECEF(at(w))
		if world.IsWater(lon, lat) {
			return alt - world.Height(lon, lat) - e.Sea*m.surface // lakes lie higher than the sea
		}
		return alt - world.Height(lon, lat) - e.Terrain*m.surface
	}
	// Steps of about 100 m along the ground, outwards from the start.
	step := 100 * math.Sin(m.d.Grazing*geo.Deg) / rng
	lo, hi := m.w, m.w
	start := above(m.w)
	for range 2500 {
		if v := above(lo - step); (v > 0) != (start > 0) {
			lo, hi = lo-step, lo
			break
		}
		lo -= step
		if v := above(hi + step); (v > 0) != (start > 0) {
			lo, hi = hi, hi+step
			break
		}
		hi += step
	}
	low := above(lo) > 0
	for range 20 {
		if mid := (lo + hi) / 2; (above(mid) > 0) == low {
			lo = mid
		} else {
			hi = mid
		}
	}
	return at((lo + hi) / 2)
}

// slopes of the terrain to the east and to the north. They are held to what
// still faces away from a radar at steep angles.
func slopes(lon, lat float64) (east, north float64) {
	const d = 300.0 // metres
	e0, _ := geo.Step(lon, lat, d, 0)
	_, n0 := geo.Step(lon, lat, 0, d)
	hold := func(x float64) float64 { return max(-0.3, min(0.3, x)) }
	return hold((world.Height(e0, lat) - world.Height(2*lon-e0, lat)) / (2 * d)), hold((world.Height(lon, n0) - world.Height(lon, 2*lat-n0)) / (2 * d))
}

type covariance [6]float64

func outer(v geo.Vec3, s float64) covariance {
	v = v.Scale(s)
	return covariance{v[0] * v[0], v[0] * v[1], v[0] * v[2], v[1] * v[1], v[1] * v[2], v[2] * v[2]}
}

func (a covariance) plus(b covariance) covariance {
	for i := range a {
		a[i] += b[i]
	}
	return a
}

func invert(m [3][3]float64) [3][3]float64 {
	a, b, c := geo.Vec3(m[0]), geo.Vec3(m[1]), geo.Vec3(m[2])
	x, y, z := cross(b, c), cross(c, a), cross(a, b)
	k := 1 / a.Dot(x)
	return geo.Transpose([3][3]float64{x.Scale(k), y.Scale(k), z.Scale(k)})
}

// file makes the content.
func (m *measured) file() ([]byte, error) {
	r := rand.New(rand.NewPCG(m.seed, 0))
	h := m.profile(r)
	e, cfg := &m.sys.cfg.Errors, &m.sys.cfg
	res := lightSpeed / (2 * m.mode.Bandwidth)
	thermal := rmsAperture * res / math.Sqrt(2*m.power)
	fixed := math.Hypot(e.Range, e.Ephemeris)
	sigmaR := math.Sqrt(thermal*thermal + fixed*fixed + h.offSigma*h.offSigma)
	rng := m.dist + h.offset + m.d.biasRange + thermal*m.noiseR

	p, at := m.locate(rng, sigmaR)
	round(&p)
	// The platform's place error enters by the geometry, so it is not in rng.
	cov := p.ENU()
	d := m.d.told.pos.Sub(at)
	axes := geo.ENU(p.Lon, p.Lat)
	v := d.Scale(1 / d.Norm()).Mul(&axes)
	bearing := math.Atan2(v[0], v[1])
	// The spread along the ground, across the line of sight.
	ce, cn := math.Cos(bearing), -math.Sin(bearing)
	acrossGround := math.Sqrt(ce*ce*cov[0] + 2*ce*cn*cov[1] + cn*cn*cov[3])

	o := feed.Detection{Header: m.header, Mode: modeNames[m.d.Mode], Dwell: m.d.ID, Position: p,
		Platform: feed.Platform{Pos: m.d.told.pos, Vel: m.d.told.vel},
		Range:    rng, RangeSigma: sigmaR, CrossSigma: acrossGround, RangeRate: m.rate, RateSigma: m.sigmaRate,
		SNR: db(m.excess), Grazing: math.Asin(v[2]) / geo.Deg, LookBearing: math.Mod(bearing/geo.Deg+360, 360),
		Frequency: cfg.Radar.Frequency, Polarization: m.mode.Pol, DwellSeconds: m.mode.Dwell(), FalseAlarmPFA: m.mode.PFA,
		HRR: h.HRR}
	gain := m.d.biasGain + e.GainTarget*m.noiseG
	o.RCS = db(h.rcs) + gain
	o.RCSSigma = math.Sqrt(e.Gain*e.Gain + e.GainTarget*e.GainTarget + h.rcsSigma*h.rcsSigma)
	for i := range o.HRR.Profile {
		o.HRR.Profile[i] += float32(gain)
	}
	return encode(&o), nil
}
