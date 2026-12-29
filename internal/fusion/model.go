package fusion

import (
	_ "embed"
	"encoding/json"
	"math"
	"os"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// What an entity does while nobody looks is a mixture of ways to move. The
// shapes are fixed; how often each happens, by domain and length of the gap, is
// learned from pairs of pieces that are known to belong together.
type way struct {
	m     Motion  // Sigma as a share of the usual speed of the domain
	still float64 // if above zero, it stayed: metres that it may have moved in between
}

var ways = []way{
	{m: Motion{3600, 0.03, true}},
	{m: Motion{3600, 0.10, true}},
	{m: Motion{3600, 0.35, true}},
	{m: Motion{3600, 1.00, true}},
	{m: Motion{60, 0.7, false}},
	{m: Motion{300, 0.7, false}},
	{m: Motion{1500, 0.7, false}},
	{m: Motion{7200, 0.7, false}},
	{still: 150},
	{still: 1000},
}

// usual speed of a domain on each axis, m/s.
var usual = [4]float64{12, 12, 5.5, 130}

// gapEdges divide gaps, in seconds.
var gapEdges = [...]float64{120, 300, 900, 2700, 7200, 21600}

const gapBins = len(gapEdges) + 1

func gapBin(dt float64) int {
	for i, e := range gapEdges {
		if dt < e {
			return i
		}
	}
	return len(gapEdges)
}

func gapSpan(b int) (lo, hi float64) {
	if b > 0 {
		lo = gapEdges[b-1]
	}
	hi = 3 * 86400
	if b < len(gapEdges) {
		hi = gapEdges[b]
	}
	return
}

// Learned is everything that comes from data and not from physics. It is small
// enough to read, and each part has a sane value before any data came.
type Learned struct {
	Note string `json:"note"`
	// Ways are the shares of the ways to move, by domain and gap.
	Ways [4][gapBins][]float64 `json:"ways"`
	// Resume is the chance per second that a piece goes on after a gap, given that
	// it has not yet, by domain and gap.
	Resume [4][gapBins]float64 `json:"resume"`
	// Fresh is the share of pieces that start an entity never seen before, once
	// the first hours are over.
	Fresh [4]float64 `json:"fresh"`
	// Weights of the kinds of evidence for a match, and of the tracker's own word
	// that two pieces are one track.
	Kinematic float64 `json:"kinematic"`
	Feature   float64 `json:"feature"`
	Hint      float64 `json:"hint"`
	// ClassPrior is the share of each class among pieces of tracks; empty: all alike.
	ClassPrior []float64 `json:"class_prior,omitempty"`
	// Emitters are the shares of the classes among those that carry an emitter.
	Emitters map[string][]float64 `json:"emitters,omitempty"`
	Strays   float64              `json:"strays"` // how many more things there are that no entity explains
	Gate     *GateModel           `json:"gate,omitempty"`
	Join     float64              `json:"join"` // added to every link: above zero if the rest is too shy
	Tune     Tune                 `json:"tune"`
}

// Untrained is where learning starts: judgement only.
func Untrained() *Learned {
	l := &Learned{Note: "judgement, no data", Kinematic: 1, Feature: 1, Hint: 2, Strays: 10, Tune: DefaultTune}
	for d := range 4 {
		for g := range gapBins {
			w := []float64{2, 2, 2, 1, 1, 1, 1, 1, 1, 1}
			if d == int(wire.Air) {
				w = []float64{4, 4, 3, 2, 0.2, 1, 1, 1, 0.1, 0.1}
			}
			t := 0.0
			for _, x := range w {
				t += x
			}
			for i := range w {
				w[i] /= t
			}
			l.Ways[d][g] = w
			lo, hi := gapSpan(g)
			l.Resume[d][g] = 1 / (1000 + (lo+min(hi, 2*lo+600))/2*2)
		}
		l.Fresh[d] = 0.15
	}
	return l
}

//go:embed learned.json
var learnedJSON []byte

// Trained is what `fusion learn` found on recordings that no result in the
// report was measured on.
func Trained() *Learned {
	l := new(Learned)
	if json.Unmarshal(learnedJSON, l) != nil || l.Tune.SideDeg == 0 {
		return Untrained()
	}
	return l
}

// ReadLearned reads learned numbers from a file.
func ReadLearned(path string) (*Learned, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	l := new(Learned)
	return l, json.Unmarshal(b, l)
}

// Prior over cells, with what was learned of the classes.
func (l *Learned) Prior() Evidence {
	if len(l.ClassPrior) != len(Classes) {
		return logPrior
	}
	o := NewEvidence()
	k := len(scales)
	for c := range Classes {
		was := math.Inf(-1)
		for j := range k {
			was = addLog(was, logPrior[c*k+j])
		}
		for j := range k {
			o[c*k+j] = logPrior[c*k+j] - was + math.Log(l.ClassPrior[c]+1e-6)
		}
	}
	return o
}

// wayDensity is the log density of finding state b after a, by one way to move.
func wayDensity(w *way, a, b *Kin, dom wire.Kind) float64 {
	u := usual[dom]
	if w.still > 0 {
		e, n := geo.Offset(a.Lon, a.Lat, b.Lon, b.Lat)
		var s mat4
		for i := range 2 {
			for j := range 2 {
				s[i][j] = a.P[i][j] + b.P[i][j]
			}
			s[i][i] += w.still * w.still
			// It slowed down on its way in and speeds up on its way out.
			s[i][i] += sq(20 * 0.3 * u)
			s[i+2][i+2] = b.P[i+2][i+2] + u*u
		}
		return gauss4([4]float64{e, n, b.VE, b.VN}, &s)
	}
	m := w.m
	m.Sigma *= u
	p := a.Predict(b.T, m)
	s := p.P.add(&b.P)
	return gauss4(b.minus(&p), &s)
}

// Density is the log density of state b, given that the same entity was in
// state a before it.
func (l *Learned) Density(a, b *Kin, dom wire.Kind) float64 {
	dt := b.T - a.T
	c := *b
	if dt < 0 {
		c.T = a.T // pieces may touch
		dt = 0
	}
	w := l.Ways[dom][gapBin(dt)]
	s := math.Inf(-1)
	for i := range ways {
		if w[i] > 1e-5 {
			s = addLog(s, math.Log(w[i])+wayDensity(&ways[i], a, &c, dom))
		}
	}
	return s
}

// Waits is the log chance that a piece goes on again within a second after the
// gap dt, and the log chance that it did not until then.
func (l *Learned) Waits(dt float64, dom wire.Kind) (again, not float64) {
	dt = max(dt, 0)
	for b := range gapBins {
		lo, hi := gapSpan(b)
		h := l.Resume[dom][b]
		if dt < hi || b == gapBins-1 {
			not -= h * (dt - lo)
			return not + math.Log(h), not
		}
		not -= h * (hi - lo)
	}
	return
}
