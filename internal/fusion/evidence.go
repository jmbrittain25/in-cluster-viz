package fusion

import (
	"math"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Every feed answers the same question in its own words: what kind of thing is
// it, and how large? A Cell is one possible answer. All evidence, whatever the
// feed, becomes one log likelihood for each cell. That has three uses:
//
//   - Evidence adds up, in any order, so late data needs no replay.
//   - It can be taken back by subtraction, if a match proves wrong.
//   - Whether two sets of evidence come from one entity has an exact answer:
//     how much better one answer explains both than two separate ones (Same).
type Cell struct {
	Class  int // index in Classes
	Scale  float64
	Length float64
	Width  float64
	Height float64
}

// Classes are those of the simulation and "other": something not on the list.
var Classes = func() []class.Class {
	return append(append([]class.Class{}, class.All...), class.Class{ID: Other, Title: "Something else"})
}()

const Other = "other"

// scales are lengths relative to what is typical of the class.
var scales = [7]float64{0.70, 0.80, 0.90, 1, 1.11, 1.25, 1.43}

var (
	Cells    []Cell
	logPrior Evidence
	classIdx = map[string]int{}
)

// Evidence is a log likelihood for each cell, up to a constant.
type Evidence []float64

func init() {
	for i, c := range Classes {
		classIdx[c.ID] = i
		total := 0.0
		var w [len(scales)]float64
		for j, s := range scales {
			cell := Cell{i, s, c.Length * s, c.Width * s, c.Height * s}
			z := math.Log(s) / 0.13
			w[j] = math.Exp(-z * z / 2)
			if c.ID == Other {
				cell.Length = 5 * math.Pow(2, float64(j))
				cell.Width, cell.Height, w[j] = cell.Length/4, cell.Length/6, 1
			}
			total += w[j]
			Cells = append(Cells, cell)
		}
		// Before any evidence every listed class is as likely as the next: how
		// common they are is something to learn, see Learned.ClassPrior.
		p := 1.0
		if c.ID == Other {
			p = 0.3
		}
		for _, x := range w {
			logPrior = append(logPrior, math.Log(p*x/total/(float64(len(class.All))+0.3)))
		}
	}
}

func NewEvidence() Evidence { return make(Evidence, len(Cells)) }

func (e Evidence) Add(o Evidence, weight float64) {
	for i := range o {
		e[i] += weight * o[i]
	}
}

// expTable holds the exponential from -14 to 0, because logSum is what the
// whole fusion spends most of its time on.
var expTable = func() (t [14*expSteps + 2]float64) {
	for i := range t {
		t[i] = math.Exp(float64(i)/expSteps - 14)
	}
	return
}()

const expSteps = 32

func logSum(e Evidence, prior Evidence) float64 {
	prior = prior[:len(e)]
	m := math.Inf(-1)
	for i := range e {
		m = max(m, e[i]+prior[i])
	}
	if math.IsInf(m, -1) {
		return m
	}
	s := 0.0
	for i := range e {
		if d := e[i] + prior[i] - m; d > -14 { // the rest adds less than one in ten thousand
			x := (d + 14) * expSteps
			k := int(x)
			lo := expTable[k]
			s += lo + (x-float64(k))*(expTable[k+1]-lo)
		}
	}
	return m + math.Log(s)
}

// Beliefs are the shares of each class and the size, after evidence.
type Beliefs struct {
	Class  []float64
	Length float64
	Sigma  float64
}

func (e Evidence) Beliefs(prior Evidence) Beliefs {
	b := Beliefs{Class: make([]float64, len(Classes))}
	n := logSum(e, prior)
	var m, m2 float64
	for i, c := range Cells {
		p := math.Exp(e[i] + prior[i] - n)
		b.Class[c.Class] += p
		m += p * c.Length
		m2 += p * c.Length * c.Length
	}
	b.Length, b.Sigma = m, math.Sqrt(max(0, m2-m*m))
	return b
}

// Guesses lists classes, likeliest first, down to one in a thousand.
func (b Beliefs) Guesses() []feed.Guess {
	var o []feed.Guess
	for i, p := range b.Class {
		if p >= 1e-3 {
			o = append(o, feed.Guess{Name: Classes[i].ID, Prob: p})
		}
	}
	sort.SliceStable(o, func(i, j int) bool { return o[i].Prob > o[j].Prob })
	return o
}

// Domain is the likeliest domain by kind of entity.
func (b Beliefs) Domain() wire.Kind {
	var d [4]float64
	for i, p := range b.Class {
		d[Classes[i].Kind] += p
	}
	best := wire.Unknown
	for k := wire.Ground; k <= wire.Air; k++ {
		if d[k] > d[best] {
			best = k
		}
	}
	return best
}

// Same is the log likelihood ratio that evidence a and b describe one entity
// rather than two: positive speaks for one. It is limited, because no model of
// the features is right far out in its tails.
func Same(a, b, prior Evidence) float64 {
	j := make(Evidence, len(a))
	for i := range a {
		j[i] = a[i] + b[i]
	}
	return clamp(logSum(j, prior)-logSum(a, prior)-logSum(b, prior), -maxFeature, maxFeature)
}

const maxFeature = 12

func clamp(x, lo, hi float64) float64 { return max(lo, min(hi, x)) }

func gauss(z, sigma float64) float64 {
	z /= sigma
	return -0.5*z*z - math.Log(sigma) - 0.5*log2pi
}

// robust is a normal with a share of outliers spread over width.
func robust(z, sigma, outliers, width float64) float64 {
	return math.Log((1-outliers)*math.Exp(gauss(z, sigma)) + outliers/width)
}

// SpeedEvidence says which classes move like this.
func SpeedEvidence(speed, sigma float64) Evidence {
	e := NewEvidence()
	for i, c := range Cells {
		k := &Classes[c.Class]
		if k.ID == Other {
			e[i] = -math.Log(300)
			continue
		}
		// Speeds between stop and cruise, more often near cruise.
		one := func(cruise, top float64) float64 {
			s := math.Hypot(0.25*cruise, sigma)
			near := 0.6 * math.Exp(gauss(speed-cruise, s))
			lo := 0.5 * math.Erfc((speed-top)/max(sigma, 0.02*top)/math.Sqrt2) / top * 0.4
			return near + lo
		}
		p := one(k.Cruise, k.Max)
		if k.Also != wire.Unknown {
			p = 0.6*p + 0.4*one(max(k.Slow, 1)/2, max(k.Slow, 3))
		}
		if k.Kind == wire.Air { // slow phases, down to taxiing
			p = 0.9*p + 0.1*one(8, 20)
		}
		e[i] = math.Log(p + 1e-7)
	}
	return e
}

// Water gives the share of a position's uncertainty that lies on water.
func Water(lon, lat float64, r [3]float64) float64 {
	major, minor, angle := geo.Ellipse(r[0], r[1], r[2])
	s, c := math.Sincos(angle)
	wet, n := 0.0, 0.0
	for _, d := range [][2]float64{{0, 0}, {1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1.5, 1.5}, {-1.5, 1.5}, {1.5, -1.5}, {-1.5, -1.5}} {
		w := math.Exp(-(d[0]*d[0] + d[1]*d[1]) / 4)
		x, y := d[0]*major, d[1]*minor
		lo, la := geo.Step(lon, lat, x*c-y*s, x*s+y*c)
		n += w
		if world.IsWater(lo, la) {
			wet += w
		}
	}
	return wet / n
}

// TerrainEvidence says which classes can be at a place with this share of water.
func TerrainEvidence(water float64) Evidence {
	const wrong = 0.01 // coastlines are not exact, and bridges exist
	e := NewEvidence()
	for i, c := range Cells {
		k := &Classes[c.Class]
		wet := 0.5
		switch {
		case k.ID == Other, k.Kind == wire.Air, k.Also != wire.Unknown:
		case k.Kind == wire.Maritime:
			wet = 1 - wrong
		case k.Kind == wire.Ground:
			wet = wrong
		}
		e[i] = math.Log(wet*water + (1-wet)*(1-water))
	}
	return e
}

// SizeEvidence is a measured or stated length.
func SizeEvidence(length, sigma, outliers float64) Evidence {
	e := NewEvidence()
	for i, c := range Cells {
		e[i] = robust(c.Length-length, sigma, outliers, 300)
	}
	return e
}

// GuessEvidence turns the probabilities of another classifier into evidence.
// flat is the share of the time that its word means nothing.
func GuessEvidence(g []feed.Guess, flat float64) Evidence {
	p := make([]float64, len(Classes))
	left := 1.0
	for _, x := range g {
		if i, ok := classIdx[x.Name]; ok {
			p[i] += x.Prob
			left -= x.Prob
		}
	}
	u := 1 / float64(len(Classes))
	e := NewEvidence()
	for i, c := range Cells {
		e[i] = math.Log((1-flat)*(p[c.Class]+max(left, 0)*u) + flat*u)
	}
	return e
}

// Prior is the log prior of every cell, before anything was learned.
func Prior() Evidence { return logPrior }

// Of is the probability of a class.
func (b Beliefs) Of(id string) float64 {
	if i, ok := classIdx[id]; ok {
		return b.Class[i]
	}
	return 0
}
