package mti

import (
	"math"
	"math/cmplx"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

const (
	leastBins = 128
	mostBins  = 2048 // 340 m in the ground mode, which meets ships near the shore; fewer would make them all look 85 m long

	// Of profiles as signature.Model makes them, and of its Taylor window with
	// side lobes 35 dB down.
	oversample  = 1.5   // bins for each c/(2B)
	windowENBW  = 1.238 // noise bandwidth over that without a window
	windowWidth = 1.188 // half-power width in c/(2B)
	neighbour   = 0.768 // correlation of noise in bins next to each other
)

// pointResponse is the profile of a lone small scatterer in the middle of a bin.
func pointResponse(sigma float64) (p []float64, ref float64) {
	const half = 3
	p = make([]float64, 2*half+1)
	for i := range p {
		x := float64(i-half) / oversample / windowWidth
		p[i] = sigma * max(undB(-36), math.Exp(-4*math.Ln2*x*x))
	}
	return p, half
}

// profiled is a noisy profile and what the radar reads from it.
type profiled struct {
	feed.HRR
	offset   float64 // from the entity's reference point to the middle of what is seen, metres
	offSigma float64
	rcs      float64 // m²
	rcsSigma float64 // dB, from noise
}

// profile makes the range profile that the dwell gives. Each coherent interval
// gives one, and their powers are averaged.
func (m *measured) profile(r *rand.Rand) profiled {
	intervals := len(m.mode.PRFs)
	res := lightSpeed / (2 * m.mode.Bandwidth)
	bin, gain := res/oversample, oversample*windowENBW
	noise := m.floor * windowENBW * float64(intervals) // m² in one bin of one interval

	// Where each member's own bins lie, counted from the reference point of the
	// first one.
	type part struct {
		sigma []float64
		first int
	}
	var parts []part
	lo, hi := 0, 0
	ref0 := 0.0
	for i, x := range m.members {
		var sigma []float64
		ref := 0.0
		if x.model == nil {
			sigma, ref = pointResponse(x.rcs)
		} else {
			p := x.model.Profile(x.look, window)
			sigma, ref = p.Sigma, p.Ref
		}
		if i == 0 {
			ref0 = ref
		}
		first := int(math.Round((x.dist-m.dist)/bin - ref + ref0))
		parts = append(parts, part{sigma, first})
		lo, hi = min(lo, first), max(hi, first+len(sigma))
	}
	// A chip that holds it all, a little off centre as a detector would place it.
	size := leastBins
	for size < hi-lo && size < mostBins {
		size += 64
	}
	shift := (size-(hi-lo))/2 - lo
	if m.members != nil && size > hi-lo {
		shift += r.IntN(5) - 2
	}
	field := make([]complex128, size) // √m², summed over members
	for j, p := range parts {
		for i, v := range p.sigma {
			if k := p.first + i + shift; k >= 0 && k < size {
				phase := 0.0
				if j > 0 { // where two overlap, they meet with any phase
					phase = 2 * math.Pi * r.Float64()
				}
				field[k] += cmplx.Rect(math.Sqrt(v), phase)
			}
		}
	}
	power := make([]float64, size)
	g := math.Sqrt(noise / 2)
	for range intervals {
		last := complex(r.NormFloat64(), r.NormFloat64())
		for i, f := range field {
			// Bins lie closer than the resolution, so noise in neighbours is alike.
			w := complex(r.NormFloat64(), r.NormFloat64())
			n := complex(neighbour, 0)*last + complex(math.Sqrt(1-neighbour*neighbour), 0)*w
			last = n
			f += complex(g, 0) * n
			power[i] += (real(f)*real(f) + imag(f)*imag(f)) / float64(intervals)
		}
	}
	ref := ref0 + float64(shift)
	if m.members == nil {
		// Noise that passed the threshold: one detection cell holds more than its share.
		ref = float64(size) / 2
		n := max(1, int(m.mode.Cell/bin))
		from, sum := (size-n)/2, 0.0
		n = min(n, size)
		from = max(0, from)
		for _, v := range power[from : from+n] {
			sum += v
		}
		looks := float64(m.sys.looks[m.d.Mode])
		k := noise * float64(n) * (m.excess + looks) / looks / sum
		for i := from; i < from+n; i++ {
			power[i] *= k
		}
	}

	o := profiled{}
	o.Bandwidth, o.Resolution, o.BinSpacing, o.Window, o.Noise = m.mode.Bandwidth, res*windowWidth, bin, window, db(noise)
	all := -float64(size) * noise
	for _, v := range power {
		all += v
	}
	// Decks of a ship in the ground mode lie further apart than parts of vehicles.
	gap := max(gaps[m.d.Mode], min(60, likelyLength(max(0, all)/gain)/4))
	first, last := extent(power, noise, 3, int(math.Ceil(gap/bin)))
	mid := float64(first+last) / 2
	long := float64(last-first+1) * bin
	o.RefBin, o.offset = mid, (mid-ref)*bin
	sum, n := 0.0, 0.0
	for _, v := range power[max(0, first-2):min(size, last+3)] {
		sum, n = sum+v, n+1
	}
	signal := max(sum-n*noise, 0.2*noise)
	o.rcs = signal / gain
	o.offSigma = offSigma(o.rcs, long)
	o.rcsSigma = min(6, 10/math.Ln10*math.Sqrt((2*signal*noise+n*noise*noise)*gain/float64(intervals))/signal)
	o.Profile = make([]float32, size)
	for i, v := range power {
		o.Profile[i] = float32(db(max(v, noise*1e-3)))
	}
	return o
}

// gaps are metres without an echo that may lie within one target.
var gaps = [3]float64{4, 60, 15}

// likelyLength goes by strength: ships reflect more the longer they are, about
// 20 dBsm at 22 m and 40 dBsm at 220 m in this simulation.
func likelyLength(rcs float64) float64 { return min(300, 2.2*math.Sqrt(rcs)) }

// offSigma is how far the middle of what a radar sees may lie from the middle of
// the target in range. One end often stays below the noise or behind the rest,
// so strength counts too.
func offSigma(rcs, long float64) float64 {
	x := max(long, likelyLength(rcs))
	return 0.5 + 0.17*min(x, 40) + 0.04*max(0, x-40)
}

// extent finds the bins that hold the target: those well above noise and above
// the window's side lobes, around the strongest, across gaps of up to gap bins.
func extent(p []float64, noise float64, intervals, gap int) (first, last int) {
	top := 0
	for i, v := range p {
		if v > p[top] {
			top = i
		}
	}
	// Noise alone passes 4.6 times its mean once in ten thousand bins of three
	// averaged intervals.
	least := max(4.6*noise, p[top]*undB(-30))
	first, last = top, top
	for i := top - 1; i >= 0 && first-i <= gap; i-- {
		if p[i] > least {
			first = i
		}
	}
	for i := top + 1; i < len(p) && i-last <= gap; i++ {
		if p[i] > least {
			last = i
		}
	}
	return first, last
}
