package feedtracker

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// What kind of thing a track is: a Bayesian product over the published list of
// classes. Evidence of one sort is not independent from file to file (the same
// target at the same aspect), so each piece counts for less than its face value,
// and no class ever falls so low that it cannot come back.

// belief holds a log weight for each class in class.All; the largest is 0.
type belief []float64

const beliefFloor = -9

// rcsMedian is what the radar typically reports for a class, over all aspects,
// in dBsm. A tracker gets such a table from looks at known things; this one
// comes from runs of the simulator with the truth at hand (docs/hifi/checks/
// tracker.py prints it), rounded. Only the spread below decides how much it says.
var rcsMedian = map[string]float64{
	"car": 12, "pickup": 13, "box_truck": 15, "tractor_trailer": 18, "bus": 16, "tracked_vehicle": 15, "radar_vehicle": 17,
	"container_ship": 37, "bulk_carrier": 39, "tanker": 43, "ferry": 36, "fishing_boat": 20, "patrol_boat": 25, "frigate": 31, "fast_boat": 13,
	"airliner": 17, "widebody": 22, "turboprop": 16, "business_jet": 10, "light_aircraft": 9, "helicopter": 14, "fighter": 12, "transport": 17, "drone": 7,
	"amphibious_vehicle": 13, "seaplane": 15,
}

const rcsSpread = 6 // dB: how far single looks at any aspect lie from it

var classList = class.All

var classIndex = func() map[string]int {
	o := map[string]int{}
	for i := range classList {
		o[classList[i].ID] = i
	}
	return o
}()

// newBelief starts from what the sensor searched for, all its classes alike.
func newBelief() belief { return make(belief, len(classList)) }

func (b belief) settle() {
	top := slices.Max(b)
	for i := range b {
		b[i] = max(b[i]-top, beliefFloor)
	}
}

// add multiplies in likelihoods, raised to a power.
func (b belief) add(l []float64, power float64) {
	for i := range b {
		b[i] += power * math.Log(l[i]+1e-9)
	}
	b.settle()
}

// probabilities are the normalised weights.
func (b belief) probabilities() []float64 {
	p := make([]float64, len(b))
	sum := 0.0
	for i := range b {
		p[i] = math.Exp(b[i])
		sum += p[i]
	}
	for i := range p {
		p[i] /= sum
	}
	return p
}

// guesses lists the likeliest classes for the output.
func (b belief) guesses() []feed.Guess {
	var o []feed.Guess
	for i, p := range b.probabilities() {
		if p >= 0.03 {
			o = append(o, feed.Guess{Name: classList[i].ID, Prob: math.Round(p*1000) / 1000})
		}
	}
	slices.SortFunc(o, func(a, b feed.Guess) int { return cmp.Or(cmp.Compare(b.Prob, a.Prob), strings.Compare(a.Name, b.Name)) })
	return o[:min(len(o), 5)]
}

// kindIs says how well a class fits a domain.
func kindIs(c *class.Class, k wire.Kind) float64 {
	switch k {
	case c.Kind:
		return 1
	case c.Also:
		return 0.5
	}
	if c.Kind == wire.Air && k == wire.Ground {
		return 0.1 // parked or taxiing
	}
	return 0.02
}

// speedFit falls off above the top speed of a class. Aircraft that MTI sees in
// the air are also above their lowest flying speed.
func speedFit(c *class.Class, k wire.Kind, v float64) float64 {
	top := c.Max
	if k != c.Kind && k == c.Also && c.Kind == wire.Ground {
		top = c.Slow
	}
	s := 0.1 * top
	p := math.Erfc((v-top)/s/math.Sqrt2) / 2
	if k == wire.Air && c.Kind == wire.Air {
		// Aircraft spend most of the time near cruise speed.
		p *= math.Erfc((0.8*c.Slow-v)/s/math.Sqrt2) / 2
		d := (v - c.Cruise) / (0.2 * c.Cruise)
		p *= 0.3 + math.Exp(-d*d/2)
	}
	return p
}

// radarLook is what one detection says about size.
type radarLook struct {
	rcs, rcsSigma float64
	extent, sigma float64 // metres along the line of sight on the ground; sigma 0 if unknown
	clear         float64 // how far the peak stands above the noise, dB
	bearing       float64 // radians, from the target to the radar
}

func look(d *feed.Detection) radarLook {
	l := radarLook{rcs: d.RCS, rcsSigma: d.RCSSigma, bearing: d.LookBearing * geo.Deg}
	// The extent: from the first to the last bin that stands out of the noise
	// and of the side lobes of the strongest one.
	h := &d.HRR
	peak := math.Inf(-1)
	for _, v := range h.Profile {
		peak = max(peak, float64(v))
	}
	limit := max(h.Noise+12, peak-28)
	first, last := -1, -1
	for i, v := range h.Profile {
		if float64(v) >= limit {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	cg := math.Cos(d.Grazing * geo.Deg)
	if first >= 0 && h.BinSpacing > 0 && cg > 0.1 {
		l.extent = max(float64(last-first)*h.BinSpacing-h.Resolution, 0) / cg
		l.sigma, l.clear = h.Resolution/cg+1, peak-h.Noise
	}
	return l
}

// fit gives the likelihood of a look for every class, for a thing that heads
// course (radians), known to within sigma.
func (l *radarLook) fit(course, sigma float64) []float64 {
	o := make([]float64, len(classList))
	turns := []float64{0}
	if sigma > 0.3 {
		turns = []float64{-1.2, -0.6, 0, 0.6, 1.2}
		if sigma > 1 {
			course = l.bearing
			turns = []float64{0, math.Pi / 8, math.Pi / 4, math.Pi * 3 / 8, math.Pi / 2}
		} else {
			for i := range turns {
				turns[i] *= sigma
			}
		}
	}
	for i := range classList {
		c := &classList[i]
		s := math.Hypot(rcsSpread, l.rcsSigma)
		x := (l.rcs - rcsMedian[c.ID]) / s
		o[i] = math.Exp(-x * x / 2)
		if l.sigma == 0 {
			continue
		}
		// Only the strong parts of a target stand out of the noise, so the extent
		// says "at least so long"; the clearer the peak, the more of it shows.
		share := min(max((l.clear-12)/16, 0), 0.75)
		p := 0.0
		for _, a := range turns {
			sa, ca := math.Sincos(l.bearing - course - a)
			want := c.Length*math.Abs(ca) + c.Width*math.Abs(sa)
			over := max(l.extent-want, 0) / math.Hypot(l.sigma, 0.1*want)
			fit := 1.0
			if l.clear > 17 {
				x := (l.extent - share*want) / math.Hypot(l.sigma, 0.22*want)
				fit = 0.25 + math.Exp(-x*x/2)
			}
			p += fit * math.Exp(-over*over/2)
		}
		o[i] *= p/float64(len(turns)) + 0.02
	}
	return o
}
