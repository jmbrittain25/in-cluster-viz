// Package classify stands for an automatic classifier of images: what it would
// find, miss and mix up. It never looks at pixels. For each true object it draws
// whether a good detector finds it and what that detector would measure, with
// errors that follow from pixels on target; then it reasons from those
// measurements alone, as a real classifier does, so its probabilities are honest.
package classify

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

type Config struct {
	// Delay between an image and what was found in it: a median, held within
	// Least and Most.
	Median time.Duration `yaml:"median"`
	Least  time.Duration `yaml:"least"`
	Most   time.Duration `yaml:"most"`
	// FalseAlarms is how many things a km² without any clutter are taken for an
	// object, at a resolution of one metre in an optical image.
	FalseAlarms float64 `yaml:"false_alarms_km2"`
}

func Defaults() Config {
	return Config{Median: 7 * time.Minute, Least: 2 * time.Minute, Most: 30 * time.Minute, FalseAlarms: 0.12}
}

type Classifier struct {
	env   hifi.Env
	cfg   Config
	kinds map[string]world.SiteKind // of sites, by name
	count int
}

func New(env hifi.Env, cfg Config) (*Classifier, error) {
	if cfg.Least < 0 || cfg.Least > cfg.Median || cfg.Median > cfg.Most || cfg.FalseAlarms < 0 {
		return nil, fmt.Errorf("the delay must have least <= median <= most, and false alarms cannot be fewer than none: %+v", cfg)
	}
	c := &Classifier{env: env, cfg: cfg, kinds: map[string]world.SiteKind{}}
	for _, s := range env.World.Sites() {
		c.kinds[s.Name], c.kinds[imagery.PlaceName(&s)] = s.Kind, s.Kind
	}
	return c, nil
}

// Notes for the truth.
const (
	falseAlarm = "false_alarm"
	duplicate  = "duplicate" // a second file for the same object
	split      = "split"     // one of two files for the halves of one object
)

// look is one image while it is being searched.
type look struct {
	hifi.Shot
	r     *rand.Rand
	sar   bool
	res   float64 // finest detail in metres
	kind  world.SiteKind
	ready time.Time
}

// Image makes the classification files for one image.
func (c *Classifier) Image(s hifi.Shot, emit hifi.Emit) {
	l := &look{Shot: s, r: c.env.Rand("classify/" + s.Image.ID), sar: s.Image.Kind == "sar", kind: c.kinds[s.Image.Target]}
	l.res = max(s.Image.GSD, s.Image.Resolution)
	wait := time.Duration(float64(c.cfg.Median) * math.Exp(0.6*l.r.NormFloat64()))
	l.ready = s.Image.Available.Add(min(c.cfg.Most-10*time.Second, max(c.cfg.Least, wait)))

	for i := range s.Objects {
		o := &s.Objects[i]
		p := l.detectable(o, l.neighbours(i))
		score := probit(p) + l.r.NormFloat64()
		if score < 0 {
			continue
		}
		tr := traitsOf(o)
		switch u := l.r.Float64(); {
		case u < 0.015 && o.Length > 40*l.res:
			// A long hull with a dark gap in it comes out as two.
			for _, side := range []float64{-0.25, 0.25} {
				half := *o
				half.X, half.Y = l.along(o, side*o.Length)
				half.Length /= 2
				c.report(l, &half, tr, score*0.6, split, emit)
			}
			continue
		case u > 0.99:
			again := *o
			again.X, again.Y = l.along(o, (l.r.Float64()-0.5)*0.4*o.Length)
			c.report(l, &again, tr, score*0.4, duplicate, emit)
		}
		c.report(l, o, tr, score, "", emit)
	}

	// False alarms: things that look a little like an object, and noise.
	for i := range s.Clutter {
		o := &s.Clutter[i]
		if l.r.Float64() < 0.012*l.detectable(o, 0) {
			c.report(l, o, l.oddTraits(), l.r.ExpFloat64()*0.7, falseAlarm, emit)
		}
	}
	w, h := float64(s.Image.Width), float64(s.Image.Height)
	rate := c.cfg.FalseAlarms * w * h * s.Image.GSD * s.Image.GSD / 1e6 / math.Sqrt(l.res)
	if l.sar {
		rate *= 2 // speckle, ambiguities and side lobes of buildings
	} else {
		rate *= 1 + 4*s.Image.Cloud*(1-s.Image.Cloud) // edges of clouds and their shadows
	}
	for range poisson(l.r, rate) {
		o := hifi.Object{X: l.r.Float64() * w, Y: l.r.Float64() * h, Heading: l.r.Float64() * 180, Visible: 1}
		o.Length = max(3*l.res, 7*math.Exp(0.9*l.r.NormFloat64()))
		o.Width = o.Length * (0.2 + 0.6*l.r.Float64())
		c.report(l, &o, l.oddTraits(), l.r.ExpFloat64()*0.7, falseAlarm, emit)
	}
}

// probit is the inverse of the normal distribution, kept within reach.
func probit(p float64) float64 {
	return math.Sqrt2 * math.Erfinv(2*max(0.0005, min(0.9995, p))-1)
}

func poisson(r *rand.Rand, mean float64) int {
	n := 0
	for t := r.ExpFloat64(); t < mean; t += r.ExpFloat64() {
		n++
	}
	return n
}

// detectable is the probability that the detector finds an object. It is the
// target transfer probability function of the Johnson criteria: with N cycles
// (pairs of resolved details) across the critical dimension √(length·width),
// half of all objects are found at N50 = 0.75 (Johnson 1958; US Army NVESD's
// form, P = r^E/(1+r^E) with r = N/N50 and E = 2.7 + 0.7 r; Driggers, Cox and
// Edwards, Introduction to Infrared and Electro-Optical Systems, 1999). SAR
// needs more, for speckle hides shapes.
func (l *look) detectable(o *hifi.Object, near int) float64 {
	size := math.Sqrt(o.Length * o.Width)
	n50 := 0.75
	if l.sar {
		n50 = 1.1
	}
	x := size / (2 * l.res) / n50
	e := 2.7 + 0.7*min(x, 10)
	p := 1 - 1/(1+math.Pow(x, e))
	// It must stand out: contrast adds up over its pixels as far as the
	// background is even, which ends after some.
	p *= phi(o.Contrast*math.Min(size/l.res, 5)/2 - 1.5)
	// What clouds, shadows and edges hide: with half of it seen, most are found.
	p *= 1 / (1 + math.Exp(-(o.Visible-0.35)/0.07))
	if l.sar && o.Moving > 1 {
		p *= 0.6 // smeared over many pixels
	}
	return 0.985 * p * math.Pow(0.96, float64(min(near, 5)))
}

func phi(x float64) float64 { return 0.5 * math.Erfc(-x/math.Sqrt2) }

// neighbours counts the objects that stand closer than two details to one.
func (l *look) neighbours(i int) (n int) {
	o := &l.Objects[i]
	for j := range l.Objects {
		q := &l.Objects[j]
		if gap := math.Hypot(o.X-q.X, o.Y-q.Y)*l.Image.GSD - (o.Width+q.Width)/2; j != i && gap < 2*l.res {
			n++
		}
	}
	return n
}

// axes gives how far one pixel to the right and one down go on the ground, in
// metres east and north.
func (l *look) axes(x, y float64) (rightE, rightN, downE, downN float64) {
	lon, lat := l.ToGround(x, y)
	a, b := l.ToGround(x+1, y)
	c, d := l.ToGround(x, y+1)
	rightE, rightN = geo.Offset(lon, lat, a, b)
	downE, downN = geo.Offset(lon, lat, c, d)
	return
}

// pixels turns metres east and north into pixels right and down.
func (l *look) pixels(x, y, east, north float64) (dx, dy float64) {
	re, rn, de, dn := l.axes(x, y)
	det := re*dn - rn*de
	if det == 0 {
		return 0, 0
	}
	return (east*dn - north*de) / det, (north*re - east*rn) / det
}

// along is the pixel some metres from the middle of an object towards its heading.
func (l *look) along(o *hifi.Object, m float64) (x, y float64) {
	sh, ch := math.Sincos(o.Heading * geo.Deg)
	dx, dy := l.pixels(o.X, o.Y, m*sh, m*ch)
	return o.X + dx, o.Y + dy
}

// misplaced reports whether a finding is a ship far from water or a vehicle far
// out at sea. Classifiers drop these with a map of the coast; without that, false
// alarms gave themselves away as boats in fields and trucks on the open water.
func (l *look) misplaced(o *hifi.Object, domain string) bool {
	if domain == "air" {
		return false
	}
	const reach = 150 // m, for the map is coarse and quays and beaches are both
	lon, lat := l.ToGround(o.X, o.Y)
	for _, p := range [5][2]float64{{0, 0}, {reach, 0}, {-reach, 0}, {0, reach}, {0, -reach}} {
		if x, y := geo.Step(lon, lat, p[0], p[1]); world.IsWater(x, y) == (domain == "maritime") {
			return false
		}
	}
	return true
}

// report measures an object, names it and makes the file.
func (c *Classifier) report(l *look, o *hifi.Object, tr traits, score float64, note string, emit hifi.Emit) {
	r, im := l.r, &l.Image
	m := l.measure(o, tr)
	guesses, domain := l.name(m)
	if l.misplaced(o, domain) {
		return
	}

	// The place: the middle of the object is found to a fraction of a detail,
	// and worse for large things of which a part may be dark or hidden.
	centre := math.Hypot(0.3*l.res, 0.02*o.Length+0.08*o.Length*(1-o.Visible))
	sizeSigma := math.Hypot(0.3*l.res, 0.025*m.length) // what it can know of that
	if box := l.box(o.X, o.Y, m); box[0] <= 0 || box[1] <= 0 || box[2] >= float64(im.Width) || box[3] >= float64(im.Height) {
		sizeSigma = math.Hypot(sizeSigma, 0.05*m.length) // cut off by the edge
	}
	gsd := max(im.GSD, 1e-3)
	x, y := o.X+centre/gsd*r.NormFloat64(), o.Y+centre/gsd*r.NormFloat64()
	lon, lat := l.ToGround(x, y)
	// What stands above the ground leans away from a camera and towards a radar.
	// The classifier takes that back for the height that its guesses have, on a
	// terrain model that is 3 m off.
	const terrain = 3.0
	tan := math.Tan(max(5, min(85, im.Grazing)) * geo.Deg)
	lean := -1 / tan // metres towards the sensor for each metre of height
	if l.sar {
		lean = tan
	}
	high, spread := seenHeight(guesses)
	sb, cb := math.Sincos(im.LookBearing * geo.Deg)
	k := lean * (terrain*r.NormFloat64() - high)
	lon, lat = geo.Step(lon, lat, l.Shift[0]+k*sb, l.Shift[1]+k*cb)
	v := im.GeoSigma*im.GeoSigma + sizeSigma*sizeSigma
	q := lean * lean * (terrain*terrain + spread*spread)
	cov := geo.Cov3{v + q*sb*sb, q * sb * cb, 0, v + q*cb*cb, 0, terrain * terrain}
	if l.sar && domain == "maritime" {
		// A radar places what moves towards it at speed u wrong by u R/V along its
		// track (Cumming and Wong, Digital Processing of SAR Data, 2005): some ten
		// metres for a boat that only rocks at its berth. Things under way are off
		// by far more, and no classifier tells.
		const rocking = 0.12 // m/s
		at := geo.ToECEF(lon, lat, 0)
		e := geo.ENU(lon, lat)
		track := im.Platform.Vel.Mul(&e)
		if level := math.Hypot(track[0], track[1]); level > 0 {
			d := rocking * im.Platform.Pos.Sub(at).Norm() / im.Platform.Vel.Norm() / level
			te, tn := d*track[0], d*track[1]
			cov[0], cov[1], cov[3] = cov[0]+te*te, cov[1]+te*tn, cov[3]+tn*tn
		}
	}
	alt := world.Height(lon, lat) + terrain*r.NormFloat64()

	c.count++
	out := feed.Classified{Header: feed.Header{ID: fmt.Sprintf("cls-%07d", c.count), Feed: feed.Classification, Collected: im.Collected,
		Available: l.ready.Add(time.Duration(r.Float64() * 5 * float64(time.Second))).Truncate(time.Millisecond), Sensor: "ATR-" + strings.ToUpper(im.Kind)},
		Image: im.ID, ImageKey: l.Key, Box: l.box(x, y, m),
		Position: feed.FromENU(tidy(lon, 7), tidy(lat, 7), tidy(alt, 1), cov),
		Heading:  tidy(m.heading, 1), Length: tidy(m.length, 1), Width: tidy(m.width, 1),
		Domain: domain, Classes: guesses, Confidence: tidy(confidence(score), 3)}
	it := hifi.Item{Header: out.Header, Ext: "json", Data: func() ([]byte, error) { return json.Marshal(out) }, Note: note}
	if o.Entity != "" {
		it.Entities = []string{o.Entity}
	}
	emit(it)
}

func tidy(x float64, n int) float64 {
	k := math.Pow10(n)
	return math.Round(x*k) / k
}

// confidence that there is an object at all, from the detector's score. The line
// was fitted to what the simulator produces, as one calibrates a real detector
// on labelled images (Platt scaling). docs/hifi/checks/reports.py checks it.
func confidence(score float64) float64 {
	const a, b = -0.3, 2.3
	return 1 / (1 + math.Exp(-(a + b*min(score, 2))))
}

// box is the upright rectangle around the measured outline, inside the image.
func (l *look) box(x, y float64, m measured) [4]float64 {
	sh, ch := math.Sincos(m.heading * geo.Deg)
	ax, ay := l.pixels(x, y, m.length/2*sh, m.length/2*ch)
	bx, by := l.pixels(x, y, m.width/2*ch, -m.width/2*sh)
	hx, hy := math.Abs(ax)+math.Abs(bx)+1, math.Abs(ay)+math.Abs(by)+1
	w, h := float64(l.Image.Width), float64(l.Image.Height)
	in := func(v, top float64) float64 { return tidy(max(0, min(top, v)), 1) }
	return [4]float64{in(x-hx, w), in(y-hy, h), in(x+hx, w), in(y+hy, h)}
}

// hash seeds what stays the same about one entity in every image.
func hash(s string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(s))
	return rand.New(rand.NewPCG(h.Sum64(), 5))
}

func sortGuesses(g []feed.Guess) {
	slices.SortStableFunc(g, func(a, b feed.Guess) int {
		switch {
		case a.Prob > b.Prob:
			return -1
		case a.Prob < b.Prob:
			return 1
		}
		return 0
	})
}
