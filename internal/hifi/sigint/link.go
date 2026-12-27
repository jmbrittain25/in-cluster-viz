package sigint

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

const (
	threshold = 10.0 // dB, for one pulse to be found
	// A steady signal is found by its energy over the whole dwell, which works
	// below the noise too, as far as the level of the noise is known: 0 dB here.
	steadyThreshold = 0.0
	polLoss         = 3.0 // dB, a circular antenna for linear signals
	minPulses       = 8   // fewer are not taken for an emitter
)

// pathLoss in free space, in dB: 20 log10(4 pi d f / c).
func pathLoss(dist, mhz float64) float64 {
	return 20 * math.Log10(4*math.Pi*dist*mhz*1e6/light)
}

// gases is the loss in dry and moist air on the way up, in dB: about 0.05 dB
// straight up at X band and more at Ku (ITU-R P.676), longer at low elevation.
func gases(mhz, el float64) float64 {
	return 0.05 * math.Pow(mhz/9400, 1.3) / math.Sin(max(el, 2)*geo.Deg)
}

// noise of a receiver in dBm: thermal at 290 K and its own noise figure, or what
// comes from cities and the sky, which is more below about 200 MHz (ITU-R P.372, rural).
func noise(mhz, bandwidthMHz float64) float64 {
	figure := max(3.5, 67.2-27.7*math.Log10(mhz))
	return -174 + 10*math.Log10(bandwidthMHz*1e6) + figure
}

// heard is what one satellite receives from one emitter in one dwell.
type heard struct {
	el, bearing, dist float64 // seen from the emitter
	power, snr        float64 // of what was found, dBm and dB
	pulses            int
	passes            int  // of the beam over the satellite
	steady            bool // found without help of the beam, in its sidelobes
	sideSNR           float64
	sidePulses        float64
}

// view gives elevation in degrees, bearing and distance, or false if the emitter
// is out of sight or out of the cone that the satellite can use.
func view(s *world.State, sat geo.Vec3, minEl, maxOff float64) (h heard, ok bool) {
	d := sat.Sub(s.Pos)
	n := d.Norm()
	up := s.Pos.Dot(d) / (s.Pos.Norm() * n) // spherical: 0.2 degrees at most from the true one
	if up < math.Sin((minEl-0.3)*geo.Deg) || sat.Dot(d)/(sat.Norm()*n) < math.Cos(maxOff*geo.Deg) {
		return h, false
	}
	h.el, h.bearing, h.dist = space.Elevation(s.Pos, sat)
	return h, h.el >= minEl
}

// receive works out one dwell. t is seconds since the start of the run.
func receive(u *unit, s *world.State, h heard, gain, t, dwell float64) (heard, bool) {
	m := &u.Modes[u.mode]
	f := u.Frequency + m.Shift
	main, side := u.ERP(h.el)
	loss := pathLoss(h.dist, f) + polLoss + gases(f, h.el) - gain
	floor := noise(f, m.Bandwidth)
	mainSNR, sideSNR := main-loss-floor, side-loss-floor
	h.sideSNR = sideSNR

	perSecond, need := 0.0, steadyThreshold
	if m.PRI > 0 {
		perSecond, need = 1e6/m.PRI, threshold
	}
	if u.Pattern.Ripple == 0 { // the same in all directions
		h.snr, h.power, h.steady = mainSNR, main-loss, mainSNR >= need
		h.pulses = int(perSecond * dwell)
		h.sidePulses = float64(h.pulses)
		return h, h.steady && (perSecond == 0 || h.pulses >= minPulses)
	}
	// Sidelobes turn past the satellite: a share of the pulses rises above the
	// threshold, and those that do are stronger than the mean.
	share, lift := above(sideSNR, u.Pattern.Ripple)
	if perSecond == 0 {
		// A steady dish: one draw of its sidelobes, fixed by where it points.
		fixed := u.Pattern.Ripple * math.Sin(12.9898*h.bearing+78.233*h.el+40*u.Phase)
		h.snr, h.power, h.steady = sideSNR+fixed, side-loss+fixed, sideSNR+fixed >= need
		return h, h.steady
	}
	h.sidePulses = share * perSecond * dwell
	h.steady = h.sidePulses >= minPulses
	pulses, sum := 0.0, 0.0
	if h.steady {
		pulses, sum = h.sidePulses, h.sidePulses*(sideSNR+lift)
	}
	if mainSNR >= threshold && main > side+3 {
		h.passes = passes(u, s, h.bearing, t, dwell)
		if u.Scan == "track" {
			h.passes = 0
		}
		width := u.Pattern.Az / 360
		if u.Scan == "sector" {
			width = u.Pattern.Az / (4 * u.Sector)
		}
		// 3 dB below the peak on average over a pass.
		n := float64(h.passes) * max(1, width*u.Period*perSecond)
		pulses, sum = pulses+n, sum+n*(mainSNR-1.5)
	}
	if pulses < minPulses {
		return h, false
	}
	h.pulses, h.snr = int(pulses), sum/pulses
	h.power = h.snr + floor
	return h, true
}

// above gives the share of a normal spread around mean that exceeds the
// threshold, and how far its own mean lies above.
func above(mean, sigma float64) (share, lift float64) {
	z := (threshold - mean) / sigma
	share = 0.5 * math.Erfc(z/math.Sqrt2)
	if share < 1e-6 {
		return 0, 0
	}
	return share, sigma * math.Exp(-z*z/2) / math.Sqrt(2*math.Pi) / share
}

// passes counts how often the beam comes over the satellite during a dwell.
func passes(u *unit, s *world.State, bearing, t, dwell float64) int {
	turn := func(at float64) int { // crossings of a moment that comes once a period
		a := t/u.Period + u.Phase - at
		return int(math.Floor(a+dwell/u.Period) - math.Floor(a))
	}
	if u.Scan != "sector" {
		return turn(bearing / 360)
	}
	off := math.Mod(bearing-s.Heading/geo.Deg+540, 360)
	if off < 0 {
		off += 360
	}
	if off -= 180; math.Abs(off) > u.Sector {
		return 0
	}
	x := (off/u.Sector + 1) / 4 // there in the first half of the period, back in the second
	return turn(x) + turn(1-x)
}
