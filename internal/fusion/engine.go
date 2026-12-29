package fusion

import (
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Config of the fusion.
type Config struct {
	Uses Uses
	Cut  Cut
	// Every is the time between two rounds of matching, in seconds.
	Every float64
	// Draws is how many sweeps of the sampler each round makes.
	Draws int
	Seed  uint64
	// Forget is how long an entity without a sign is remembered, in seconds. One
	// that reports itself is known by its address for ever.
	Forget float64
	// Trace, if set, hears how much each round has to do.
	Trace func(pieces, nodes, streams int)
	// OnlyPieces makes nodes but does not match them, to prepare for learning.
	OnlyPieces bool
	// Count keeps count, during the rounds, of how often each match comes up. Set
	// it to have probabilities at any time.
	Count bool
	// Told, if set, is called at the end of every round.
	Told func()
}

func DefaultConfig() Config {
	return Config{Uses: Uses{true, true, true, true}, Cut: DefaultCut, Every: 300, Draws: 2, Seed: 1, Forget: 12 * 3600}
}

// Engine is the fusion layer. Give it files and track points in the order in
// which they became available; it never looks ahead.
type Engine struct {
	Config
	Learned *Learned
	Libs    Libraries
	Graph   *Graph
	cutter  *Cutter
	now     float64
	next    float64
	changed map[*Piece]bool
	nodes   map[*Piece]*Node
	lastOf  map[string]*Node // by track, the node of its newest piece
	reports map[string][]*feed.Report
	images  []*feed.Classified
	signals []*Heard
	loose   []*Hit
	Matched []Attached // interceptions that found their carrier
	rounds  int
	rnd     *rand.Rand
	hook    *hook // nil unless the tracker asks for scores
}

// Advise makes ready for Score.
func (e *Engine) Advise() {
	e.hook = &hook{map[string]*Template{}, map[string]Evidence{}}
}

// again is how long before anything new, in seconds, matches with an address
// are thought over once more. What is older stays, unless news of then comes in.
const again = 3600

func NewEngine(cfg Config, l *Learned, libs Libraries) *Engine {
	g := NewGraph(l, cfg.Uses)
	if cfg.Forget > 0 {
		g.Forget = cfg.Forget
	}
	return &Engine{Config: cfg, Learned: l, Libs: libs, Graph: g, cutter: NewCutter(cfg.Cut, l.Gate),
		changed: map[*Piece]bool{}, nodes: map[*Piece]*Node{}, lastOf: map[string]*Node{}, reports: map[string][]*feed.Report{},
		rnd: rand.New(rand.NewPCG(cfg.Seed, 99))}
}

// Advance moves the clock and runs the rounds that fall due.
func (e *Engine) Advance(now float64) {
	if e.next == 0 {
		e.next = now + e.Every
	}
	for now >= e.next {
		e.now = e.next
		e.Round()
		e.next += e.Every
	}
	e.now = max(e.now, now)
}

// Add takes one file of a feed, or a *feed.TrackPoint.
func (e *Engine) Add(v any) {
	switch v := v.(type) {
	case *feed.Detection:
		e.Advance(seconds(v.Available))
		e.cutter.Detect(v)
	case *feed.TrackPoint:
		e.Advance(float64(v.Issued) / 1000)
		for _, p := range e.cutter.Track(v) {
			e.changed[p] = true
			if e.hook != nil {
				e.hook.follow(e, p)
			}
		}
	case *feed.Report:
		e.Advance(seconds(v.Available))
		if e.Uses.Reports {
			k := v.System + ":" + v.Address
			e.reports[k] = append(e.reports[k], v)
		}
	case *feed.Classified:
		e.Advance(seconds(v.Available))
		if e.Uses.Images {
			e.images = append(e.images, v)
		}
	case *feed.Signal:
		e.Advance(seconds(v.Available))
		if e.Uses.Signals {
			h := e.Learned.hear(v)
			e.signals = append(e.signals, h)
			e.Graph.prints.add(h.print)
		}
	}
}

// parallel runs f for each index on all processors.
func parallel(n int, f func(i int)) {
	var g errgroup.Group
	g.SetLimit(runtime.GOMAXPROCS(0))
	const chunk = 8
	for a := 0; a < n; a += chunk {
		g.Go(func() error {
			for i := a; i < min(n, a+chunk); i++ {
				f(i)
			}
			return nil
		})
	}
	g.Wait()
}

// Fresh lists what the tracker has seen since the last round and no entity has
// taken yet. Until then the word of the tracker stands: these are entities of
// their own.
func (e *Engine) Fresh() (o []*Piece) {
	for p := range e.changed {
		if !p.known {
			o = append(o, p)
		}
	}
	return
}

// Now is the newest state of a piece, from a plain filter.
func (p *Piece) Now() Kin { return p.tip }

// Ahead moves a state forward as the tracker would.
func (p *Piece) Ahead(t float64) Kin { return p.tip.Predict(t, within[p.Kind]) }

// Round takes in all that is new and thinks again about what it touches.
func (e *Engine) Round() {
	g := e.Graph
	g.Now = e.now
	if e.hook != nil {
		clear(e.hook.recent)
	}
	pieces := make([]*Piece, 0, len(e.changed))
	for p := range e.changed {
		pieces = append(pieces, p)
	}
	sortPieces(pieces)
	clear(e.changed)
	parallel(len(pieces), func(i int) { pieces[i].Finish(e.Libs, e.Learned.Tune) })
	var fresh []*Node
	for _, p := range pieces {
		if p.done {
			p.release()
		}
		n := e.nodes[p]
		if n == nil {
			n = &Node{ID: p.ID, Piece: p}
			if last := e.lastOf[p.Track]; last != nil && last.Piece.Part == p.Part-1 {
				n.hint = last
			}
			e.lastOf[p.Track] = n
			e.nodes[p] = n
			p.known = true
		}
		n.Dom, n.A, n.B, n.own, n.Size = p.Kind, *p.Start(), *p.End(), p.Ev, len(p.Hits)
		n.Ev = sum(n.own, n.heard)
		if n.ent == nil {
			g.Add(n)
		}
		clear(n.fits)
		n.ent.touch()
		fresh = append(fresh, n)
	}
	for _, c := range e.images {
		s, ev := NewSighting(c)
		dom := wire.Maritime
		if Water(s.Position.Lon, s.Position.Lat, [3]float64{100, 0, 100}) < 0.5 {
			dom = wire.Ground
		}
		n := &Node{ID: c.ID, Image: s, Dom: dom, A: s.Position, B: s.Position, Ev: ev, own: ev, Size: 1}
		g.Add(n)
		fresh = append(fresh, n)
	}
	e.images = nil
	if e.OnlyPieces {
		return
	}
	g.Connect(fresh)
	var streams []*Stream
	var news []*Stream
	heard := map[*Stream]float64{} // since when there is something new
	for _, k := range sortedKeys(e.reports) {
		var ks []Kin
		rs := e.reports[k]
		for _, r := range rs {
			ks = append(ks, ReportState(r))
		}
		s := g.Report(k, rs[0].ID, wire.ParseKind(rs[0].Domain), ks, ReportEvidence(rs[len(rs)-1]))
		s.last = rs[len(rs)-1]
		streams = append(streams, s)
		heard[s] = ks[0].T
		for _, x := range ks {
			heard[s] = min(heard[s], x.T)
		}
		news = append(news, s)
	}
	clear(e.reports)
	isFresh := map[*Node]bool{}
	for _, n := range fresh {
		isFresh[n] = true
	}
	for _, s := range news {
		// A new report changes nothing for what ended before the report that
		// comes before it.
		var near []*Node
		from := s.before(heard[s])
		for _, n := range g.Nodes {
			if n.B.T >= from || isFresh[n] {
				near = append(near, n)
			}
		}
		g.Match(s, near)
	}
	if len(fresh) > 0 {
		for _, k := range sortedKeys(g.Streams) {
			if s := g.Streams[k]; heard[s] == 0 {
				was := len(s.fitting)
				g.Match(s, fresh)
				if len(s.fitting) != was || slices.ContainsFunc(s.fitting, func(n *Node) bool { return isFresh[n] }) {
					streams = append(streams, s)
				}
			}
		}
	}
	for _, s := range streams {
		s.since = math.Inf(1)
		if t := heard[s]; t > 0 {
			s.since = t - again
		}
		for _, n := range s.fitting {
			if isFresh[n] {
				s.since = min(s.since, n.A.T-again)
			}
		}
	}
	// What a change can touch: the nodes themselves, and those around them.
	in := map[*Node]bool{}
	var work []*Node
	add := func(n *Node) {
		if !in[n] {
			in[n] = true
			work = append(work, n)
		}
	}
	for _, n := range fresh {
		add(n)
		for _, p := range n.preds[:min(2, len(n.preds))] {
			for _, x := range p.from.succs {
				if len(x.preds) > 0 && x.preds[0].from == p.from {
					add(x) // it may have to look for another place
				}
			}
		}
		for _, x := range n.succs {
			add(x)
		}
	}
	for _, s := range streams {
		for _, n := range s.fitting {
			if t := heard[s]; t > 0 && n.B.T > t-1800 {
				add(n)
			}
		}
	}
	if e.Trace != nil {
		e.Trace(len(pieces), len(work), len(streams))
	}
	if e.Count {
		// Afresh for all that this round looks at.
		for _, n := range work {
			clear(n.counts)
			n.draws = 0
		}
		for _, s := range streams {
			s.counts = nil
		}
	}
	e.think(work, streams, e.Draws, e.Count)
	e.attach()
	if e.Told != nil {
		e.Told()
	}
}

// attach finds an entity for what has no chain of its own.
func (e *Engine) attach() {
	g := e.Graph
	if e.Uses.Signals {
		if e.rounds%12 == 0 {
			g.prints.learn(e.rnd)
		}
		b := map[*Entity][]float64{}
		for _, x := range g.sorted() {
			b[x] = nil
		}
		var mu sync.Mutex
		beliefs := func(x *Entity) []float64 {
			mu.Lock()
			v := b[x]
			mu.Unlock()
			if v == nil {
				v = g.Beliefs(x).Class
				mu.Lock()
				b[x] = v
				mu.Unlock()
			}
			return v
		}
		var done []Attached
		e.signals, done = g.Hear(e.signals, beliefs)
		e.Matched = append(e.Matched, done...)
	}
	// Tracks take their time to claim detections.
	e.loose = append(e.loose, e.cutter.Unclaimed(e.now-1200)...)
	if e.rounds%3 == 0 {
		e.loose = g.Collect(e.loose)
	}
	e.rounds++
}

// think walks at temperature one, to leave dead ends, and then settles.
func (e *Engine) think(nodes []*Node, streams []*Stream, draws int, record bool) {
	g := e.Graph
	g.Sweep(nodes, streams, 0, e.rnd, false)
	for range draws {
		g.Sweep(nodes, streams, 1, e.rnd, record)
	}
	for range 6 {
		if g.Sweep(nodes, streams, 0, e.rnd, false) == 0 {
			break
		}
		// Only what is near a change can still improve.
		nodes = slices.DeleteFunc(slices.Clone(nodes), func(n *Node) bool {
			if n.ent.moved == g.sweeps {
				return false
			}
			return !slices.ContainsFunc(n.preds, func(p edge) bool { return p.from.ent.moved == g.sweeps })
		})
		streams = slices.DeleteFunc(slices.Clone(streams), func(s *Stream) bool {
			return s.ent.moved != g.sweeps && !slices.ContainsFunc(s.fitting, func(n *Node) bool { return n.ent.moved == g.sweeps })
		})
	}
}

// Doubt walks over everything since a time and counts, to give probabilities.
func (e *Engine) Doubt(since float64, draws int) {
	g := e.Graph
	var nodes []*Node
	for _, n := range g.Nodes {
		if n.B.T >= since {
			nodes = append(nodes, n)
			clear(n.counts)
			n.draws = 0
		}
	}
	var streams []*Stream
	for _, k := range sortedKeys(g.Streams) {
		streams = append(streams, g.Streams[k])
		g.Streams[k].counts = nil
		g.Streams[k].since = math.Inf(-1)
	}
	e.think(nodes, streams, draws, true)
}
