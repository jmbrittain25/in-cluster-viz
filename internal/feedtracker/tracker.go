package feedtracker

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Tracker turns measurements, given in order of availability, into track
// points. It knows no other time than that of the files, so the same files give
// the same points whenever it runs. It is not safe for concurrent use.
type Tracker struct {
	now    float64 // availability of the newest file
	first  float64 // availability of the first file
	next   float64 // when to sweep next
	live   []*track
	gone   []*track // dropped, for late files
	byAddr map[string]*track
	dwells []*dwell
	still  stills
	out    []Point

	// Scorer, if set, takes the place of the tracker's own comparison of size and
	// strength: it gives the log likelihood ratio that a detection belongs to a
	// track, from features alone, never from place or speed. course is that of
	// the track in radians from north, sigma its uncertainty. One that always
	// gives 0 leaves a purely kinematic tracker.
	Scorer func(track string, d *feed.Detection, course, sigma float64) float64

	// Eager is added to every score of a detection: above zero, the tracker takes
	// detections more readily, which keeps tracks whole and mixes more of them up.
	// It is for comparisons at the same purity.
	Eager float64

	// Close makes track points name the detections for which another choice was
	// less than this much worse. Zero says nothing.
	Close float64

	features Features // nil unless tracks carry them: see Use
}

// Point is one track point with the id of its file.
type Point struct {
	File string
	feed.TrackPoint
}

// dwell gathers the detections of one look, which are assigned together.
type dwell struct {
	id   string
	last float64
	dets []*feed.Detection
}

const (
	sweepEvery = 5  // seconds
	pointEvery = 15 // seconds of one track between two points without news
	dwellWait  = 2  // seconds after its last detection until a dwell counts as complete
)

// lifecycle of tracks by domain, in seconds and metres.
type life struct {
	tentative float64 // without a second or third hit
	coastSaid float64 // until the output says coasting
	coast     float64 // until dropped
	reported  float64 // the same for one that reports itself, counted from the last arrival
	maxSigma  float64
	density   float64 // things per m² (air: per m³) where there are some
	unknown   float64 // share of them that has no track, once the tracker has settled
}

var lives = [4]life{
	wire.Ground:   {600, 300, 1800, 7200, 8e3, 3e-8, 0.6},
	wire.Maritime: {1800, 1800, 3 * 3600, 6 * 3600, 15e3, 1e-9, 0.2},
	wire.Air:      {420, 240, 1200, 7200, 50e3, 5e-14, 0.3},
}

func NewTracker() *Tracker {
	return &Tracker{byAddr: map[string]*track{}, still: stills{}}
}

func seconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// Add takes one decoded file and returns the points that fell due, in order.
func (tr *Tracker) Add(v any) []Point {
	switch v := v.(type) {
	case *feed.Detection:
		tr.advance(seconds(v.Available))
		i := slices.IndexFunc(tr.dwells, func(d *dwell) bool { return d.id == v.Dwell && d.dets[0].Mode == v.Mode })
		if i < 0 {
			i = len(tr.dwells)
			tr.dwells = append(tr.dwells, &dwell{id: v.Dwell})
		}
		d := tr.dwells[i]
		d.dets, d.last = append(d.dets, v), tr.now
	case *feed.Report:
		tr.advance(seconds(v.Available))
		tr.report(v)
	case *feed.Signal:
		tr.advance(seconds(v.Available))
		tr.signal(v)
	case *feed.Classified:
		tr.advance(seconds(v.Available))
		tr.classified(v)
	}
	return tr.take()
}

// Finish uses what still waits for the rest of its dwell.
func (tr *Tracker) Finish() []Point {
	tr.flush(math.Inf(1))
	return tr.take()
}

func (tr *Tracker) take() []Point {
	o := tr.out
	tr.out = nil
	return o
}

// Count gives confirmed tracks, tentative ones and still objects.
func (tr *Tracker) Count() (confirmed, tentative, still int) {
	for _, t := range tr.live {
		if t.confirmed {
			confirmed++
		} else {
			tentative++
		}
	}
	return confirmed, tentative, tr.still.count()
}

func (tr *Tracker) advance(t float64) {
	if tr.next == 0 {
		tr.first, tr.next = t, math.Ceil(t/sweepEvery)*sweepEvery
	}
	for ; tr.next <= t; tr.next += sweepEvery {
		tr.now = max(tr.now, tr.next)
		tr.flush(tr.next)
		tr.sweep()
	}
	tr.now = max(tr.now, t)
	tr.flush(t)
}

// flush assigns the dwells that are complete by time t.
func (tr *Tracker) flush(t float64) {
	keep := tr.dwells[:0]
	for _, d := range tr.dwells {
		if t > d.last+dwellWait {
			tr.assign(d.dets)
		} else {
			keep = append(keep, d)
		}
	}
	clear(tr.dwells[len(keep):])
	tr.dwells = keep
}

// chi-square, 99.9 %, by degrees of freedom.
var gates = [...]float64{0, 10.8, 13.8, 16.3, 18.5, 20.5, 22.5}

func (o *observation) gate() float64 {
	return gates[o.n] // of a thing on the surface one is not used, mostly
}

// background is the log density of things that no track knows yet. It falls in
// the first hour, as most of what moves gets a track.
func (tr *Tracker) background(o *observation) float64 {
	k := o.kind
	if k == wire.Unknown {
		k = wire.Maritime
	}
	l := math.Log(lives[k].density)
	l += math.Log(lives[k].unknown + (1-lives[k].unknown)*math.Exp((tr.first-tr.now)/1200))
	s := domains[k].start
	for _, r := range o.rows[3:o.n] {
		h := math.Sqrt(r.h[3]*r.h[3] + r.h[4]*r.h[4] + r.h[5]*r.h[5])
		x := r.z / h / s
		l -= 0.5*x*x + math.Log(s*math.Sqrt(2*math.Pi))
	}
	return l
}

// domainIs is the likelihood of the domains for a sensor that is mostly right
// about one. Unknown gives them all the same.
func domainIs(k wire.Kind, sure float64) (is [4]float64) {
	for _, o := range kinds {
		switch {
		case k == wire.Unknown:
			is[o] = 1
		case k == o:
			is[o] = sure
		default:
			is[o] = (1 - sure) / 2
		}
	}
	return
}

// whereabouts tells the domain of a detection. Radar knows what flies. For the
// rest the map decides, not the search mode: a dwell on the sea near the coast
// sees the coast road too. The map is geography that anyone has, not truth of
// the simulation.
func whereabouts(mode string, lon, lat, east, north float64) (wire.Kind, [4]float64) {
	if k := wire.ParseKind(mode); k == wire.Air {
		return k, domainIs(k, 0.95)
	}
	water := 0.0
	for _, d := range [9][2]float64{{0, 0}, {1, 0}, {-1, 0}, {0, 1}, {0, -1}, {0.7, 0.7}, {-0.7, 0.7}, {0.7, -0.7}, {-0.7, -0.7}} {
		if x, y := geo.Step(lon, lat, d[0]*east, d[1]*north); world.IsWater(x, y) {
			water += 1.0 / 9
		}
	}
	k := wire.Ground
	if water > 0.5 {
		k = wire.Maritime
	}
	return k, [4]float64{wire.Ground: 0.05 + 0.9*(1-water), wire.Maritime: 0.05 + 0.9*water, wire.Air: 0.03}
}

// fromReportOnly is how much better, as a logarithm, a detection must fit a
// track that ends in a self report. Taking the wrong one gives it a wrong name.
const fromReportOnly = 5

func hash(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

func fromDetection(d *feed.Detection, l *radarLook) measurement {
	p := &d.Position
	r := geo.ENU(p.Lon, p.Lat)
	m := measurement{t: seconds(d.Collected), lon: p.Lon, lat: p.Lat, alt: p.Alt, cov: p.ENU(), radar: true}
	m.dwell = hash(d.Dwell)
	m.kind, m.is = whereabouts(d.Mode, p.Lon, p.Lat, math.Sqrt(m.cov[0]), math.Sqrt(m.cov[3]))
	// The range is that of the echo as a whole, which is not the middle of the
	// target: off by some part of its extent, by the side that the radar sees.
	b, c := math.Sincos(l.bearing)
	off := 1 + 0.25*l.extent
	m.cov[0], m.cov[1], m.cov[3] = m.cov[0]+off*off*b*b, m.cov[1]+off*off*b*c, m.cov[3]+off*off*c*c
	los := geo.ToECEF(p.Lon, p.Lat, p.Alt).Sub(d.Platform.Pos)
	u := los.Scale(1 / los.Norm()).Mul(&r)
	// Things sway, turn and roll within a dwell; the radar's own figure knows
	// only the noise.
	m.vel[0] = velocity{u[0], u[1], u[2], d.RangeRate, math.Hypot(d.RateSigma, 0.3)}
	return m
}

// assign gives each detection of a dwell to the track that explains it best,
// no track to two, so that the whole dwell is most likely (global nearest
// neighbour). What is left starts new tracks.
func (tr *Tracker) assign(dets []*feed.Detection) {
	type option struct {
		t    *track
		gain float64
		m    match
	}
	slices.SortFunc(dets, func(a, b *feed.Detection) int { return strings.Compare(a.ID, b.ID) })
	n := len(dets)
	ms, obs, looks := make([]measurement, n), make([]observation, n), make([]radarLook, n)
	options := make([][]option, n)
	first, last := math.Inf(1), math.Inf(-1)
	for i, d := range dets {
		looks[i] = look(d)
		ms[i] = fromDetection(d, &looks[i])
		obs[i] = ms[i].observation()
		first, last = min(first, ms[i].t), max(last, ms[i].t)
	}
	users := map[*track][]int{} // detections that a track could take
	for _, t := range tr.live {
		if t.dead {
			continue
		}
		for i := range obs {
			o := &obs[i]
			reach := 5 * math.Sqrt(ms[i].cov[0]+ms[i].cov[3])
			if o.kind == wire.Air {
				reach += 1000
			}
			if !t.near(o.lon, o.lat, o.t, reach) || t.stillAt(o.t) {
				continue
			}
			m := t.match(o)
			if m.d2 > o.gate() {
				continue
			}
			gain := m.logL - tr.background(o)
			if !t.confirmed {
				gain--
			}
			if !t.past[len(t.past)-1].m.radar {
				// Known only from a report that came late: wait for reports of
				// the time when radar saw it, which tell far better who it is.
				gain -= fromReportOnly
			}
			gain += tr.Eager
			if tr.Scorer != nil || gain > -4 {
				gain += tr.compare(t, dets[i], &looks[i], o, &m)
			}
			if gain > 0 {
				options[i] = append(options[i], option{t, gain, m})
				users[t] = append(users[t], i)
			}
		}
	}
	// Detections that compete for no common track are separate problems.
	done := make([]bool, n)
	for i := range n {
		if done[i] {
			continue
		}
		done[i] = true
		group, column, tracks := []int{i}, map[*track]int{}, []*track{}
		for g := 0; g < len(group); g++ {
			for _, op := range options[group[g]] {
				if _, ok := column[op.t]; ok {
					continue
				}
				column[op.t] = len(tracks)
				tracks = append(tracks, op.t)
				for _, j := range users[op.t] {
					if !done[j] {
						done[j] = true
						group = append(group, j)
					}
				}
			}
		}
		cost := make([][]float64, len(group))
		for a, j := range group {
			cost[a] = make([]float64, len(tracks)+len(group))
			for c := range cost[a] {
				cost[a][c] = 1e6
			}
			cost[a][len(tracks)+a] = 0 // stays without a track
			for _, op := range options[j] {
				cost[a][column[op.t]] = -op.gain
			}
		}
		for a, c := range assign(cost) {
			j := group[a]
			if c >= len(tracks) {
				tr.begin(dets[j], &ms[j], &looks[j])
				continue
			}
			for _, op := range options[j] {
				if op.t == tracks[c] {
					tr.hit(op.t, ms[j], dets[j].ID)
					if tr.Close > 0 {
						// Next best: a new track, another track, or another detection.
						next := 0.0
						for _, x := range options[j] {
							if x.t != op.t {
								next = max(next, x.gain)
							}
						}
						for _, k := range users[op.t] {
							for _, x := range options[k] {
								if k != j && x.t == op.t {
									next = max(next, x.gain)
								}
							}
						}
						op.t.doubt(dets[j].ID, op.gain-next, tr.Close)
					}
					op.t.score += op.gain
					op.t.belief.add(looks[j].fit(op.m.course, op.m.wide), op.t.lookPower())
					if f := op.t.features; f != nil {
						f.Take(dets[j], op.m.course, op.m.wide)
					}
					tr.check(op.t)
				}
			}
		}
	}
}

// lookPower is how much one more radar look says about the class: looks of the
// same thing from much the same side repeat each other, so many looks together
// must not outweigh a good image or the thing's own word.
func (t *track) lookPower() float64 { return 0.5 / (1 + float64(t.radar)/3) }

// resembles compares the size and strength of a detection with what the track
// is taken for, against those of anything in the same search mode.
func (tr *Tracker) resembles(t *track, l *radarLook, k wire.Kind, m *match) float64 {
	fit := l.fit(m.course, m.wide)
	var a, b, sa, sb float64
	for i, p := range t.belief.probabilities() {
		w := kindIs(&classList[i], k)
		b += w * fit[i]
		sb += w
		a += p * w * fit[i]
		sa += p * w
	}
	gain := min(max(math.Log((a/sa+1e-9)/(b/sb+1e-9)), -3), 2)
	if t.address != "" { // it said what it is, and sa is how far that is at home there
		gain += min(math.Log(2*sa), 0)
	}
	return gain
}

func trackID(letter, id string) string {
	_, rest, ok := strings.Cut(id, "-")
	if !ok {
		rest = id
	}
	return letter + rest
}

func (tr *Tracker) begin(d *feed.Detection, m *measurement, l *radarLook) {
	t := &track{id: trackID("T", d.ID), born: m.t, belief: newBelief()}
	tr.live = append(tr.live, t)
	tr.hit(t, *m, d.ID)
	t.belief.add(l.fit(0, 9), t.lookPower())
	if tr.features != nil {
		t.features = tr.features.New()
		t.features.Take(d, 0, 9)
	}
}

// hit gives a measurement to a track.
func (tr *Tracker) hit(t *track, m measurement, id string) {
	t.insert(m)
	t.hits++
	if m.radar {
		t.radar++
	}
	t.arrived = tr.now
	t.coasting = false
	t.dirty = true
	t.sources = append(t.sources, id)
}

// check confirms a track that has earned it, and writes a point if due.
func (tr *Tracker) check(t *track) {
	if t.dead {
		return
	}
	if !t.confirmed && (t.hits >= 3 && t.score > 6 || t.address != "") {
		t.confirmed = true
		if o := tr.continues(t); o != nil {
			t = tr.unite(o, t)
		}
		tr.write(t)
		return
	}
	tr.due(t)
}

// due writes a point if there is news, or if the last one is old enough.
func (tr *Tracker) due(t *track) {
	if t.confirmed && t.dirty && (tr.now-t.written >= pointEvery || t.saying() != t.said) {
		tr.write(t)
	}
}

// saying is what makes a point worth writing at once.
func (t *track) saying() string {
	e := t.now()
	b, k := t.identity(&e)
	s := k.String() + "|" + t.name + "|" + t.address + "|"
	if g := b.guesses(); len(g) > 0 && g[0].Prob > 0.5 {
		s += g[0].Name
	}
	return s
}

func (tr *Tracker) write(t *track) {
	tr.emit(t, t.point(t.now(), "confirmed"))
}

func (tr *Tracker) emit(t *track, p feed.TrackPoint) {
	t.seq++
	t.written, t.dirty, t.sources, t.close, t.said = tr.now, false, nil, nil, t.saying()
	tr.publish(p, t.seq)
}

// continues finds the track that a newly confirmed one goes on with: one that
// would now be in the same place with the same velocity. It was lost before the
// new one began, or both share an object. Two detections in one dwell are two
// things, so tracks that were seen together stay apart. What says that it stands
// still is not what moves here.
func (tr *Tracker) continues(n *track) *track {
	e := n.now()
	g := e.merged()
	// The new track as one measurement of place and velocity at its latest time.
	m := measurement{t: e.t, kind: e.kind(), is: e.domain, lon: g.lon, lat: g.lat, alt: g.alt,
		cov: geo.Cov3{g.p[0][0], g.p[0][1], g.p[0][2], g.p[1][1], g.p[1][2], g.p[2][2]}}
	m.vel[0] = velocity{1, 0, 0, g.v[0], math.Sqrt(g.p[3][3])}
	m.vel[1] = velocity{0, 1, 0, g.v[1], math.Sqrt(g.p[4][4])}
	o := m.observation()
	var best *track
	gain, second := 0.0, 0.0
	for _, t := range tr.live {
		if t == n || t.dead || !t.confirmed || t.together(n) || n.address != "" && t.address != "" || !t.near(o.lon, o.lat, o.t, 5*n.sigma) || t.stillAt(o.t) {
			continue
		}
		mt := t.match(&o)
		if mt.d2 > o.gate() {
			continue
		}
		if l := mt.logL - tr.background(&o) + t.alike(n); l > gain {
			best, second, gain = t, gain, l
		} else if l > second {
			second = l
		}
	}
	if gain-second < 1.5 {
		return nil
	}
	return best
}

// drop ends a track, with a last point if there were others.
func (tr *Tracker) drop(t *track) {
	if t.dead {
		return
	}
	if t.seq > 0 {
		tr.emit(t, t.point(t.now(), "dropped"))
	}
	t.dead = true
}

// sweep drops and forgets, and writes points that waited.
func (tr *Tracker) sweep() {
	keep := tr.live[:0]
	for _, t := range tr.live {
		if !t.dead {
			tr.age(t)
		}
		switch {
		case !t.dead:
			keep = append(keep, t)
		case t.confirmed:
			tr.gone = append(tr.gone, t)
		}
	}
	clear(tr.live[len(keep):])
	tr.live = keep
	if math.Mod(tr.next, 60) != 0 {
		return
	}
	left := tr.gone[:0]
	for _, t := range tr.gone {
		if t.dead && tr.now-max(t.last, t.arrived) < keepSeconds {
			left = append(left, t)
		} else if t.dead && tr.byAddr[t.address] == t {
			delete(tr.byAddr, t.address)
		}
	}
	clear(tr.gone[len(left):])
	tr.gone = left
	tr.still.forget(tr)
}

func (tr *Tracker) age(t *track) {
	idle := tr.now - t.last
	var k wire.Kind
	if idle > 60 {
		e := t.now()
		k = e.kind()
	}
	l := &lives[max(k, wire.Ground)]
	if !t.confirmed {
		if idle > l.tentative {
			t.dead = true
		}
		return
	}
	tr.due(t)
	if idle < 60 || math.Mod(tr.next, 30) != 0 {
		return
	}
	if t.address != "" && tr.now-t.arrived < l.reported {
		return // more reports are on their way
	}
	if idle > l.coast {
		tr.drop(t)
		return
	}
	e := t.now()
	e.predict(k, tr.now)
	g := e.merged()
	if math.Sqrt(max(g.p[0][0], g.p[1][1])) > l.maxSigma {
		tr.drop(t)
	} else if idle > l.coastSaid && !t.coasting {
		t.coasting = true
		tr.emit(t, t.point(e, "coasting"))
	}
}

// publish stamps a point. Its time of issue is that of the newest file used.
func (tr *Tracker) publish(p feed.TrackPoint, seq int) {
	p.Issued = int64(math.Round(tr.now * 1000))
	tr.out = append(tr.out, Point{fmt.Sprintf("%s-%d", p.ID, seq), p})
}

// fit is how well an observation fits a track, with the gain over the background.
type fit struct {
	t    *track
	gain float64
	match
}

// fits lists the tracks, live or gone, that an observation from the past may
// belong to, best first.
func (tr *Tracker) fits(o *observation, reach float64, ok func(*track) bool) []fit {
	var out []fit
	for _, list := range [2][]*track{tr.live, tr.gone} {
		for _, t := range list {
			if !t.confirmed || len(t.past) == 0 || !t.near(o.lon, o.lat, o.t, reach) || !ok(t) {
				continue
			}
			m := t.match(o)
			if g := m.logL - tr.background(o); m.d2 <= o.gate() && g > 0 {
				out = append(out, fit{t, g, m})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b fit) int { return cmp.Compare(b.gain, a.gain) })
	return out
}

// clearly says whether the first of some fits is much better than the second.
func clearly(f []fit) bool {
	return len(f) == 1 || len(f) > 1 && f[0].gain-f[1].gain > 3
}
