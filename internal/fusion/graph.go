package fusion

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Node is something seen of one entity over a stretch of time in which nothing
// else can be the same entity: a piece of a track, or an object in an image.
type Node struct {
	ID   string
	Dom  wire.Kind
	A, B Kin      // at its start and at its end
	Ev   Evidence // own and heard
	Size int      // hits, as a measure of weight

	Piece  *Piece
	Image  *Sighting
	Prints []Print // emitters heard while it was seen
	Loose  []*Hit  // detections around that time that no track had taken
	own    Evidence
	heard  Evidence
	hint   *Node // the piece that the tracker had before it in the same track

	self    float64 // log evidence on its own
	place   float64 // log density of things like it here, per m² and (m/s)²
	rate    float64 // log of how many such nodes begin a second
	ent     *Entity
	preds   []edge // nodes that it may go on from, best first
	succs   []*Node
	fits    map[*Stream]*fit
	streams []*Stream     // those that it fits well
	counts  map[*Node]int // how often each predecessor was drawn; nil key: none
	draws   int
}

type edge struct {
	from *Node
	kin  float64 // log ratio of kinematics and waiting, against a new entity
}

// Stream is what one address reported: positions with an identity.
type Stream struct {
	ID      string // system and address
	First   string // its first file
	Reports []Kin
	Ev      Evidence
	Dom     wire.Kind
	Prints  []Print
	Loose   []*Hit
	said    Evidence
	heard   Evidence
	self    float64
	ent     *Entity
	fitting []*Node // nodes that fit
	version int
	added   [][]float64 // by version, the times of the reports that came with it
	since   float64     // matches with nodes that end before this are not thought over
	counts  map[*Entity]int
	last    *feed.Report
}

// fit is how a node and a stream go together.
type fit struct {
	version int
	before  int // the last report before the node, or -1
	after   int // the first one after it, or -1
	inside  bool
	in, out float64
	good    bool
	from    float64 // times of the reports before and after: news between them count
	to      float64
}

// holds says that no report came in since that would change the fit.
func (f *fit) holds(s *Stream) bool {
	for _, ts := range s.added[min(f.version, len(s.added)):] {
		for _, t := range ts {
			if t >= f.from && t <= f.to {
				return false
			}
		}
	}
	return true
}

// Entity is a hypothesis: these nodes, and this stream, are one thing.
type Entity struct {
	ID     string
	Nodes  []*Node // in order of time
	Stream *Stream
	score  float64
	dirty  bool  // score is out of date
	whole  *span // sums over all nodes, nil if out of date
	moved  int   // the sweep that last changed it
}

// touch says that something about the entity has changed.
func (e *Entity) touch() { e.dirty, e.whole = true, nil }

// Graph holds all hypotheses that are open and the current best choice.
type Graph struct {
	L        *Learned
	prior    Evidence
	Now      float64
	Nodes    []*Node
	Streams  map[string]*Stream
	Entities map[*Entity]bool
	first    float64
	starts   *starts
	Use      Uses
	Forget   float64 // seconds without a sign of an entity after which it can't come back
	prints   *prints
	seq      int
	told     map[*Entity]told // what the outside knows
	sweeps   int
}

// Uses turns kinds of evidence off, to measure what each brings.
type Uses struct {
	Features bool // size, RCS and HRR, speed and terrain
	Reports  bool
	Images   bool
	Signals  bool
}

func NewGraph(l *Learned, u Uses) *Graph {
	return &Graph{L: l, prior: l.Prior(), Streams: map[string]*Stream{}, Entities: map[*Entity]bool{}, starts: newStarts(), Use: u, Forget: 12 * 3600, prints: newPrints(), told: map[*Entity]told{}}
}

const (
	maxPreds   = 10
	otherLand  = -4.0 // log chance that an entity changes domain between nodes
	leastMatch = -7.0
	touch      = 5.0 // seconds that nodes of one entity may overlap
	neverBack  = 0.15
)

var topSpeed = [4]float64{40, 40, 25, 300}

// starts knows where nodes begin, to say how special a place is.
type starts struct {
	cells map[[3]int][][2]float64
	n     [4]int
	from  float64
	to    float64
}

func newStarts() *starts { return &starts{cells: map[[3]int][][2]float64{}} }

const cellDeg = 0.2

func (s *starts) add(k *Kin, d wire.Kind) {
	c := [3]int{int(d), int(math.Floor(k.Lon / cellDeg)), int(math.Floor(k.Lat / cellDeg))}
	s.cells[c] = append(s.cells[c], [2]float64{k.Lon, k.Lat})
	s.n[d]++
	if s.from == 0 || k.T < s.from {
		s.from = k.T
	}
	s.to = max(s.to, k.T)
}

// density is the share of all starts of a domain in each m² around a place.
func (s *starts) density(k *Kin, d wire.Kind) float64 {
	const area = 1.2e12 // of the whole region
	const enough = 12
	x, y := int(math.Floor(k.Lon/cellDeg)), int(math.Floor(k.Lat/cellDeg))
	var dist []float64
	for i := -2; i <= 2; i++ {
		for j := -2; j <= 2; j++ {
			for _, p := range s.cells[[3]int{int(d), x + i, y + j}] {
				e, n := geo.Offset(k.Lon, k.Lat, p[0], p[1])
				dist = append(dist, math.Hypot(e, n))
			}
		}
	}
	n := float64(s.n[d] + 1)
	r := 36000.0
	c := 0.0
	if len(dist) >= enough {
		sort.Float64s(dist)
		r = clamp(dist[enough-1], 500, 36000)
	}
	for _, v := range dist {
		if v <= r {
			c++
		}
	}
	return 0.97*c/n/(math.Pi*r*r) + 0.03/area
}

func (s *starts) rate(d wire.Kind) float64 {
	return float64(s.n[d]+1) / max(s.to-s.from, 1800)
}

// fresh is the share of nodes at time t that start an entity not seen before.
// At the beginning everything is new.
func (g *Graph) fresh(t float64, d wire.Kind) float64 {
	f := g.L.Fresh[d]
	return f + (1-f)*math.Exp(-(t-g.first)/2400)
}

// Add puts a node into the graph, on its own at first. Call Connect after all
// that changed are in.
func (g *Graph) Add(n *Node) {
	if g.first == 0 || n.A.T < g.first {
		g.first = n.A.T
	}
	g.Nodes = append(g.Nodes, n)
	g.starts.add(&n.A, n.Dom)
	n.fits = map[*Stream]*fit{}
	n.counts = map[*Node]int{}
	g.alone([]*Node{n}, nil)
}

func (g *Graph) alone(nodes []*Node, s *Stream) *Entity {
	g.seq++
	e := &Entity{ID: fmt.Sprintf("F%06d", g.seq), Nodes: nodes, Stream: s, dirty: true}
	for _, n := range nodes {
		n.ent = e
	}
	if s != nil {
		s.ent = e
	}
	g.Entities[e] = true
	return e
}

// settle computes what a node is worth on its own.
func (g *Graph) settle(n *Node) {
	n.self = logSum(n.Ev, g.prior)
	u := usual[n.Dom]
	sv := math.Sqrt((n.A.P[2][2] + n.A.P[3][3]) / 2)
	s := math.Hypot(u, sv)
	n.place = math.Log(g.starts.density(&n.A, n.Dom)) + gauss(n.A.VE, s) + gauss(n.A.VN, s)
	n.rate = math.Log(g.starts.rate(n.Dom) * g.fresh(n.A.T, n.Dom))
}

// link is the worth of going on from a to b instead of b being new. domains
// that differ are possible for few things.
func (g *Graph) link(a, b *Node) float64 {
	dt := b.A.T - a.B.T
	dom := b.Dom
	pen := 0.0
	if a.Dom != b.Dom {
		pen = otherLand
		if a.Dom == wire.Air {
			dom = wire.Air
		}
	}
	if a.Image != nil && b.Image != nil && a.Image.Image == b.Image.Image {
		return math.Inf(-1)
	}
	again, _ := g.L.Waits(dt, a.Dom)
	k := g.L.Kinematic*(g.L.Density(&a.B, &b.A, dom)-b.place) + again - b.rate + pen + g.L.Join
	if b.hint == a {
		k += g.L.Hint
	}
	return k
}

// Connect finds the possible matches of nodes that are new or changed.
func (g *Graph) Connect(changed []*Node) {
	for _, n := range changed {
		g.settle(n)
	}
	type match struct {
		a, b *Node
		k    float64
	}
	try := func(out []match, a, b *Node) []match {
		dt := b.A.T - a.B.T
		if dt < -touch || dt > g.Forget || a == b {
			return out
		}
		reach := (max(dt, 0)+90)*topSpeed[max(a.Dom, b.Dom)] + 3000
		if math.Abs(a.B.Lat-b.A.Lat)*110e3 > reach || geo.Distance(a.B.Lon, a.B.Lat, b.A.Lon, b.A.Lat) > reach {
			return out
		}
		if k := g.link(a, b); k > leastMatch {
			out = append(out, match{a, b, k})
		}
		return out
	}
	isNew := map[*Node]bool{}
	for _, n := range changed {
		isNew[n] = true
		for _, p := range n.preds {
			p.from.succs = slices.DeleteFunc(p.from.succs, func(x *Node) bool { return x == n })
		}
		for _, x := range n.succs {
			x.preds = slices.DeleteFunc(x.preds, func(e edge) bool { return e.from == n })
		}
		n.preds, n.succs = nil, nil
	}
	found := make([][]match, len(changed))
	parallel(len(changed), func(i int) {
		n := changed[i]
		for _, o := range g.Nodes {
			found[i] = try(found[i], o, n)
			if !isNew[o] {
				found[i] = try(found[i], n, o)
			}
		}
	})
	touched := map[*Node]bool{}
	for i, ms := range found {
		touched[changed[i]] = true
		for _, m := range ms {
			m.b.preds = append(m.b.preds, edge{m.a, m.k})
			m.a.succs = append(m.a.succs, m.b)
			touched[m.b] = true
		}
	}
	for n := range touched {
		n.ent.touch()
		slices.SortFunc(n.preds, func(a, b edge) int { return cmp.Or(cmp.Compare(b.kin, a.kin), cmp.Compare(a.from.ID, b.from.ID)) })
		if len(n.preds) > maxPreds {
			// Keep the best by all that is known, not only by kinematics.
			if g.Use.Features {
				key := map[*Node]float64{}
				for _, p := range n.preds {
					key[p.from] = p.kin + g.L.Feature*clamp(g.pair(p.from, n), -maxFeature, maxFeature)
				}
				slices.SortStableFunc(n.preds, func(a, b edge) int { return cmp.Compare(key[b.from], key[a.from]) })
			}
			for _, p := range n.preds[maxPreds:] {
				p.from.succs = slices.DeleteFunc(p.from.succs, func(x *Node) bool { return x == n })
			}
			n.preds = n.preds[:maxPreds]
		}
	}
}

func (n *Node) kinFrom(a *Node) (float64, bool) {
	for i := range n.preds {
		if n.preds[i].from == a {
			return n.preds[i].kin, true
		}
	}
	return 0, false
}

// fit compares a node with a stream. Reports are far better placed than radar,
// so the stream is the reference: the node must lie where the stream was.
func (g *Graph) fit(n *Node, s *Stream) *fit {
	f := n.fits[s]
	if f != nil && f.holds(s) {
		if f.version != s.version { // the same reports, but at other places in the list
			f.version = s.version
			if f.before >= 0 {
				f.before = sort.Search(len(s.Reports), func(i int) bool { return s.Reports[i].T >= n.A.T }) - 1
			}
			if f.after >= 0 {
				f.after = sort.Search(len(s.Reports), func(i int) bool { return s.Reports[i].T > n.B.T })
			}
		}
		return f
	}
	f = &fit{version: s.version, before: -1, after: -1, from: math.Inf(-1), to: math.Inf(1)}
	n.fits[s] = f
	r := s.Reports
	lo := sort.Search(len(r), func(i int) bool { return r[i].T >= n.A.T })
	hi := sort.Search(len(r), func(i int) bool { return r[i].T > n.B.T })
	f.before = lo - 1
	if hi < len(r) {
		f.after, f.to = hi, r[hi].T
	}
	if lo > 0 {
		f.from = r[lo-1].T
	}
	pen := 0.0
	if s.Dom != n.Dom && s.Dom != wire.Unknown {
		pen = otherLand / 2
	}
	if hi > lo {
		f.inside = true
		const most = 8
		step := max(1, (hi-lo+most-1)/most)
		best, others, worst := math.Inf(-1), 0.0, math.Inf(1)
		for i := lo; i < hi; i += step {
			k := n.A
			if n.Piece != nil {
				k = n.Piece.At(r[i].T)
			}
			sum := k.P.add(&r[i].P)
			for j := range 2 {
				sum[j][j] += 15 * 15
				sum[j+2][j+2] += 0.5 * 0.5
			}
			d := r[i].minus(&k)
			den := gauss4(d, &sum)
			a, b, c := sum[0][0], sum[0][1], sum[1][1]
			q := (d[0]*d[0]*c - 2*d[0]*d[1]*b + d[1]*d[1]*a) / (a*c - b*b)
			miss := min(0, -(q-6)/4)
			others += miss
			worst = min(worst, miss)
			if den > best {
				best = den
			}
		}
		f.in = best + max(others, -30) + pen
	} else {
		if f.before >= 0 {
			f.in = g.L.Density(&r[f.before], &n.A, n.Dom) + pen
		}
		if f.after >= 0 {
			f.out = g.L.Density(&n.B, &r[f.after], n.Dom)
			if f.before >= 0 {
				f.out -= g.L.Density(&r[f.before], &r[f.after], s.dom(n))
			} else {
				f.out -= n.place // about the density of the first report in itself
				f.out += pen
			}
		}
	}
	v := g.L.Kinematic * f.out
	if f.inside || f.before >= 0 {
		v += g.L.Kinematic * (f.in - n.place)
	}
	f.good = (f.inside || f.before >= 0 && n.A.T-r[f.before].T < g.Forget || f.after >= 0 && r[f.after].T-n.B.T < g.Forget) && v-math.Log(3600)-n.rate > leastMatch
	return f
}

func (s *Stream) dom(n *Node) wire.Kind {
	if s.Dom == wire.Unknown {
		return n.Dom
	}
	return s.Dom
}

// Report adds reports of one address, in any order.
func (g *Graph) Report(id, first string, dom wire.Kind, reports []Kin, ev Evidence) *Stream {
	s := g.Streams[id]
	if s == nil {
		s = &Stream{ID: id, First: first, Dom: dom, Ev: NewEvidence(), heard: NewEvidence(), said: NewEvidence()}
		g.Streams[id] = s
		g.alone(nil, s)
	}
	s.Reports = append(s.Reports, reports...)
	slices.SortFunc(s.Reports, func(a, b Kin) int { return cmp.Compare(a.T, b.T) })
	if ev != nil {
		s.said = ev
		s.Ev = sum(s.said, s.heard)
	}
	s.self = logSum(s.Ev, g.prior)
	s.version++
	var ts []float64
	for i := range reports {
		ts = append(ts, reports[i].T)
	}
	s.added = append(s.added, ts)
	s.ent.touch()
	return s
}

// before is the time of the last report before t.
func (s *Stream) before(t float64) float64 {
	i := sort.Search(len(s.Reports), func(i int) bool { return s.Reports[i].T >= t })
	if i == 0 {
		return math.Inf(-1)
	}
	return s.Reports[i-1].T
}

// Match finds which nodes fit a stream.
func (g *Graph) Match(s *Stream, nodes []*Node) {
	for _, n := range nodes {
		had := slices.Index(s.fitting, n)
		var good bool
		if g.near(n, s) {
			good = g.fit(n, s).good
		}
		if good && had < 0 {
			s.fitting = append(s.fitting, n)
			n.streams = append(n.streams, s)
		} else if !good && had >= 0 {
			s.fitting = slices.Delete(s.fitting, had, had+1)
			n.streams = slices.DeleteFunc(n.streams, func(x *Stream) bool { return x == s })
		}
	}
}

func (g *Graph) near(n *Node, s *Stream) bool {
	r := s.Reports
	i := sort.Search(len(r), func(i int) bool { return r[i].T >= n.A.T })
	for _, j := range [2]int{i - 1, i} {
		if j < 0 || j >= len(r) {
			continue
		}
		k := &n.A
		dt := math.Abs(r[j].T - n.A.T)
		if r[j].T > n.B.T {
			k, dt = &n.B, r[j].T-n.B.T
		}
		if geo.Distance(n.A.Lon, n.A.Lat, r[j].Lon, r[j].Lat) > (math.Abs(r[j].T-n.A.T)+90)*topSpeed[n.Dom]+2000 {
			return false
		}
		if r[j].T >= n.A.T && r[j].T <= n.B.T {
			if n.Piece == nil {
				dt = 0
			} else {
				at := n.Piece.At(r[j].T)
				k, dt = &at, 0
			}
		}
		if dt > g.Forget {
			continue
		}
		if geo.Distance(k.Lon, k.Lat, r[j].Lon, r[j].Lat) > (dt+90)*topSpeed[n.Dom]+2000 {
			return false
		}
	}
	return true
}

// kinematics is the worth of a chain of nodes with a stream against every node
// being an entity of its own.
func (g *Graph) kinematics(nodes []*Node, s *Stream) float64 {
	sum := 0.0
	for j, n := range nodes {
		var prev *Node
		if j > 0 {
			prev = nodes[j-1]
		}
		var f *fit
		if s != nil {
			f = g.fit(n, s)
		}
		if f != nil && (f.inside || f.before >= 0 && (prev == nil || s.Reports[f.before].T > prev.B.T)) {
			wait := 3600.0
			if prev != nil {
				again, _ := g.L.Waits(n.A.T-prev.B.T, prev.Dom)
				wait = math.Exp(-again)
			}
			sum += g.L.Kinematic*(f.in-n.place) - math.Log(wait) - n.rate
			if f.inside && prev != nil && n.hint == prev {
				sum += g.L.Hint
			}
		} else if prev != nil {
			k, ok := n.kinFrom(prev)
			if !ok {
				k = leastMatch - 8
			}
			sum += k
		}
		if f != nil && !f.inside && f.after >= 0 {
			r := s.Reports[f.after].T
			if j == len(nodes)-1 || nodes[j+1].A.T > r || g.fit(nodes[j+1], s).inside {
				sum += g.L.Kinematic * clamp(f.out, -40, 20)
				if (j == 0 || f.before >= 0 && s.Reports[f.before].T > prev.B.T) && f.before < 0 {
					sum -= math.Log(3600) + n.rate
				}
			}
		}
	}
	if k := len(nodes); k > 0 {
		sum += g.ends(nodes[k-1])
	}
	return sum
}

// ends is the log chance that a node is the last that was seen of an entity.
func (g *Graph) ends(n *Node) float64 {
	_, not := g.L.Waits(g.Now-n.B.T, n.Dom)
	return addLog(math.Log(1-neverBack)+not, math.Log(neverBack))
}

// span is a run of nodes with the sum of their evidence.
type span struct {
	nodes []*Node
	ev    Evidence
	self  float64
}

func (g *Graph) spanOf(nodes []*Node) span {
	s := span{nodes: nodes}
	if g.Use.Features {
		s.ev = NewEvidence()
		for _, n := range nodes {
			s.ev.Add(n.Ev, 1)
			s.self += n.self
		}
	}
	return s
}

// all sums up a whole entity.
func (g *Graph) all(e *Entity) *span {
	if e.whole == nil {
		s := g.spanOf(e.Nodes)
		e.whole = &s
	}
	return e.whole
}

// split sums up the first k nodes of an entity, and the others.
func (g *Graph) split(e *Entity, k int) (a, b span) {
	all := g.all(e)
	rest := func(s *span, nodes []*Node) span {
		o := span{nodes: nodes, self: all.self - s.self}
		if len(nodes) == 0 {
			return g.spanOf(nil) // exactly nothing
		}
		if s.ev != nil {
			o.ev = NewEvidence()
			for i := range o.ev {
				o.ev[i] = all.ev[i] - s.ev[i]
			}
		}
		return o
	}
	if 2*k <= len(e.Nodes) {
		a = g.spanOf(e.Nodes[:k])
		return a, rest(&a, e.Nodes[k:])
	}
	b = g.spanOf(e.Nodes[k:])
	return rest(&b, e.Nodes[:k]), b
}

// pair is how much better two nodes fit one entity than two, by their features.
func (g *Graph) pair(a, b *Node) float64 {
	var sum [600]float64
	s := Evidence(sum[:len(a.Ev)])
	copy(s, a.Ev)
	s.Add(b.Ev, 1)
	return logSum(s, g.prior) - a.self - b.self
}

// worth of the entity made of span a, then b, with stream s.
func (g *Graph) worth(a, b *span, s *Stream) float64 {
	na, nb := len(a.nodes), 0
	nodes := a.nodes
	if b != nil {
		nb = len(b.nodes)
		if na > 0 && nb > 0 && b.nodes[0].A.T < a.nodes[na-1].B.T-touch {
			return math.Inf(-1)
		}
		if nb > 0 {
			nodes = slices.Concat(a.nodes, b.nodes)
		}
	}
	v := g.kinematics(nodes, s) + g.fingerprints(nodes, s)
	if g.Use.Features && na+nb > 0 && (na+nb > 1 || s != nil) {
		sum := NewEvidence()
		copy(sum, a.ev)
		self := a.self
		if nb > 0 {
			sum.Add(b.ev, 1)
			self += b.self
		}
		if s != nil {
			sum.Add(s.Ev, 1)
			self += s.self
		}
		// Evidence is limited by how many joins it speaks for: one bad look must
		// not outweigh everything, nor many good ones hide a wrong link.
		joins := float64(na + nb - 1)
		if s != nil {
			joins++
		}
		v += g.L.Feature * clamp(logSum(sum, g.prior)-self, -maxFeature*joins, maxFeature*joins)
	}
	return v
}

// standing is the worth of an entity as it is now.
func (g *Graph) standing(e *Entity) float64 {
	if e.dirty {
		e.score, e.dirty = 0, false
		if len(e.Nodes) > 0 {
			e.score = g.worth(g.all(e), nil, e.Stream)
		}
	}
	return e.score
}
