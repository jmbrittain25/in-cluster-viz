package classify

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// traits describe a shape from above by numbers of about 0 to 1:
//
//	wings  cross shape with a tail
//	hull   pointed bow, water around it
//	box    straight-sided body without detail, as of trucks
//	deck   what is on top: 0 smooth, 0.5 hatches or pipes, 1 stacks and masts
//	fan    propellers or rotors: 0 none, 0.5 propellers, 1 one large rotor
//	sweep  wings or bow drawn back
//
// Classes that lie close together here and in size get mixed up.
type traits [6]float64

var shapes = map[string]traits{
	"car": {0, 0, 0.5, 0.2, 0, 0}, "pickup": {0, 0, 0.55, 0.5, 0, 0}, "box_truck": {0, 0, 1, 0.1, 0, 0}, "tractor_trailer": {0, 0, 1, 0.3, 0, 0},
	"bus": {0, 0, 1, 0.2, 0, 0.1}, "tracked_vehicle": {0, 0, 0.7, 0.8, 0, 0}, "radar_vehicle": {0, 0, 0.9, 0.9, 0, 0},
	"container_ship": {0, 1, 0.5, 1, 0, 0.4}, "bulk_carrier": {0, 1, 0.4, 0.55, 0, 0.1}, "tanker": {0, 1, 0.4, 0.35, 0, 0.1},
	"ferry": {0, 1, 0.8, 0.7, 0, 0.4}, "fishing_boat": {0, 1, 0.1, 0.8, 0, 0.3}, "patrol_boat": {0, 1, 0.1, 0.7, 0, 0.7},
	"frigate": {0, 1, 0.1, 0.9, 0, 0.9}, "fast_boat": {0, 1, 0, 0.1, 0, 0.8},
	"airliner": {1, 0, 0, 0, 0, 0.6}, "widebody": {1, 0, 0, 0, 0, 0.7}, "turboprop": {1, 0, 0, 0, 0.5, 0.05}, "business_jet": {1, 0, 0, 0, 0, 0.6},
	"light_aircraft": {1, 0, 0, 0, 0.3, 0}, "helicopter": {0.4, 0, 0, 0.3, 1, 0}, "fighter": {0.9, 0, 0, 0.2, 0, 1},
	"transport": {1, 0, 0.1, 0.1, 0.6, 0.05}, "drone": {1, 0, 0, 0, 0.3, 0.1},
	"amphibious_vehicle": {0, 0.4, 0.6, 0.4, 0, 0.3}, "seaplane": {1, 0.4, 0, 0.1, 0.5, 0},
}

const (
	// Members of a class differ from each other by these, in shape and in size.
	shapeSpread = 0.12
	sizeSpread  = 0.07
)

// traitsOf gives an object's own shape: always the same for the same entity, so
// that an odd one is mistaken in the same way each time.
func traitsOf(o *hifi.Object) traits {
	t, r := shapes[o.Class], hash(o.Entity)
	for i := range t {
		t[i] += shapeSpread * r.NormFloat64()
	}
	return t
}

// oddTraits are those of something that is no object.
func (l *look) oddTraits() (t traits) {
	for i := range t {
		t[i] = 0.3 + 0.35*l.r.NormFloat64()
	}
	t[2] += 0.3 // mostly with straight sides
	return t
}

// measured is all that the classifier knows of an object.
type measured struct {
	length, width, heading float64
	traits                 traits
	// Standard deviations, which it knows from the resolution.
	sizeSigma, traitSigma float64
}

// bloom is by how much strong echoes make things longer and wider in SAR.
func (l *look) bloom() float64 {
	if l.sar {
		return 0.7 * l.res
	}
	return 0.1 * l.res
}

func (l *look) measure(o *hifi.Object, tr traits) measured {
	r := l.r
	m := measured{sizeSigma: 0.45 * l.res, traitSigma: 0.08 + 4*l.res/max(o.Length, 1)}
	turn := 0.35 * l.res / max(o.Length, 1) / geo.Deg // of the axis
	if l.sar {
		m.sizeSigma, m.traitSigma, turn = 0.8*l.res, 1.8*m.traitSigma, 1.8*turn
	}
	seen := 1.0
	if o.Visible < 1 {
		seen = 1 - 0.5*(1-o.Visible) // half of what is hidden is guessed
	}
	m.length = max(l.res, o.Length*seen+l.bloom()+m.sizeSigma*r.NormFloat64())
	m.width = max(l.res/2, o.Width+l.bloom()+m.sizeSigma*r.NormFloat64())
	for i := range m.traits {
		m.traits[i] = tr[i] + m.traitSigma*r.NormFloat64()
	}
	m.heading = o.Heading + (0.8+turn)*r.NormFloat64()
	// Of small things about as long as wide the wrong axis is taken now and then.
	if square := math.Abs(math.Log(o.Length / max(o.Width, 0.1))); square < 0.35 && r.Float64() < 0.4*math.Exp(-o.Length/(12*l.res)) {
		m.heading += 90
		m.length, m.width = m.width, m.length
	}
	m.heading = math.Mod(math.Mod(m.heading, 180)+180, 180)
	return m
}

// name gives the probability of each class by Bayes' rule: how well its size
// and shape fit what was measured, times how common it is at such places.
func (l *look) name(m measured) ([]feed.Guess, string) {
	out := make([]feed.Guess, len(class.All))
	sum, best := 0.0, math.Inf(-1)
	logs := make([]float64, len(class.All))
	for i := range class.All {
		c := &class.All[i]
		p := math.Log(prior(l.kind, c))
		fit := func(x, mean, sigma float64) { p -= (x-mean)*(x-mean)/(2*sigma*sigma) + math.Log(sigma) }
		fit(m.length, c.Length+l.bloom(), math.Hypot(m.sizeSigma, sizeSpread*c.Length))
		fit(m.width, c.Width+l.bloom(), math.Hypot(m.sizeSigma, sizeSpread*c.Width))
		for j, v := range shapes[c.ID] {
			fit(m.traits[j], v, math.Hypot(m.traitSigma, shapeSpread))
		}
		logs[i], best = p, max(best, p)
	}
	for i := range out {
		// A real one always leaves some doubt.
		out[i] = feed.Guess{Name: class.All[i].ID, Prob: math.Exp(logs[i]-best) + 1e-4}
		sum += out[i].Prob
	}
	kinds := map[string]float64{}
	for i := range out {
		out[i].Prob /= sum
		kinds[class.All[i].Kind.String()] += out[i].Prob
	}
	domain := "ground"
	for _, k := range []string{"maritime", "air"} {
		if kinds[k] > kinds[domain] {
			domain = k
		}
	}
	round(out)
	sortGuesses(out)
	return out, domain
}

// round shortens the numbers and lets them still add up to one.
func round(g []feed.Guess) {
	top, sum := 0, 0.0
	for i := range g {
		g[i].Prob = tidy(g[i].Prob, 5)
		sum += g[i].Prob
		if g[i].Prob > g[top].Prob {
			top = i
		}
	}
	g[top].Prob = tidy(g[top].Prob+1-sum, 5)
}

// prior is how common a class is in images of a kind of place, as a classifier
// learns it from such images: by the number of its members times the part of
// them that are there. Boats show up near airfields, for many lie by the sea.
func prior(k world.SiteKind, c *class.Class) float64 {
	n := float64(c.Count)
	at := map[world.SiteKind][3]float64{ // ground, maritime and air classes
		world.Port:     {0.2, 0.7, 0.01},
		world.Airfield: {0.25, 0.4, 1.6},
		world.Ground:   {0.25, 0.005, 0.02},
	}
	f, ok := at[k]
	if !ok {
		return n
	}
	switch c.Kind.String() {
	case "maritime":
		return n * f[1]
	case "air":
		return n * f[2]
	}
	return n * f[0]
}

// seenHeight is how high above the ground the middle of the thing's image lies,
// and how sure that is, from what it may be.
func seenHeight(g []feed.Guess) (mean, sigma float64) {
	var sq float64
	for _, x := range g {
		h := middle(class.Get(x.Name))
		mean += x.Prob * h
		sq += x.Prob * h * h * (1 + 0.15*0.15) // members of a class differ
	}
	return mean, math.Sqrt(max(0, sq-mean*mean))
}

// middle is the height at which the middle of a class seems to be from above:
// the deck of a ship, the wings of an aircraft, the body of a vehicle.
func middle(c *class.Class) float64 {
	if c.Kind == wire.Air && c.ID != "helicopter" && c.ID != "drone" && c.ID != "light_aircraft" {
		return 0.12 * c.Length
	}
	return 0.4 * c.Height
}
