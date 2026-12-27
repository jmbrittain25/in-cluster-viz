package fusion

import (
	"math"
	"math/rand/v2"
	"slices"
)

// The number of ways to put nodes together is beyond counting, but how good one
// way is, against another that differs in one place, is quick to say. So the
// graph walks from one to the next (a Gibbs sampler over partitions, in the
// spirit of Markov chain Monte Carlo data association; Oh, Russell and Sastry
// 2009). How often two nodes are together on the walk is the probability that
// they belong together; with the temperature at zero it climbs to the best.

// option is one way to rearrange up to two entities.
type option struct {
	a, b   []*Node // nodes of the two entities that result; b may be empty
	c      []*Node // of a third one, without a stream
	sa, sb *Stream
	extra  *Stream // a stream left on its own
	worth  float64
}

func (g *Graph) pick(o []option, temperature float64, r *rand.Rand) int {
	best := 0
	for i := range o {
		if o[i].worth > o[best].worth+1e-9 {
			best = i
		}
	}
	if temperature == 0 {
		return best
	}
	total := 0.0
	w := make([]float64, len(o))
	for i := range o {
		w[i] = math.Exp((o[i].worth - o[best].worth) / temperature)
		total += w[i]
	}
	x := r.Float64() * total
	for i := range w {
		if x -= w[i]; x <= 0 {
			return i
		}
	}
	return best
}

func (e *Entity) take(nodes []*Node, s *Stream) {
	e.Nodes, e.Stream, e.dirty = nodes, s, true
	for _, n := range nodes {
		n.ent = e
	}
	if s != nil {
		s.ent = e
	}
}

// apply makes an option real, on the entities that it came from.
func (g *Graph) apply(o *option, e1, e2 *Entity) {
	// The larger result keeps the entity that most of its nodes came from.
	count := func(nodes []*Node, s *Stream, e *Entity) int {
		c := 0
		for _, n := range nodes {
			if n.ent == e {
				c += 1 + n.Size
			}
		}
		if s != nil && s.ent == e {
			c += 20
		}
		return c
	}
	if e2 == nil {
		e2 = g.alone(nil, nil)
	}
	straight := count(o.a, o.sa, e1) + count(o.b, o.sb, e2)
	crossed := count(o.a, o.sa, e2) + count(o.b, o.sb, e1)
	if crossed > straight {
		e1, e2 = e2, e1
	}
	e1.take(o.a, o.sa)
	e2.take(o.b, o.sb)
	e1.moved, e2.moved = g.sweeps, g.sweeps
	for _, e := range [2]*Entity{e1, e2} {
		if len(e.Nodes) == 0 && e.Stream == nil {
			delete(g.Entities, e)
		}
	}
	if o.extra != nil {
		g.alone(nil, o.extra)
	}
	if len(o.c) > 0 {
		g.alone(o.c, nil)
	}
}

// streams adds the ways to give up to two streams to two results.
func (g *Graph) streams(out []option, a1, a2, b1, b2 *span, s1, s2 *Stream) []option {
	join := func(x, y *span) []*Node {
		if y == nil || len(y.nodes) == 0 {
			return x.nodes
		}
		return slices.Concat(x.nodes, y.nodes)
	}
	if s1 == nil {
		s1, s2 = s2, nil
	}
	n1, n2 := join(a1, a2), []*Node(nil)
	if b1 != nil {
		n2 = join(b1, b2)
	}
	wa := g.worth(a1, a2, nil)
	if math.IsInf(wa, -1) {
		return out
	}
	wb := 0.0
	if len(n2) > 0 {
		if wb = g.worth(b1, b2, nil); math.IsInf(wb, -1) {
			return out
		}
	}
	if s1 == nil {
		return append(out, option{a: n1, b: n2, worth: wa + wb})
	}
	with := func(x, y *span, n []*Node, s *Stream) float64 {
		for _, m := range n {
			if slices.Contains(s.fitting, m) {
				return g.worth(x, y, s)
			}
		}
		return math.Inf(-1)
	}
	a1s := with(a1, a2, n1, s1)
	b1s := math.Inf(-1)
	if len(n2) > 0 {
		b1s = with(b1, b2, n2, s1)
	}
	if s2 == nil {
		out = append(out, option{a: n1, b: n2, sa: s1, worth: a1s + wb})
		if len(n2) > 0 {
			out = append(out, option{a: n1, b: n2, sb: s1, worth: wa + b1s})
			out = append(out, option{a: n1, b: n2, extra: s1, worth: wa + wb})
		} else {
			out = append(out, option{a: n1, sb: s1, worth: wa})
		}
		return out
	}
	a2s := with(a1, a2, n1, s2)
	if len(n2) == 0 {
		return append(out, option{a: n1, sa: s1, sb: s2, worth: a1s}, option{a: n1, sa: s2, sb: s1, worth: a2s})
	}
	b2s := with(b1, b2, n2, s2)
	return append(out,
		option{a: n1, b: n2, sa: s1, sb: s2, worth: a1s + b2s},
		option{a: n1, b: n2, sa: s2, sb: s1, worth: a2s + b1s},
		option{a: n1, b: n2, sa: s1, extra: s2, worth: a1s + wb},
		option{a: n1, b: n2, sa: s2, extra: s1, worth: a2s + wb},
		option{a: n1, b: n2, sb: s1, extra: s2, worth: wa + b1s},
		option{a: n1, b: n2, sb: s2, extra: s1, worth: wa + b2s})
}

// relink decides anew what comes before node n: everything from n on goes with
// it, and what followed its new predecessor may follow its old one.
func (g *Graph) relink(n *Node, temperature float64, r *rand.Rand) bool {
	e := n.ent
	at := slices.Index(e.Nodes, n)
	head, rest := g.spanOf(e.Nodes[:at]), g.spanOf(e.Nodes[at:])
	type choice struct {
		option
		other *Entity
	}
	var all []choice
	add := func(o []option, other *Entity) {
		for _, x := range o {
			if !math.IsInf(x.worth, -1) {
				all = append(all, choice{x, other})
			}
		}
	}
	// What is there now comes first, so that ties change nothing. Worths are
	// against leaving the other entity as it is.
	now := option{a: e.Nodes, sa: e.Stream, worth: g.standing(e)}
	all = append(all, choice{now, nil})
	if at > 0 {
		add(g.streams(nil, &head, nil, &rest, nil, e.Stream, nil), nil)
	}
	for _, p := range n.preds {
		o := p.from.ent
		if o == e || p.from.gone {
			continue
		}
		k := slices.Index(o.Nodes, p.from) + 1
		oh, or := g.spanOf(o.Nodes[:k]), g.spanOf(o.Nodes[k:])
		base := g.standing(o)
		var opts []option
		opts = g.streams(opts, &oh, &rest, &head, &or, e.Stream, o.Stream)
		if len(or.nodes) > 0 && len(head.nodes) > 0 {
			// The two ends need not match each other: then there are three results.
			for _, x := range [2][2]*span{{&head, &or}, {&or, &head}} {
				w := g.worth(x[1], nil, nil)
				for _, y := range g.streams(nil, &oh, &rest, x[0], nil, e.Stream, o.Stream) {
					y.c = x[1].nodes
					y.worth += w
					opts = append(opts, y)
				}
			}
		}
		for i := range opts {
			opts[i].worth -= base
		}
		add(opts, o)
	}
	o := make([]option, len(all))
	for i := range all {
		o[i] = all[i].option
	}
	i := g.pick(o, temperature, r)
	if i == 0 {
		return false
	}
	g.apply(&o[i], e, all[i].other)
	return true
}

// move takes one node out of its chain and puts it where it fits best.
func (g *Graph) move(n *Node, temperature float64, r *rand.Rand) bool {
	e := n.ent
	at := slices.Index(e.Nodes, n)
	if len(e.Nodes) == 1 && e.Stream != nil {
		return false // that is a matter of the stream
	}
	left := slices.Delete(slices.Clone(e.Nodes), at, at+1)
	ls, one, none := g.spanOf(left), g.spanOf([]*Node{n}), g.spanOf(nil)
	o := []option{{a: e.Nodes, sa: e.Stream, worth: g.standing(e)}}
	to := []*Entity{nil}
	without := 0.0
	if len(left) > 0 {
		without = g.worth(&ls, nil, e.Stream)
		o = append(o, option{a: left, b: one.nodes, sa: e.Stream, worth: without + g.worth(&one, nil, nil)})
		to = append(to, nil)
	}
	seen := map[*Entity]bool{e: true}
	try := func(x *Entity) {
		if seen[x] {
			return
		}
		seen[x] = true
		k := 0
		for k < len(x.Nodes) && x.Nodes[k].A.T < n.A.T {
			k++
		}
		if k > 0 && x.Nodes[k-1].B.T > n.A.T+touch || k < len(x.Nodes) && x.Nodes[k].A.T < n.B.T-touch {
			return
		}
		with := slices.Insert(slices.Clone(x.Nodes), k, n)
		is := g.spanOf(with)
		w := g.worth(&is, &none, x.Stream) - g.standing(x) + without
		o = append(o, option{a: left, b: with, sa: e.Stream, sb: x.Stream, worth: w})
		to = append(to, x)
	}
	for _, p := range n.preds {
		try(p.from.ent)
	}
	for _, s := range n.succs {
		if !s.gone {
			try(s.ent)
		}
	}
	for _, s := range n.streams {
		try(s.ent)
	}
	i := g.pick(o, temperature, r)
	if i == 0 {
		return false
	}
	g.apply(&o[i], e, to[i])
	return true
}

// placeStream decides anew which entity a stream belongs to.
func (g *Graph) placeStream(s *Stream, temperature float64, r *rand.Rand) bool {
	e := s.ent
	mine := g.spanOf(e.Nodes)
	now := 0.0
	bare := 0.0
	if len(e.Nodes) > 0 {
		now, bare = g.standing(e), g.worth(&mine, nil, nil)
	}
	o := []option{{a: e.Nodes, sa: s, worth: now}}
	to := []*Entity{nil}
	if len(e.Nodes) > 0 {
		o = append(o, option{a: e.Nodes, sb: s, worth: bare})
		to = append(to, nil)
	}
	seen := map[*Entity]bool{e: true}
	for _, n := range s.fitting {
		x := n.ent
		if n.gone || seen[x] {
			continue
		}
		seen[x] = true
		sp := g.spanOf(x.Nodes)
		was := g.standing(x)
		is := g.worth(&sp, nil, s)
		if x.Stream == nil {
			o = append(o, option{a: e.Nodes, b: x.Nodes, sb: s, worth: bare + is - was})
			to = append(to, x)
			// Both are what the stream says, in two parts: join them around it.
			if m := merge(e.Nodes, x.Nodes); len(e.Nodes) > 0 && m != nil {
				ms := g.spanOf(m)
				o = append(o, option{a: m, sa: s, worth: g.worth(&ms, nil, s) - was})
				to = append(to, x)
			}
			continue
		}
		other := x.Stream
		o = append(o, option{a: e.Nodes, b: x.Nodes, sb: s, extra: other, worth: bare + is - was})
		to = append(to, x)
		if len(e.Nodes) > 0 {
			o = append(o, option{a: e.Nodes, b: x.Nodes, sa: other, sb: s, worth: g.worth(&mine, nil, other) + is - was})
			to = append(to, x)
		}
	}
	i := g.pick(o, temperature, r)
	if i == 0 {
		return false
	}
	g.apply(&o[i], e, to[i])
	return true
}

// merge puts two chains together in order of time, or gives nil if they overlap.
func merge(a, b []*Node) []*Node {
	o := make([]*Node, 0, len(a)+len(b))
	for len(a) > 0 || len(b) > 0 {
		if len(b) == 0 || len(a) > 0 && a[0].A.T < b[0].A.T {
			o, a = append(o, a[0]), a[1:]
		} else {
			o, b = append(o, b[0]), b[1:]
		}
		if k := len(o); k > 1 && o[k-1].A.T < o[k-2].B.T-touch {
			return nil
		}
	}
	return o
}

// Sweep visits nodes and streams once, in random order, and reports how many
// changed. record counts where the walk is, for the probabilities.
func (g *Graph) Sweep(nodes []*Node, streams []*Stream, temperature float64, r *rand.Rand, record bool) (changes int) {
	g.sweeps++
	for _, i := range r.Perm(len(nodes) + len(streams)) {
		if i >= len(nodes) {
			if g.placeStream(streams[i-len(nodes)], temperature, r) {
				changes++
			}
			continue
		}
		n := nodes[i]
		if n.gone {
			continue
		}
		if g.relink(n, temperature, r) {
			changes++
		}
		if g.move(n, temperature, r) {
			changes++
		}
	}
	if record {
		for _, n := range nodes {
			if n.gone {
				continue
			}
			n.counts[n.Before()]++
			n.draws++
		}
		for _, s := range streams {
			if s.counts == nil {
				s.counts = map[*Entity]int{}
			}
			s.counts[s.ent]++
		}
	}
	return changes
}

// Before is the node that comes before n in its entity, or nil.
func (n *Node) Before() *Node {
	if i := slices.Index(n.ent.Nodes, n); i > 0 {
		return n.ent.Nodes[i-1]
	}
	return nil
}

// Chance is how sure the match of a node with the one before it is, or that it
// has none before it, by the last walk that counted.
func (n *Node) Chance() (p float64, known bool) {
	if n.draws == 0 {
		return 0, false
	}
	return float64(n.counts[n.Before()]) / float64(n.draws), true
}
