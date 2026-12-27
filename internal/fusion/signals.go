package fusion

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Heard is one interception that still looks for its emitter's carrier.
type Heard struct {
	s     *feed.Signal
	t     float64
	print Print
	ev    Evidence
	area  float64 // of the region, m²
	dom   wire.Kind
	next  float64 // when to try again
	// A circle around all places that it can come from.
	lon, lat, reach float64
}

// circle finds that circle.
func (h *Heard) circle() {
	s := h.s
	if s.Position != nil {
		c := s.Position.ENU()
		h.lon, h.lat, h.reach = s.Position.Lon, s.Position.Lat, 6*math.Sqrt(c[0]+c[3])+100
		return
	}
	ps := s.Region
	if s.Bearing != nil && len(s.Bearing.Line) > 1 {
		h.reach = math.Inf(1) // the line and its width: the angle is as quick to check
		return
	}
	for _, p := range ps {
		h.lon += p[0] / float64(len(ps))
		h.lat += p[1] / float64(len(ps))
	}
	for _, p := range ps {
		h.reach = max(h.reach, geo.Distance(h.lon, h.lat, p[0], p[1]))
	}
}

// Print is the fingerprint of an emitter: no two sets work at quite the same
// frequency and pulse interval.
type Print struct {
	Type       string  `json:"type"`
	Freq       float64 `json:"frequency_mhz"`
	SF         float64 `json:"frequency_sigma_mhz"`
	PRI        float64 `json:"pri_us"` // 0 without pulses
	SP         float64 `json:"pri_sigma_us"`
	Collected  float64 `json:"-"`
	ID         string  `json:"signal"`
	Confidence float64 `json:"probability"` // that this entity sent it
}

// platforms is general knowledge of who carries what, for as long as nothing
// better was learned (Learned.Emitters).
var platforms = map[string]wire.Kind{
	"marine_navigation_radar_x": wire.Maritime, "marine_navigation_radar_s": wire.Maritime, "small_boat_radar": wire.Maritime,
	"naval_surveillance_radar": wire.Maritime, "tracking_radar": wire.Maritime, "marine_vhf_voice": wire.Maritime,
	"mobile_air_surveillance_radar": wire.Ground, "land_mobile_radio": wire.Ground, "tactical_vhf_radio": wire.Ground,
	"airborne_weather_radar": wire.Air, "airborne_pulse_doppler_radar": wire.Air, "radar_altimeter": wire.Air,
	"transponder_1090": wire.Air, "airband_voice": wire.Air, "drone_datalink": wire.Air,
}

// EmitterEvidence says which classes carry such an emitter.
func (l *Learned) EmitterEvidence(g []feed.Guess) Evidence {
	p := make([]float64, len(Classes))
	for _, x := range g {
		if w := l.Emitters[x.Name]; len(w) == len(p) {
			for i := range p {
				p[i] += x.Prob * w[i]
			}
			continue
		}
		dom, known := platforms[x.Name]
		n := 0.0
		for i := range Classes {
			if !known || Classes[i].Kind == dom || Classes[i].Also == dom && dom != wire.Unknown {
				n++
			}
		}
		for i := range Classes {
			if !known || Classes[i].Kind == dom || Classes[i].Also == dom && dom != wire.Unknown {
				p[i] += x.Prob / n
			}
		}
	}
	e := NewEvidence()
	for i, c := range Cells {
		e[i] = math.Log(0.95*p[c.Class] + 0.05/float64(len(p)))
	}
	return e
}

func (l *Learned) hear(s *feed.Signal) *Heard {
	h := &Heard{s: s, t: (seconds(s.Collected) + seconds(s.End)) / 2, ev: l.EmitterEvidence(s.Emitters)}
	if len(s.Emitters) > 0 {
		h.print = Print{Type: s.Emitters[0].Name, Freq: s.Params.Frequency, PRI: s.Params.PRI, ID: s.ID, Collected: h.t}
		h.dom = platforms[h.print.Type]
	}
	// Sets warm up and change settings: a little more than the error of the
	// measurement belongs to one and the same.
	rel := 4e-6
	if s.Params.PRI > 0 {
		rel = 7e-5
	}
	h.print.SF = math.Hypot(s.Params.FrequencySigma, rel*s.Params.Frequency)
	h.print.SP = math.Hypot(s.Params.PRISigma, 1e-4*s.Params.PRI)
	h.area = polygonArea(s.Region)
	h.circle()
	return h
}

func polygonArea(p [][2]float64) float64 {
	a := 0.0
	for i := range p {
		q := p[(i+1)%len(p)]
		x1, y1 := geo.Offset(p[0][0], p[0][1], p[i][0], p[i][1])
		x2, y2 := geo.Offset(p[0][0], p[0][1], q[0], q[1])
		a += x1*y2 - x2*y1
	}
	return math.Abs(a) / 2
}

func inside(p [][2]float64, lon, lat float64) bool {
	in := false
	for i, j := 0, len(p)-1; i < len(p); j, i = i, i+1 {
		if (p[i][1] > lat) != (p[j][1] > lat) && lon < (p[j][0]-p[i][0])*(lat-p[i][1])/(p[j][1]-p[i][1])+p[i][0] {
			in = !in
		}
	}
	return in
}

// from is the log density per m² of this interception, if the emitter was at k.
func (h *Heard) from(k *Kin) float64 {
	s := h.s
	switch {
	case s.Position != nil:
		c := s.Position.ENU()
		a, b, d := c[0]+k.P[0][0]+100, c[1]+k.P[0][1], c[3]+k.P[1][1]+100
		e, n := geo.Offset(k.Lon, k.Lat, s.Position.Lon, s.Position.Lat)
		det := a*d - b*b
		q := (e*e*d - 2*e*n*b + n*n*a) / det
		return math.Log(0.97*math.Exp(-q/2)/(2*math.Pi*math.Sqrt(det)) + 0.03/1.2e12)
	case s.Bearing != nil && len(s.Bearing.Line) > 1:
		l := s.Bearing.Line
		from := l[0]
		dist := geo.Distance(from[0], from[1], k.Lon, k.Lat)
		off := math.Remainder(geo.Bearing(from[0], from[1], k.Lon, k.Lat)-s.Bearing.Azimuth*geo.Deg, 2*math.Pi)
		sd := math.Hypot(s.Bearing.Sigma*geo.Deg, math.Sqrt((k.P[0][0]+k.P[1][1])/2)/max(dist, 1000))
		long := geo.Distance(from[0], from[1], l[len(l)-1][0], l[len(l)-1][1])
		return gauss(off, sd) - math.Log(max(dist, 1000)*max(long, 1e5))
	}
	if h.area == 0 || !inside(s.Region, k.Lon, k.Lat) {
		return math.Inf(-1)
	}
	return -math.Log(h.area)
}

// prints knows how special a fingerprint is: how often two sets of one type,
// picked at random, look the same.
type prints struct {
	seen map[string][]Print
	same map[string][2]float64 // by type: shares of pairs alike in frequency, and in both
}

func newPrints() *prints {
	return &prints{seen: map[string][]Print{}, same: map[string][2]float64{}}
}

func alike(a, b *Print) (freq, both bool) {
	freq = math.Abs(a.Freq-b.Freq) < 3*math.Hypot(a.SF, b.SF)
	return freq, freq && a.PRI > 0 && b.PRI > 0 && math.Abs(a.PRI-b.PRI) < 3*math.Hypot(a.SP, b.SP)
}

func (p *prints) add(x Print) { p.seen[x.Type] = append(p.seen[x.Type], x) }

// learn counts random pairs. Few pairs are of one set, so they tell what chance does.
func (p *prints) learn(r *rand.Rand) {
	for _, k := range sortedKeys(p.seen) {
		l := p.seen[k]
		f, b, n := 1.0, 0.3, 10.0
		if len(l) > 5 {
			for range 4000 {
				x, y := &l[r.IntN(len(l))], &l[r.IntN(len(l))]
				if x == y {
					continue
				}
				n++
				if one, two := alike(x, y); one {
					f++
					if two {
						b++
					}
				}
			}
		}
		p.same[k] = [2]float64{f / n, b / n}
	}
}

// match is the log likelihood ratio that two interceptions of one type are of
// one set.
func (p *prints) match(a, b *Print) float64 {
	if a.Type != b.Type {
		return 0
	}
	s, ok := p.same[a.Type]
	if !ok {
		return 0
	}
	f, both := alike(a, b)
	w := min(a.Confidence, b.Confidence)
	switch {
	case both:
		return w * clamp(math.Log(0.45/s[1]), 0, 7)
	case f && a.PRI > 0:
		return w * clamp(math.Log(0.5/max(s[0]-s[1], 0.01)), -1, 4)
	case f:
		return w * clamp(math.Log(0.95/s[0]), 0, 5)
	}
	return -1.5 * w // it may carry two sets of a type
}

// prints of a chain: how well each fits the best of those before it.
func (g *Graph) fingerprints(nodes []*Node, s *Stream) float64 {
	if !g.Use.Signals {
		return 0
	}
	var known []*Print
	sum := 0.0
	take := func(ps []Print) {
		had := len(known)
		for i := range ps {
			best, any := math.Inf(-1), false
			for _, k := range known[:had] {
				if k.Type == ps[i].Type {
					any = true
					best = max(best, g.prints.match(k, &ps[i]))
				}
			}
			if any {
				sum += best
			}
			known = append(known, &ps[i])
		}
	}
	if s != nil {
		take(s.Prints)
	}
	for _, n := range nodes {
		take(n.Prints)
	}
	return sum
}

// keep adds a print, unless the like is there already: the same set heard five
// times in one piece says no more than once.
func keep(ps []Print, x Print) ([]Print, bool) {
	for i := range ps {
		if ps[i].Type == x.Type {
			if f, _ := alike(&ps[i], &x); f {
				if x.PRI == 0 || math.Abs(ps[i].PRI-x.PRI) < 3*math.Hypot(ps[i].SP, x.SP) {
					ps[i].Confidence = max(ps[i].Confidence, x.Confidence)
					return ps, false
				}
			}
		}
	}
	return append(ps, x), true
}
