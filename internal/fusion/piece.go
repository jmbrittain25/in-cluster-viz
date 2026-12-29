package fusion

import (
	"math"
	"sort"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Hit is one detection, cut down to what the fusion needs of it.
type Hit struct {
	ID      string
	Obs     Obs
	Mode    wire.Kind // what the radar searched for
	Dwell   string
	Alt     float64
	AltSD   float64
	Water   float64 // share of its uncertainty that lies on water
	RCS     float64
	raw     *feed.Detection // until its look is taken
	look    *Look
	course  float64  // when the look was taken
	ev      Evidence // of the look, once it was used
	arrived float64
	next    float64 // when to look for its entity again
	bogus   float64 // probability of a false alarm, by the gate
}

func seconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// NewHit reads a detection.
func NewHit(d *feed.Detection) *Hit {
	c := d.Position.ENU()
	h := &Hit{ID: d.ID, Mode: wire.ParseKind(d.Mode), Dwell: d.Dwell, Alt: d.Position.Alt, AltSD: math.Sqrt(c[5]), RCS: d.RCS, raw: d, arrived: seconds(d.Available)}
	sb, cb := math.Sincos(d.LookBearing * geo.Deg)
	sg, cg := math.Sincos(d.Grazing * geo.Deg)
	h.Obs = Obs{T: seconds(d.Collected), Lon: d.Position.Lon, Lat: d.Position.Lat, R: [3]float64{c[0] + 4, c[1], c[3] + 4},
		HasRate: true, Rate: d.RangeRate, UE: -sb * cg, UN: -cb * cg}
	// Things sway and turn during a look, and what climbs has some rate of that.
	climb := 0.2
	if h.Mode == wire.Air {
		climb = 5
	}
	h.Obs.RRate = d.RateSigma*d.RateSigma + 0.3*0.3 + climb*climb*sg*sg
	if h.Mode == wire.Air {
		h.Water = 0.5 // says nothing
	} else {
		h.Water = Water(d.Position.Lon, d.Position.Lat, h.Obs.R)
	}
	return h
}

// Piece is a stretch of a track that surely is one entity: tracks are cut where
// the tracker had to guess, and the fusion decides anew what belongs together.
type Piece struct {
	ID    string
	Track string
	Part  int // number of the piece within its track
	Hits  []*Hit
	Kind  wire.Kind
	Path  []Kin // smoothed, one for each hit
	Looks Evidence
	Ev    Evidence // all that the piece says about class and size
	Speed float64
	Sides []Side // the sides that the radars saw
	done  bool   // no more hits will come
	known bool   // a round has given it to an entity
	next  *Piece // the part of its track that comes after it
	steps []Step
	tip   Kin // of a plain filter over the hits, to judge the next one
}

func (p *Piece) Start() *Kin { return &p.Path[0] }
func (p *Piece) End() *Kin   { return &p.Path[len(p.Path)-1] }

// within is how motion is modelled inside a piece, by domain.
var within = [4]Motion{
	wire.Unknown:  {600, 14, true},
	wire.Ground:   {600, 14, true},
	wire.Maritime: {5400, 6, true},
	wire.Air:      {1500, 150, true},
}

var startSpeed = [4]float64{14, 14, 6, 150}

// follow filters and smooths the hits. Most of the time things go straight, and
// now and then they turn hard: after a first pass, the noise of each step is set
// to what the step itself shows, as for a process with heavy tails.
func (p *Piece) follow() {
	n := len(p.Hits)
	m := within[p.Kind]
	noise := make([]float64, n)
	for i := range noise {
		noise[i] = 0.25
	}
	for pass := range 3 {
		p.steps = p.steps[:0]
		var k Kin
		for i, h := range p.Hits {
			mi := m
			mi.Sigma *= math.Sqrt(noise[i])
			if i == 0 {
				k = Begin(&h.Obs, startSpeed[p.Kind])
				p.steps = append(p.steps, Step{k, k, mi})
				continue
			}
			pred := k.Predict(h.Obs.T, mi)
			k = pred
			k.Update(&h.Obs)
			p.steps = append(p.steps, Step{pred, k, mi})
		}
		p.Path = Smooth(p.steps)
		if pass == 2 {
			break
		}
		const nu = 1.5
		for i := 1; i < n; i++ {
			dt := p.Path[i].T - p.Path[i-1].T
			if dt < 0.5 {
				continue
			}
			_, q := m.step(dt)
			a, b := &p.Path[i-1], &p.Path[i]
			d := (sq(b.VE-a.VE) + sq(b.VN-a.VN) + 0.5*(a.P[2][2]+a.P[3][3])) / q[2][2]
			noise[i] = clamp((nu*0.25+d)/(nu+2), 0.02, 6)
		}
	}
	var v []float64
	for i := range p.Path {
		v = append(v, p.Path[i].Speed())
	}
	sort.Float64s(v)
	p.Speed = v[len(v)*3/4]
}

func sq(x float64) float64 { return x * x }

// At is the state at any time within the piece.
func (p *Piece) At(t float64) Kin {
	i := sort.Search(len(p.Path), func(i int) bool { return p.Path[i].T >= t })
	if i == len(p.Path) {
		return *p.End()
	}
	if i == 0 || p.Path[i].T == t {
		return p.Path[i]
	}
	// Between two hits: predict from the one before and correct by the one after,
	// as the smoother would have done with a stage there.
	post := p.steps[i-1].Post
	m := p.steps[i].M
	mid := post.Predict(t, m)
	pred := mid.Predict(p.Path[i].T, m)
	return back(&mid, &pred, &p.Path[i], m)
}

// Side sums up the looks at one side of a thing.
type Side struct {
	Az  float64 `json:"azimuth_deg"` // from the bow, 0 to 180: left and right look the same
	El  float64 `json:"elevation_deg"`
	N   int     `json:"looks"`
	RCS float64 `json:"rcs_dbsm"` // mean of the decibels
}

// release frees the profiles once no more hits will come. What they said stays.
func (p *Piece) release() {
	for _, h := range p.Hits {
		h.raw, h.look, h.ev = nil, nil, nil
	}
}

// Tune holds the numbers that decide how much features count. They are learned
// from labelled data; the defaults are the ones learned so far.
type Tune struct {
	HRRTrust float64 // power of the likelihood of one profile's shape
	Repeat   float64 // correlation of the evidence of looks from the same side
	SideDeg  float64 // how far apart sides must be to count as different
	Across   float64 // correlation of the evidence of different sides
}

var DefaultTune = Tune{HRRTrust: 0.25, Repeat: 0.5, SideDeg: 10, Across: 0.1}

const looksPerSide = 3

// weigh gathers the evidence of all hits on class and size.
func (p *Piece) weigh(libs Libraries, tu Tune) {
	type side struct {
		n    int
		hits []int
	}
	sides := map[int]*side{}
	for i, h := range p.Hits {
		// The course becomes clearer as the piece grows: look again if it moved.
		k := &p.Path[i]
		course, doubt := k.Course(), k.CourseDoubt()
		if h.look == nil || math.Abs(math.Remainder(course-h.course, 2*math.Pi)) > 0.05 || h.look.Doubt > 5 && doubt < 0.8*h.look.Doubt*geo.Deg {
			l := Prepare(h.raw, course, doubt)
			h.look, h.course, h.ev = &l, course, nil
		}
		b := int(h.look.Az/tu.SideDeg) + 1000*int(h.look.El/15)
		s := sides[b]
		if s == nil {
			s = &side{}
			sides[b] = s
		}
		s.n++
		s.hits = append(s.hits, i)
	}
	p.Looks, p.Sides = NewEvidence(), nil
	for _, b := range keys(sides) {
		s := sides[b]
		// A few looks, spread over the time, stand for the rest.
		use := s.hits
		if len(use) > looksPerSide {
			use = []int{s.hits[0], s.hits[s.n/2], s.hits[s.n-1]}
		}
		w := effective(float64(s.n), tu.Repeat) / float64(len(use))
		sum := Side{N: s.n}
		for _, i := range s.hits {
			h := p.Hits[i]
			sum.Az += h.look.Az / float64(s.n)
			sum.El += h.look.El / float64(s.n)
			sum.RCS += h.RCS / float64(s.n)
		}
		p.Sides = append(p.Sides, sum)
		for _, i := range use {
			h := p.Hits[i]
			if h.ev == nil {
				h.ev = libs.For(h.raw.HRR.Bandwidth).Evidence(h.look, tu.HRRTrust)
			}
			p.Looks.Add(h.ev, w)
		}
	}
	n := float64(len(sides))
	scale := effective(n, tu.Across) / n
	for i := range p.Looks {
		p.Looks[i] *= scale
	}
	p.Ev = append(NewEvidence()[:0], p.Looks...)
	p.Ev.Add(SpeedEvidence(p.Speed, math.Sqrt((p.End().P[2][2]+p.End().P[3][3])/2)), 1)
	water := NewEvidence()
	air := 0
	for _, h := range p.Hits {
		if h.Mode == wire.Air {
			air++
		} else {
			water.Add(TerrainEvidence(h.Water), 1)
		}
	}
	if g := len(p.Hits) - air; g > 0 {
		p.Ev.Add(water, effective(float64(g), 0.3)/float64(g))
	}
	p.Ev.Add(modeEvidence(float64(air)/float64(len(p.Hits))), 1)
}

// modeEvidence: the search for aircraft sees only what flies, and the searches
// of the surface mostly what does not.
func modeEvidence(air float64) Evidence {
	e := NewEvidence()
	for i, c := range Cells {
		k := &Classes[c.Class]
		p := 0.01
		if k.Kind == wire.Air {
			p = 0.93
		} else if k.ID == Other {
			p = 0.5
		}
		e[i] = air*math.Log(p) + (1-air)*math.Log(1-p)
	}
	return e
}

// effective is how many independent pieces of evidence n correlated ones make.
func effective(n, rho float64) float64 { return n / (1 + (n-1)*rho) }

// CourseDoubt is one sigma of the course in radians.
func (k *Kin) CourseDoubt() float64 {
	v := max(k.Speed(), 0.1)
	return min(math.Sqrt(max((k.P[2][2]+k.P[3][3])/2, 0))/v, 2)
}

func keys[V any](m map[int]V) []int {
	o := make([]int, 0, len(m))
	for k := range m {
		o = append(o, k)
	}
	sort.Ints(o)
	return o
}

// Cut says how tracks are split into pieces: after this many seconds without a
// hit, by domain, or where one step fits badly.
type Cut struct {
	Gap  [4]float64
	Odd  float64 // squared distance of a hit from the prediction
	Most int     // hits in one piece
	// Close is how near the next best choice of the tracker must have been, if the
	// tracker says so.
	Close float64
}

var DefaultCut = Cut{Gap: [4]float64{400, 400, 1200, 240}, Odd: 25, Most: 400, Close: 1}

// splitAt decides whether hit h opens a new piece after p.
func (c *Cut) splitAt(p *Piece, h *Hit) bool {
	last := p.Hits[len(p.Hits)-1]
	dt := h.Obs.T - last.Obs.T
	if dt > c.Gap[p.Kind] || len(p.Hits) >= c.Most {
		return true
	}
	k := p.tip.Predict(h.Obs.T, within[p.Kind])
	_, d2 := k.Update(&h.Obs)
	return d2 > c.Odd
}

// lead brings the plain filter up to date with hit i, the newest.
func (p *Piece) lead(i int) {
	o := &p.Hits[i].Obs
	if i == 0 {
		p.tip = Begin(o, startSpeed[p.Kind])
		return
	}
	p.tip = p.tip.Predict(o.T, within[p.Kind])
	p.tip.Update(o)
}

// Finish brings path and evidence up to date with the hits.
func (p *Piece) Finish(libs Libraries, tu Tune) {
	p.follow()
	p.weigh(libs, tu)
}

// Around is the state at a time, and how far that is from the nearest hit.
func (p *Piece) Around(t float64) (k Kin, wait float64, ok bool) {
	n := len(p.Path)
	if n == 0 {
		return k, 0, false
	}
	i := sort.Search(n, func(i int) bool { return p.Path[i].T >= t })
	switch {
	case i == n:
		wait = t - p.Path[n-1].T
		return p.End().Predict(t, within[p.Kind]), wait, true
	case i == 0:
		wait = p.Path[0].T - t
		return p.Start().Back(t, within[p.Kind]), wait, true
	}
	return p.At(t), min(t-p.Path[i-1].T, p.Path[i].T-t), true
}
