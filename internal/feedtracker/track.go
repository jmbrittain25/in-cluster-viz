package feedtracker

import (
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// measurement is what a track remembers of a file, to filter again when a late
// one belongs before it.
type measurement struct {
	t             float64
	kind          wire.Kind
	is            [4]float64 // likelihood of each domain
	lon, lat, alt float64
	cov           geo.Cov3 // local axes
	vel           [3]velocity
	radar         bool
	still         bool   // it reported that it does not move
	dwell         uint64 // hash of its id
}

// velocity is one measured component: along a direction in local axes.
type velocity struct{ e, n, u, z, sigma float64 }

func (m *measurement) observation() observation {
	o := observation{t: m.t, kind: m.kind, is: m.is, lon: m.lon, lat: m.lat, alt: m.alt}
	o.place(m.cov)
	for _, v := range m.vel {
		if v.sigma > 0 {
			o.velocity(v.e, v.n, v.u, v.z, v.sigma)
		}
	}
	return o
}

// packed is an estimate without the half of the covariances that mirrors the other.
type packed struct {
	t      float64
	m      [2][27]float64
	mu     [2]float64
	domain [4]float32
}

func pack(e *estimate) packed {
	p := packed{t: e.t, mu: e.mu}
	for i := range e.domain {
		p.domain[i] = float32(e.domain[i])
	}
	for i := range e.m {
		g, o := &e.m[i], &p.m[i]
		copy(o[:], []float64{g.lon, g.lat, g.alt, g.v[0], g.v[1], g.v[2]})
		k := 6
		for a := range 6 {
			k += copy(o[k:], g.p[a][a:])
		}
	}
	return p
}

func (p *packed) estimate() estimate {
	e := estimate{t: p.t, mu: p.mu}
	for i := range e.domain {
		e.domain[i] = float64(p.domain[i])
	}
	for i := range e.m {
		g, o := &e.m[i], &p.m[i]
		g.lon, g.lat, g.alt, g.v = o[0], o[1], o[2], [3]float64{o[3], o[4], o[5]}
		k := 6
		for a := range 6 {
			for b := a; b < 6; b++ {
				g.p[a][b], g.p[b][a] = o[k], o[k]
				k++
			}
		}
	}
	return e
}

type entry struct {
	m     measurement
	after packed // the belief once m is in
}

// Bounds on what a track remembers.
const (
	keepSeconds = 6 * 3600
	keepEntries = 128
)

type track struct {
	id        string
	seq       int // points written
	hits      int
	radar     int // hits by radar
	born      float64
	arrived   float64 // when the last file of it came
	confirmed bool
	coasting  bool
	dead      bool // dropped, and kept only for late files
	score     float64
	past      []entry
	cut       bool // older entries were forgotten
	belief    belief
	close     map[string]float64 // sources since the last point that nearly went elsewhere
	features  FeatureState       // nil if the tracker does not estimate them
	fastest   float64            // highest speed that is sure

	// what crosses worked out last, and from what: it is asked far more often
	// than the belief changes
	judged        belief
	judgedFastest float64
	classes       []float64

	address, system, name string
	strikes               int     // reports of the address that did not fit
	vouched               float64 // time of the newest report of the address that did

	written float64 // when the last point was
	dirty   bool
	sources []string
	said    string // class, kind and name in the last point

	// for a quick look: where it was last, and one sigma
	last            float64
	lon, lat, sigma float64
	vmax            float64
	box             [4]float64 // west, south, east, north of the past
}

func (t *track) now() estimate { return t.past[len(t.past)-1].after.estimate() }

// before is the index of the last entry not later than s, or -1.
func (t *track) before(s float64) int {
	return sort.Search(len(t.past), func(i int) bool { return t.past[i].m.t > s }) - 1
}

// insert adds a measurement at its own time and filters again whatever came
// after it, so the order in which files arrive does not matter.
func (t *track) insert(m measurement) {
	i := t.before(m.t) + 1
	if i == 0 && t.cut {
		return // from before everything that is remembered
	}
	t.past = slices.Insert(t.past, i, entry{m: m})
	t.refilter(i)
	t.trim()
}

func (t *track) refilter(i int) {
	var e estimate
	if i > 0 {
		e = t.past[i-1].after.estimate()
	}
	for ; i < len(t.past); i++ {
		o := t.past[i].m.observation()
		if i == 0 {
			e = begin(&o)
		} else {
			e.predict(dynamicsFor(e.kind(), o.kind), o.t)
			e.correct(&o)
		}
		t.past[i].after = pack(&e)
	}
	t.summarise(&e)
}

func (t *track) summarise(e *estimate) {
	g := e.merged()
	t.last, t.lon, t.lat = e.t, g.lon, g.lat
	t.sigma = math.Sqrt(g.p[0][0] + g.p[1][1])
	t.vmax = domains[e.kind()].vmax
	if v, s := math.Hypot(g.v[0], g.v[1]), math.Sqrt((g.p[3][3]+g.p[4][4])/2); v-s > t.fastest {
		t.fastest = v - s
	}
	t.box = [4]float64{180, 90, -180, -90}
	for i := range t.past {
		m := &t.past[i].m
		t.box = [4]float64{min(t.box[0], m.lon), min(t.box[1], m.lat), max(t.box[2], m.lon), max(t.box[3], m.lat)}
	}
}

func (t *track) trim() {
	n := max(len(t.past)-keepEntries, 0)
	for n < len(t.past)-1 && t.past[n].m.t < t.last-keepSeconds {
		n++
	}
	if n > 0 {
		t.past = slices.Delete(t.past, 0, n)
		t.cut = true
	}
}

// near says quickly whether the track could have been near a place at time s.
func (t *track) near(lon, lat, s, reach float64) bool {
	n := (lat - t.lat) * 111e3
	east := 111e3 * math.Cos(lat*geo.Deg)
	if s >= t.last {
		r := reach + 5*t.sigma + (s-t.last)*t.vmax
		e := (lon - t.lon) * east
		return n < r && n > -r && e < r && e > -r
	}
	r := reach + 5*t.sigma
	if first := t.past[0].m.t; s < first {
		r += (first - s) * t.vmax
	} else if len(t.past) > 1 {
		r += 600 * t.vmax // the way between two hits may bulge
	}
	return lon > t.box[0]-r/east && lon < t.box[2]+r/east && lat > t.box[1]-r/111e3 && lat < t.box[3]+r/111e3
}

// match is how well an observation fits a track at its own time.
type match struct {
	d2, logL     float64
	course, wide float64 // course and its sigma in radians at that time
	speed        float64
}

// match compares an observation with the belief before and with the belief
// after it, whichever exist, and returns the worse. It does not change the track.
func (t *track) match(o *observation) (m match) {
	i := t.before(o.t)
	m.logL = math.Inf(1)
	for j := max(i, 0); j <= i+1 && j < len(t.past); j++ {
		e := t.past[j].after.estimate()
		was := e.kind()
		p := 1.0
		if o.kind != wire.Unknown {
			p = 0
			for _, k := range kinds {
				p += e.domain[k] * o.is[k]
			}
		}
		before := e
		e.predict(dynamicsFor(was, o.kind), o.t)
		if e.far(o) {
			return match{d2: math.Inf(1), logL: math.Inf(-1)}
		}
		d2, l := e.correct(o)
		if p < 0.5 && d2 <= o.gate() {
			p = max(p, t.crosses(&before, o.kind)) // some things change domain
		}
		if l += math.Log(p + 1e-4); l < m.logL {
			g := e.merged()
			m.d2, m.logL = d2, l
			m.speed = math.Hypot(g.v[0], g.v[1])
			m.course = math.Atan2(g.v[0], g.v[1])
			m.wide = math.Sqrt((g.p[3][3]+g.p[4][4])/2) / max(m.speed, 0.1)
		}
	}
	return
}

// crosses is the chance that a track is of a class that also moves in domain k,
// other than the one that it is in now.
func (t *track) crosses(e *estimate, k wire.Kind) float64 {
	if !slices.Equal(t.belief, t.judged) || t.fastest != t.judgedFastest {
		t.judged, t.judgedFastest = append(t.judged[:0], t.belief...), t.fastest
		b, _ := t.identity(e)
		t.classes = b.probabilities()
	}
	p := 0.0
	for i, w := range t.classes {
		if c := &classList[i]; c.Also != wire.Unknown && (c.Kind == k || c.Also == k) {
			p += w / 2
		}
	}
	return p
}

// radarNear says whether radar saw it within some seconds of s.
func (t *track) radarNear(s, within float64) bool {
	for i := t.before(s + within); i >= 0 && t.past[i].m.t >= s-within; i-- {
		if t.past[i].m.radar {
			return true
		}
	}
	return false
}

// stillAt says whether the thing itself said last, before s, that it stands
// still. Radar sees only what moves, so a detection there is of something else, or
// of the start of a new journey, which gets a track of its own until the next
// report joins the two.
func (t *track) stillAt(s float64) bool {
	i := t.before(s)
	return i >= 0 && t.past[i].m.still
}

// radarAfter says whether radar saw it after s.
func (t *track) radarAfter(s float64) bool {
	for i := len(t.past) - 1; i >= 0 && t.past[i].m.t > s; i-- {
		if t.past[i].m.radar {
			return true
		}
	}
	return false
}

// together says whether one dwell saw both tracks.
func (t *track) together(o *track) bool {
	for i, j := 0, 0; i < len(t.past) && j < len(o.past); {
		a, b := &t.past[i].m, &o.past[j].m
		switch {
		case a.radar && b.radar && a.dwell == b.dwell:
			return true
		case a.t < b.t:
			i++
		default:
			j++
		}
	}
	return false
}

// identity combines what was gathered on the class with the domain it moves in
// and the highest speed it reached. It gives both the classes and the domain:
// what reflects like a tanker is no lorry, whatever the radar searched for.
func (t *track) identity(e *estimate) (belief, wire.Kind) {
	b := make(belief, len(classList))
	var sum [4]float64
	for i := range b {
		c := &classList[i]
		all := 0.0
		for _, k := range kinds {
			p := math.Exp(t.belief[i]) * (e.domain[k] + 1e-4) * kindIs(c, k) * (speedFit(c, k, t.fastest) + 1e-3)
			sum[k] += p
			all += p
		}
		b[i] = math.Log(all + 1e-30)
	}
	b.settle()
	best := wire.Ground
	for _, k := range kinds {
		if sum[k] > sum[best] {
			best = k
		}
	}
	return b, best
}

// join makes one track of two that are the same thing: the past of both,
// filtered in order. The older id lives on; the other track is returned.
func join(a, b *track) (keep, gone *track) {
	if b.born < a.born || b.born == a.born && b.id < a.id {
		a, b = b, a
	}
	a.past = append(a.past, b.past...)
	slices.SortStableFunc(a.past, func(x, y entry) int { return cmp.Compare(x.m.t, y.m.t) })
	a.refilter(0)
	a.cut = a.cut || b.cut
	a.trim()
	a.hits, a.radar = a.hits+b.hits, a.radar+b.radar
	a.arrived = max(a.arrived, b.arrived)
	a.fastest = max(a.fastest, b.fastest)
	a.confirmed = a.confirmed || b.confirmed
	for i := range a.belief {
		a.belief[i] += b.belief[i]
	}
	a.belief.settle()
	if a.features == nil {
		a.features = b.features
	} else if b.features != nil {
		a.features.Join(b.features)
	}
	if a.address == "" {
		a.address, a.system, a.name, a.strikes = b.address, b.system, b.name, 0
	}
	a.vouched = max(a.vouched, b.vouched)
	a.sources, b.sources = append(a.sources, b.sources...), nil
	for id, lead := range b.close {
		a.doubt(id, lead, math.Inf(1))
	}
	b.close = nil
	return a, b
}

// point describes the track for the output. s is the time of the state.
func (t *track) point(e estimate, status string) feed.TrackPoint {
	b, k := t.identity(&e)
	g := e.merged()
	p := feed.TrackPoint{Classes: b.guesses(), Name: t.name, Status: status, Hits: t.hits, Sources: t.sources, Close: t.close}
	if t.address != "" {
		p.Names = []string{t.address}
	}
	t.describe(&p)
	p.ID, p.Kind, p.State = t.id, k, g.state(e.t)
	if status != "dropped" {
		ahead := []float64{5, 10, 20, 30}
		if k == wire.Air {
			ahead = []float64{2, 5, 10, 15}
		}
		from, motion := e.t, e.kind()
		for _, m := range ahead {
			e.predict(motion, from+m*60)
			g := e.merged()
			p.Projected = append(p.Projected, g.state(e.t))
		}
	}
	return p
}
