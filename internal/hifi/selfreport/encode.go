package selfreport

import (
	"math"
	"math/rand/v2"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// round gives the nearest whole number of steps.
func round(x, step float64) float64 { return math.Round(x/step) * step }

// decimals rounds away the dust of floating point, for short files.
func decimals(x float64, n int) float64 {
	k := math.Pow10(n)
	return math.Round(x*k) / k
}

func compass(deg float64) float64 { return math.Mod(math.Mod(deg, 360)+360, 360) }

// fix moves the GNSS error on to a moment. Most of it is slow (ionosphere,
// orbits, reflections: about 15 minutes), the rest new each time. The result is
// in units of sigma, for east, north and up.
func (r *reporter) fix(t float64, n *rand.Rand) [3]float64 {
	const slow = 0.7 // part of the variance
	k := math.Exp(-max(0, t-r.gnssAt) / 900)
	r.gnssAt = max(t, r.gnssAt)
	var o [3]float64
	for i := range o {
		r.gnss[i] = k*r.gnss[i] + math.Sqrt(1-k*k)*n.NormFloat64()
		o[i] = math.Sqrt(slow)*r.gnss[i] + math.Sqrt(1-slow)*n.NormFloat64()
	}
	return o
}

// encode makes the report of a moment, with the steps of the real formats.
func (s *System) encode(r *reporter, st *world.State, t float64) (feed.Report, string) {
	n := s.rng
	er := r.fix(t, n)
	rep := feed.Report{System: r.Policy.System, Address: r.e.Address, Callsign: r.e.Callsign, Name: r.e.Name, Type: r.kind, Domain: st.Domain.String()}
	east, north := er[0]*r.sigma, er[1]*r.sigma
	// The position is some time older or newer than the message says: up to half
	// of the UTC second in AIS, some tenths of a second in aircraft.
	late, lateSigma := n.Float64()-0.5, math.Sqrt(1.0/12)
	if r.Policy.System == ADSB {
		lateSigma = 0.1
		late = n.NormFloat64() * lateSigma
	}
	east, north = east+st.VE*late, north+st.VN*late
	var cov geo.Cov3 // ee en eu nn nu uu
	cov[0] = r.sigma*r.sigma + st.VE*st.VE*lateSigma*lateSigma
	cov[1] = st.VE * st.VN * lateSigma * lateSigma
	cov[3] = r.sigma*r.sigma + st.VN*st.VN*lateSigma*lateSigma
	ve, vn, vu := st.VE+0.07*n.NormFloat64(), st.VN+0.07*n.NormFloat64(), st.VU+0.15*n.NormFloat64()
	speed, course := math.Hypot(ve, vn), math.Atan2(ve, vn)/geo.Deg
	note := ""
	var lon, lat, alt float64
	switch r.Policy.System {
	case AIS:
		note = s.ais(r, st, t, &rep, &cov, &east, &north, course)
		lon, lat = geo.Step(st.Lon, st.Lat, east, north)
		// 1/10,000 minute: 0.19 m of latitude.
		lon, lat = decimals(round(lon, 1.0/600000), 7), decimals(round(lat, 1.0/600000), 7)
		cov[5] = 1 // on the water: waves and tide
		rep.Speed, rep.Course = decimals(min(102.2, round(speed/knot, 0.1))*knot, 3), decimals(compass(round(course, 0.1)), 1)
	case ADSB:
		lon, lat = geo.Step(st.Lon, st.Lat, east, north)
		surface := st.Domain != wire.Air
		lon, lat = cpr(lon, lat, r.odd, surface)
		r.odd = !r.odd
		if surface {
			// Surface messages carry no height; the airfield's is known.
			alt, cov[5] = math.Round(st.Alt+3*n.NormFloat64()), 9.1
			h := compass(round(st.Heading/geo.Deg+n.NormFloat64(), 360.0/128))
			rep.Heading, rep.Status = &h, "on ground"
			cov[0], cov[3] = cov[0]+1.3*1.3/12, cov[3]+1.3*1.3/12
		} else {
			alt, cov[5] = s.altitude(r, st, t, er[2], &rep)
			cov[0], cov[3] = cov[0]+5.1*5.1/12, cov[3]+5.1*5.1/12
			rep.Status = "airborne"
		}
		// Velocity comes as whole knots east and north, climb in 64 ft/min.
		ve, vn = round(ve, knot), round(vn, knot)
		rep.Speed, rep.Course = decimals(math.Hypot(ve, vn), 3), decimals(compass(math.Atan2(ve, vn)/geo.Deg), 2)
		rep.Climb = decimals(round(vu, 64*0.3048/60), 3)
		rep.Name = "" // ADS-B has only the callsign
	default: // fleet: 1e-5 degrees, whole km/h and degrees
		lon, lat = geo.Step(st.Lon, st.Lat, east, north)
		lon, lat = decimals(lon, 5), decimals(lat, 5)
		cov[0], cov[3] = cov[0]+0.1, cov[3]+0.1
		up := 1.7 * r.sigma
		alt, cov[5] = math.Round(st.Alt+er[2]*up), up*up+1.0/12
		rep.Speed, rep.Course = decimals(math.Round(speed*3.6)/3.6, 3), compass(math.Round(course))
		rep.Status = "ignition on"
		if st.Speed() < 0.3 && st.Phase != "stopped" && st.Phase != "halted" {
			rep.Status = "ignition off"
		}
	}
	rep.Position = feed.FromENU(lon, lat, alt, cov)
	return rep, note
}

// ais fills in what AIS adds. The transmitter reports the place of its antenna;
// the provider moves that to the middle of the ship by the entered dimensions
// and the heading, so that a report means the same point as other sensors do.
func (s *System) ais(r *reporter, st *world.State, t float64, rep *feed.Report, cov *geo.Cov3, east, north *float64, course float64) (note string) {
	n := s.rng
	arm := func(a [2]float64, deg float64) (e, n float64) {
		sh, ch := math.Sincos(deg * geo.Deg)
		return a[0]*sh + a[1]*ch, a[0]*ch - a[1]*sh
	}
	e, no := arm(r.antenna, st.Heading/geo.Deg)
	*east, *north = *east+e, *north+no
	long := math.Hypot(r.stated[0], r.stated[1])
	sigma := 0.0 // of the direction used, degrees
	used := 0.0
	switch {
	case r.hasHeading:
		h := compass(math.Round(st.Heading/geo.Deg + r.headingBias + 0.3*n.NormFloat64()))
		rep.Heading, used, sigma = &h, h, 0.8
	case st.Speed() > 1:
		used, sigma = course, 5 // wind and current set ships off their heading
	}
	if sigma > 0 {
		e, no = arm(r.stated, used)
		*east, *north = *east-e, *north-no
		// The error lies across the line from the middle to the antenna.
		k := sigma * geo.Deg
		cov[0], cov[1], cov[3] = cov[0]+k*k*no*no+0.17, cov[1]-k*k*e*no, cov[3]+k*k*e*e+0.17
	} else {
		// At rest without a compass: the middle lies anywhere around the antenna.
		cov[0], cov[3] = cov[0]+long*long/2, cov[3]+long*long/2
	}
	if !r.ClassB {
		r.watch(st, t)
		rep.Status = r.status
		if r.status != r.truly {
			note = "status_wrong"
		}
	}
	// Six-bit text: capitals, 20 for the name and 7 for the callsign.
	rep.Name, rep.Callsign = ascii(rep.Name, 20), ascii(rep.Callsign, 7)
	rep.Length, rep.Beam = r.length, r.beam
	if r.noStatic {
		rep.Name, rep.Callsign, rep.Type, rep.Length, rep.Beam = "", "", "", 0, 0
	}
	return note
}

func ascii(s string, n int) string {
	s = strings.Map(func(c rune) rune {
		if c >= ' ' && c < '`' {
			return c
		}
		return -1
	}, strings.ToUpper(s))
	return strings.TrimSpace(s[:min(n, len(s))])
}

// atmosphere is how far the pressure lies from the standard one, slowly
// changing over the region and the days.
type atmosphere struct{ a, b, c, d float64 }

func newAtmosphere(r *rand.Rand) atmosphere {
	p := func() float64 { return r.Float64() * 2 * math.Pi }
	return atmosphere{p(), p(), p(), p()}
}

// at gives the sea level pressure in hPa and the warmth against the standard in
// kelvin. About 1018 hPa is usual there in winter.
func (a atmosphere) at(lon, lat, t float64) (qnh, warm float64) {
	day := t / 86400
	qnh = 1018 + 4*math.Sin(lon/4+day*1.3+a.a) + 3*math.Sin(lat/3-day*2.1+a.b)
	return qnh, 1 + 4*math.Sin(lat/4+day+a.c) + 2*math.Sin(lon/5-day*1.7+a.d)
}

// pressureAltitude is what an altimeter set to 1013.25 hPa shows at a height:
// 8.3 m a hPa near the sea, and 4 % too little for each 10 K too warm.
func (a atmosphere) pressureAltitude(lon, lat, alt, t float64) float64 {
	qnh, warm := a.at(lon, lat, t)
	return (alt - 8.3*(qnh-1013.25)) / (1 + warm/(288.15-0.00325*min(alt, 11000)))
}

const feet25 = 25 * 0.3048

// altitude of an aircraft in the air and its variance. Most send the GNSS height
// as a difference to the pressure altitude, too; without it the pressure
// altitude has to do, wrong by up to hundreds of metres.
func (s *System) altitude(r *reporter, st *world.State, t, er float64, rep *feed.Report) (alt, variance float64) {
	baro := round(s.air.pressureAltitude(st.Lon, st.Lat, st.Alt, t)+4*s.rng.NormFloat64(), feet25)
	rep.PressureAlt = decimals(baro, 1)
	if !r.geometric {
		rep.AltSource = "barometric"
		return decimals(baro, 1), 60*60 + 0.014*0.014*st.Alt*st.Alt
	}
	rep.AltSource = "geometric"
	up := 1.7 * r.sigma
	return decimals(baro+round(st.Alt+er*up-baro, feet25), 1), up*up + feet25*feet25/12
}

// cpr gives the place as a receiver decodes it from a compact position report
// (RTCA DO-260B, 2.2.3.2.3): 17 bits within zones of 6 degrees in the air (5 m)
// and of 1.5 degrees on the surface (1.3 m).
func cpr(lon, lat float64, odd, surface bool) (float64, float64) {
	i, span := 0.0, 360.0
	if odd {
		i = 1
	}
	if surface {
		span = 90
	}
	const steps = 1 << 17
	snap := func(x, zone float64) float64 {
		k := math.Floor(x / zone)
		return zone * (k + math.Floor(steps*(x/zone-k)+0.5)/steps)
	}
	rlat := snap(lat, span/(60-i))
	return snap(lon, span/max(1, zonesOfLongitude(rlat)-i)), rlat
}

// zonesOfLongitude is the number NL of the standard.
func zonesOfLongitude(lat float64) float64 {
	a := math.Abs(lat)
	if a >= 87 {
		return 1
	}
	c := math.Cos(a * geo.Deg)
	return math.Floor(2 * math.Pi / math.Acos(1-(1-math.Cos(math.Pi/30))/(c*c)))
}
