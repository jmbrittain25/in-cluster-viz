package sigint

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// measure gives the parameters as the ground processing states them, hours after
// the start of the run. doppler is
// the share by which frequency and PRI are still off because the emitter's place
// is not known well, and dopplerSigma what the processing says about that.
func measure(u *unit, h heard, hours, dwell, doppler, dopplerSigma float64, r *rand.Rand) feed.SignalParams {
	m := &u.Modes[u.mode]
	f := u.Frequency + m.Shift + u.Drift*math.Sin(2*math.Pi*(hours/u.DriftHours+u.Phase))
	snr := math.Pow(10, h.snr/10)
	p := feed.SignalParams{PRIType: m.PRIType, ScanType: "unknown", Power: round(h.power+0.5*r.NormFloat64(), 1), SNR: round(h.snr, 1), Pulses: h.pulses}
	n := max(1, float64(h.pulses))
	// One pulse gives the frequency to about B/sqrt(SNR); the mean of many is
	// better, down to what the receiver's own clock and channels allow.
	resolution := m.Bandwidth / math.Sqrt(snr*n)
	if m.PRI == 0 {
		resolution = m.Bandwidth / math.Sqrt(snr*max(1, m.Bandwidth*1e6*dwell))
	}
	p.FrequencySigma = math.Sqrt(resolution*resolution + 1e-12*f*f + f*f*dopplerSigma*dopplerSigma)
	own := math.Sqrt(resolution*resolution + 1e-12*f*f)
	p.Frequency = round(f*(1+doppler)+own*r.NormFloat64(), 4)
	p.Bandwidth = roundTo(m.Bandwidth*math.Exp(0.08*r.NormFloat64()), 3)
	if m.PRI > 0 {
		// Time of arrival of one pulse, us; over a train of n the slope is known
		// to sqrt(12) sigma / n^1.5. Pulses that jump about add their own spread.
		toa := 0.35 / m.Bandwidth / math.Sqrt(2*snr)
		mean := math.Sqrt(12)*toa/math.Pow(n, 1.5) + 1e-7*m.PRI
		if m.PRIType == "jitter" {
			mean = math.Hypot(mean, m.Jitter*m.PRI/math.Sqrt(n))
		}
		p.PRISigma = math.Hypot(mean, m.PRI*dopplerSigma)
		p.PRI = round(m.PRI*(1-doppler)+mean*r.NormFloat64(), 4)
		p.PulseWidth = round(max(0.02, m.PulseWidth+math.Hypot(0.02, 0.04*m.PulseWidth)*r.NormFloat64()), 3)
	}
	p.PRISigma, p.FrequencySigma = roundTo(p.PRISigma, 2), roundTo(p.FrequencySigma, 2)
	enough := 2
	switch {
	case u.Scan == "none":
		p.ScanType = "none"
	case u.Scan == "track" && h.steady:
		p.ScanType = "track"
	case u.Scan == "sector":
		enough = 3 // there and back: two passes do not give the period
		fallthrough
	default:
		if h.passes >= enough {
			p.ScanType = u.Scan
			p.ScanPeriod = round(u.Period*(1+0.004*r.NormFloat64()/float64(h.passes-1)), 3)
		}
	}
	return p
}

// roundTo keeps a number of significant digits.
func roundTo(x float64, digits int) float64 {
	if x == 0 || math.IsInf(x, 0) || math.IsNaN(x) {
		return x
	}
	return round(x, digits-1-int(math.Floor(math.Log10(math.Abs(x)))))
}
