package fusion

import (
	"math"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// The gate looks at each detection before the tracker does, and says how likely
// it is a false alarm, from the detection alone: how strong it is, what its
// range profile looks like, and whether the map allows such a thing there. It
// only flags. A detection that is wrongly thrown away can't be had back.

// Verdict is what the gate says about one detection.
type Verdict struct {
	ID        string   `json:"id"`
	FalseProb float64  `json:"false_alarm_probability"`
	Domain    string   `json:"domain"` // where the map says that it is
	Flags     []string `json:"flags,omitempty"`
}

// GateModel is a logistic regression over GateFeatures.
type GateModel struct {
	Names   []string  `json:"names"`
	Mean    []float64 `json:"mean"`
	Scale   []float64 `json:"scale"`
	Weights []float64 `json:"weights"` // the last one is the offset
}

var gateNames = []string{"snr", "rcs", "peak over noise", "bins above noise", "share in the strongest bins", "roughness", "speed", "air", "water", "snr squared"}

// GateFeatures are the numbers that the gate looks at.
func GateFeatures(d *feed.Detection, water float64) []float64 {
	noise := math.Pow(10, d.HRR.Noise/10)
	var strong, total, peak float64
	n := 0.0
	v := make([]float64, 0, len(d.HRR.Profile))
	for _, x := range d.HRR.Profile {
		p := math.Pow(10, float64(x)/10) / noise
		v = append(v, p)
		peak = max(peak, p)
		if p > 5 {
			n++
			strong += p
		}
		total += p
	}
	sort.Float64s(v)
	top := 0.0
	for i := len(v) - 1; i >= 0 && i >= len(v)-4; i-- {
		top += v[i]
	}
	median := 1.0
	if len(v) > 0 {
		median = v[len(v)/2]
	}
	air := 0.0
	if d.Mode == wire.Air.String() {
		air = 1
	}
	s := d.SNR / 10
	return []float64{s, d.RCS / 10, math.Log(max(peak, 1)), math.Log1p(n), top / max(total, 1), math.Log(max(median, 0.1)),
		math.Log1p(math.Abs(d.RangeRate)), air, water, s * s}
}

// Prob is the probability of a false alarm.
func (m *GateModel) Prob(x []float64) float64 {
	if m == nil || len(m.Weights) != len(x)+1 {
		return 0.08 // about the share that false alarms have
	}
	z := m.Weights[len(x)]
	for i := range x {
		z += m.Weights[i] * (x[i] - m.Mean[i]) / m.Scale[i]
	}
	return 1 / (1 + math.Exp(-z))
}

// Judge gives the verdict on a detection.
func (l *Learned) Judge(d *feed.Detection) Verdict {
	h := NewHit(d)
	x := GateFeatures(d, h.Water)
	v := Verdict{ID: d.ID, FalseProb: math.Round(l.Gate.Prob(x)*1000) / 1000, Domain: kindOf(h).String()}
	if v.FalseProb > 0.5 {
		v.Flags = append(v.Flags, "probably_false")
	}
	if h.Mode != wire.Air {
		switch {
		case h.Mode == wire.Maritime && h.Water < 0.05:
			v.Flags = append(v.Flags, "on_land")
		case h.Mode == wire.Ground && h.Water > 0.95:
			v.Flags = append(v.Flags, "on_water")
		}
		speed := math.Abs(d.RangeRate) - 3*d.RateSigma
		if kindOf(h) == wire.Maritime && speed > 27 || kindOf(h) == wire.Ground && speed > 45 {
			v.Flags = append(v.Flags, "too_fast")
		}
	}
	return v
}

// LearnGate fits the model to detections with a known answer (Newton's method
// with a small penalty on the weights).
func LearnGate(x [][]float64, isFalse []bool) *GateModel {
	k := len(gateNames)
	m := &GateModel{Names: gateNames, Mean: make([]float64, k), Scale: make([]float64, k), Weights: make([]float64, k+1)}
	n := float64(len(x))
	for _, r := range x {
		for i := range k {
			m.Mean[i] += r[i] / n
		}
	}
	for _, r := range x {
		for i := range k {
			m.Scale[i] += sq(r[i]-m.Mean[i]) / n
		}
	}
	for i := range k {
		m.Scale[i] = math.Sqrt(m.Scale[i]) + 1e-6
	}
	z := make([]float64, k+1)
	z[k] = 1
	for range 25 {
		h := make([][]float64, k+1)
		g := make([]float64, k+1)
		for i := range h {
			h[i] = make([]float64, k+1)
			h[i][i] = 1
			g[i] = -m.Weights[i]
		}
		for j, r := range x {
			s := 0.0
			for i := range k {
				z[i] = (r[i] - m.Mean[i]) / m.Scale[i]
			}
			for i := range z {
				s += z[i] * m.Weights[i]
			}
			p := 1 / (1 + math.Exp(-s))
			y := 0.0
			if isFalse[j] {
				y = 1
			}
			w := p * (1 - p)
			for a := range z {
				g[a] += (y - p) * z[a]
				for b := range z {
					h[a][b] += w * z[a] * z[b]
				}
			}
		}
		d := solve(h, g)
		big := 0.0
		for i := range d {
			m.Weights[i] += d[i]
			big = max(big, math.Abs(d[i]))
		}
		if big < 1e-6 {
			break
		}
	}
	return m
}

// solve finds x with a x = b for a symmetric positive a.
func solve(a [][]float64, b []float64) []float64 {
	n := len(b)
	for i := range n {
		for j := i + 1; j < n; j++ {
			f := a[j][i] / a[i][i]
			for k := i; k < n; k++ {
				a[j][k] -= f * a[i][k]
			}
			b[j] -= f * b[i]
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		x[i] = b[i]
		for k := i + 1; k < n; k++ {
			x[i] -= a[i][k] * x[k]
		}
		x[i] /= a[i][i]
	}
	return x
}
