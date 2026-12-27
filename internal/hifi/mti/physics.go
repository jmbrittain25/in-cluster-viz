package mti

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

const (
	lightSpeed = 299792458.0
	boltzmann  = 1.380649e-23
	halfPower  = 0.886 // beamwidth of a uniform aperture, in wavelengths over length
)

func db(x float64) float64   { return 10 * math.Log10(x) }
func undB(x float64) float64 { return math.Pow(10, x/10) }

// frame holds the axes of the antenna: along the velocity over ground, to the
// right of it, and down.
type frame struct {
	pos, vel           geo.Vec3
	along, right, down geo.Vec3
	speed              float64
}

func newFrame(pos, vel geo.Vec3) frame {
	f := frame{pos: pos, vel: vel, speed: vel.Norm()}
	f.along = vel.Scale(1 / f.speed)
	lon, lat, _ := geo.FromECEF(pos)
	up := geo.Vec3(geo.ENU(lon, lat)[2])
	f.right = unit(cross(f.along, up))
	f.down = cross(f.along, f.right)
	return f
}

// broadside is the share of the velocity that lies along the ground across the
// line of sight to a place with the given vertical: 1 when looking square to the
// track, 0 straight ahead, where range and angle to the track no longer cross.
// The Earth's curve makes it less than the angle at the radar suggests.
func (f *frame) broadside(u, sinGrazing float64, up geo.Vec3) float64 {
	rise := f.along.Dot(up)
	ahead := (u + sinGrazing*rise) / math.Sqrt(1-sinGrazing*sinGrazing)
	return math.Sqrt(max(0, 1-rise*rise-ahead*ahead))
}

func cross(a, b geo.Vec3) geo.Vec3 {
	return geo.Vec3{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func unit(a geo.Vec3) geo.Vec3 { return a.Scale(1 / a.Norm()) }

// look gives a place in the coordinates in which an array measures: distance,
// the cosine of the angle to the velocity (u), and the turn around the velocity
// from straight down to the right (w, radians). The Doppler shift of ground
// that stands still depends on u only.
func (f *frame) look(p geo.Vec3) (dist, u, w float64) {
	d := p.Sub(f.pos)
	dist = d.Norm()
	return dist, d.Dot(f.along) / dist, math.Atan2(d.Dot(f.right), d.Dot(f.down))
}

// direction is the inverse of look.
func (f *frame) direction(u, w float64) geo.Vec3 {
	c := math.Sqrt(max(0, 1-u*u))
	s, k := math.Sincos(w)
	return f.along.Scale(u).Add(f.right.Scale(c * s)).Add(f.down.Scale(c * k))
}

// attenuation is the loss on the way there and back, as a factor below one.
// Clear air: about 0.05 dB straight up at 10 GHz. Rain: ITU-R P.838-3 at 10 GHz,
// horizontal polarisation, below a melting layer at 3 km and in cells of at
// most 25 km.
func attenuation(grazing, rain float64) float64 {
	s := math.Sin(grazing * geo.Deg)
	one := 0.05 / s
	if rain > 0 {
		one += 0.01217 * math.Pow(rain, 1.2571) * min(3/s, 25)
	}
	return undB(-2 * one)
}

// seaClutter is the reflectivity of the sea in m² for each m²: the NRL model
// (Gregers-Hansen and Mital, NRL/MR/5310--12-9346, 2012), fitted to Nathanson's
// tables. It is made for grazing angles to 60 degrees and sea states to 6.
func seaClutter(grazing, seaState, freqGHz float64, pol string) float64 {
	c := [5]float64{-73.0, 20.78, 7.351, 25.65, 0.0054}
	if pol == "VV" {
		c = [5]float64{-50.79, 25.93, 0.7093, 21.58, 0.00211}
	}
	g, s := max(0.1, min(60, grazing)), max(0, min(6, seaState))
	return undB(c[0] + c[1]*math.Log10(math.Sin(g*geo.Deg)) + (27.5+c[2]*g)*math.Log10(freqGHz)/(1+0.95*g) +
		c[3]*math.Pow(1+s, 1/(2+0.085*g+0.033*s)) + c[4]*g*g)
}

// landClutter follows the constant-gamma law. Gamma at X-band goes from about
// -15 dB for flat open land to -5 dB for mountains (Nathanson; Long).
func landClutter(grazing, relief float64) float64 {
	return undB(min(-5, -15+relief/40)) * math.Sin(grazing*geo.Deg)
}

// sinc is sin(x)/x.
func sinc(x float64) float64 {
	if math.Abs(x) < 1e-6 {
		return 1
	}
	return math.Sin(x) / x
}

// clutter is what competes with a target in one look of a dwell.
type clutter struct {
	cnr    float64 // clutter to noise in one look, before any cancelling
	spread float64 // m/s, of the clutter's own motion
	noise  float64 // power that does not cancel because channels differ
}

// notch says what clutter leaves of a target in one coherent interval, by
// space-time adaptive processing with the whole antenna.
//
// Ground that moves past at the target's Doppler shift lies at an angle that
// differs by du = v / platform speed. In each Doppler bin the clutter so comes
// from one direction, and the best filter against one interferer of strength c
// leaves a share 1 - w g² of the signal, with w = c/(1+c) and g the response of
// the aperture at du (Ward, MIT Lincoln Laboratory TR-1015, 1994). kept is that
// share over the rise in noise from clutter that does not cancel. info is the
// share of kept that still tells the angle: with v unknown too, a small angle
// error looks like a small change of the clutter (the Cramér-Rao bound for a
// uniform aperture with one interferer of known covariance).
func (r *Radar) notch(v, prf, speed float64, c clutter) (kept, info float64) {
	wavelength := lightSpeed / r.Frequency
	blind := wavelength * prf / 2
	v -= math.Round(v/blind) * blind
	half := math.Pi * r.Length * v / (speed * wavelength)
	g := sinc(half)
	w := c.cnr / (1 + c.cnr)
	left := 1 - w*g*g
	phi := 2 * half
	s := phi / 12
	if math.Abs(phi) > 1e-2 {
		s = 2*math.Sin(half)/(phi*phi) - math.Cos(half)/phi
	}
	info = max(0, min(1, 1-12*w*s*s/left))
	// The clutter's own motion spreads it over angles that one null does not hold.
	x := math.Pi * r.Length * c.spread / (speed * wavelength)
	residue := c.cnr * (min(1, x*x/3) + c.noise) * max(g*g, 1e-3)
	return left / (1 + residue), info
}

// upperGamma is the chance that the sum of n unit exponential values exceeds t.
func upperGamma(n int, t float64) float64 {
	term, sum := 1.0, 1.0
	for k := 1; k < n; k++ {
		term *= t / float64(k)
		sum += term
	}
	return math.Exp(math.Log(sum) - t)
}

// threshold for the summed power of n looks at unit noise.
func threshold(n int, pfa float64) float64 {
	lo, hi := 0.0, float64(n)+200
	for range 60 {
		if mid := (lo + hi) / 2; upperGamma(n, mid) > pfa {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

// gamma draws the sum of n unit exponential values (Marsaglia and Tsang, 2000).
func gamma(r *rand.Rand, n int) float64 {
	if n < 1 {
		return 0
	}
	d := float64(n) - 1.0/3
	c := 1 / math.Sqrt(9*d)
	for {
		x := r.NormFloat64()
		v := 1 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		if math.Log(1-r.Float64()) < x*x/2+d-d*v+d*math.Log(v) {
			return d * v
		}
	}
}

// received draws the summed power of n looks at unit noise that hold a signal
// with energy snr in all. The sum depends on the total only.
func received(r *rand.Rand, n int, snr float64) float64 {
	a, b := math.Sqrt(snr)+r.NormFloat64()/math.Sqrt2, r.NormFloat64()/math.Sqrt2
	return gamma(r, n-1) + a*a + b*b
}

// receivedNoise draws what noise that passed the threshold looks like.
func receivedNoise(r *rand.Rand, n int, over float64) float64 {
	// Far in the tail the excess is exponential with this mean, to first order.
	return over + r.ExpFloat64()/(1-float64(n-1)/over)
}

// poisson draws a small count.
func poisson(r *rand.Rand, mean float64) int {
	n, p, l := 0, r.Float64(), math.Exp(-min(mean, 50))
	for p > l {
		p *= r.Float64()
		n++
	}
	return n
}
