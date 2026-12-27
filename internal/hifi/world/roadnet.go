package world

import (
	"container/heap"
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Kinds of road, and the speed on each in m/s.
const (
	motorway = iota
	mainRoad
	minorRoad
	track
	street
	yard // inside a site
)

var roadSpeed = [...]float64{33, 26, 22, 11, 13.5, 5}

type arc struct {
	to     int32
	kind   uint8
	bridge bool
	length float32
}

type roadNet struct {
	lon, lat []float64
	arcs     [][]arc
	part     []int32 // connected component
	stops    []stop  // where a road vehicle can be left
	// reach lists for each stop the others on the same road network, nearest first.
	reach [][]int32
}

// stop is a town with its kerbs or a site with its parking.
type stop struct {
	lon, lat float64
	node     int32
	kerb     []int32 // pairs of nodes; town only
	site     int     // or -1
	weight   float64 // how many go there
	taken    []bool  // spots, in worlds a copy
}

const kerbSpots = 8 // on each street between two crossings, half on either side

func newRoadNet(p *places) *roadNet {
	n := len(p.Nodes) / 2
	r := &roadNet{lon: make([]float64, n), lat: make([]float64, n), arcs: make([][]arc, n), part: make([]int32, n)}
	for i := range n {
		r.lon[i], r.lat[i] = p.Nodes[2*i], p.Nodes[2*i+1]
	}
	for k := 0; k+2 < len(p.Edges); k += 3 {
		a, b, kind := p.Edges[k], p.Edges[k+1], p.Edges[k+2]
		l := float32(geo.Distance(r.lon[a], r.lat[a], r.lon[b], r.lat[b]))
		r.arcs[a] = append(r.arcs[a], arc{b, uint8(kind & 7), kind >= 8, l})
		r.arcs[b] = append(r.arcs[b], arc{a, uint8(kind & 7), kind >= 8, l})
	}
	for i := range r.part {
		if r.part[i] != 0 {
			continue
		}
		todo := []int32{int32(i)}
		r.part[i] = int32(i + 1)
		for len(todo) > 0 {
			k := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			for _, a := range r.arcs[k] {
				if r.part[a.to] == 0 {
					r.part[a.to] = int32(i + 1)
					todo = append(todo, a.to)
				}
			}
		}
	}
	for _, t := range p.Towns {
		if len(t.Kerb) < 8 {
			continue
		}
		r.stops = append(r.stops, stop{lon: r.lon[t.At], lat: r.lat[t.At], node: t.At, kerb: t.Kerb, site: -1, weight: 1 + math.Sqrt(t.Pop/50e3)})
	}
	for i, s := range p.Sites {
		if s.Gate == nil {
			continue
		}
		lon, lat := s.ll(s.Gate[0], s.Gate[1])
		best := 1e9
		for k := range n {
			if d := math.Hypot((r.lon[k]-lon)*s.kx, (r.lat[k]-lat)*s.ky); d < best {
				best, s.node = d, int32(k)
			}
		}
		if best > 5 { // not linked to any road
			s.node = -1
			continue
		}
		r.stops = append(r.stops, stop{lon: s.Lon, lat: s.Lat, node: s.node, site: i, weight: 1.6})
	}
	r.reach = make([][]int32, len(r.stops))
	for i := range r.stops {
		a := &r.stops[i]
		var o []int32
		var d []float64
		for j := range r.stops {
			b := &r.stops[j]
			if i == j || r.part[a.node] != r.part[b.node] {
				continue
			}
			x := geo.Distance(a.lon, a.lat, b.lon, b.lat)
			k := len(o)
			o, d = append(o, 0), append(d, 0)
			for ; k > 0 && d[k-1] > x; k-- {
				o[k], d[k] = o[k-1], d[k-1]
			}
			o[k], d[k] = int32(j), x
		}
		r.reach[i] = o
	}
	return r
}

type front struct {
	node int32
	f    float32
}
type fronts []front

func (h fronts) Len() int { return len(h) }
func (h fronts) Less(i, j int) bool {
	return h[i].f < h[j].f || h[i].f == h[j].f && h[i].node < h[j].node
}
func (h fronts) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *fronts) Push(x any)   { *h = append(*h, x.(front)) }
func (h *fronts) Pop() any {
	o := *h
	x := o[len(o)-1]
	*h = o[:len(o)-1]
	return x
}

// router finds ways over the network. It keeps its tables between searches.
type router struct {
	net  *roadNet
	cost []float32
	from []int32
	seen []int32
	pass int32
	open fronts
}

func newRouter(n *roadNet) *router {
	k := len(n.lon)
	return &router{net: n, cost: make([]float32, k), from: make([]int32, k), seen: make([]int32, k)}
}

// route is the quickest way from a to b as nodes, or nil. It does not begin by
// going to notFirst, where the vehicle has just come from.
func (r *router) route(a, b, notFirst int32) []int32 {
	n := r.net
	if n.part[a] != n.part[b] {
		return nil
	}
	r.pass++
	guess := func(k int32) float32 {
		return float32(geo.Distance(n.lon[k], n.lat[k], n.lon[b], n.lat[b]) / roadSpeed[motorway])
	}
	r.open = r.open[:0]
	r.cost[a], r.from[a], r.seen[a] = 0, -1, r.pass
	heap.Push(&r.open, front{a, guess(a)})
	for len(r.open) > 0 {
		x := heap.Pop(&r.open).(front)
		k := x.node
		if k == b {
			var o []int32
			for ; k >= 0; k = r.from[k] {
				o = append(o, k)
			}
			for i, j := 0, len(o)-1; i < j; i, j = i+1, j-1 {
				o[i], o[j] = o[j], o[i]
			}
			return o
		}
		if x.f > r.cost[k]+guess(k)+0.5 {
			continue
		}
		for _, e := range n.arcs[k] {
			if k == a && e.to == notFirst {
				continue
			}
			c := r.cost[k] + e.length/float32(roadSpeed[e.kind])
			if r.seen[e.to] != r.pass || c < r.cost[e.to] {
				r.cost[e.to], r.from[e.to], r.seen[e.to] = c, k, r.pass
				heap.Push(&r.open, front{e.to, c + guess(e.to)})
			}
		}
	}
	return nil
}

// kindOf gives the arc between two neighbouring nodes.
func (n *roadNet) arc(a, b int32) arc {
	for _, e := range n.arcs[a] {
		if e.to == b {
			return e
		}
	}
	return arc{kind: yard}
}

// pick draws another stop within about reach metres, likelier when near and big.
func (n *roadNet) pick(from int, reach float64, r *rand.Rand, ok func(*stop) bool) int {
	a := &n.stops[from]
	sum, got := 0.0, -1
	for _, j := range n.reach[from] {
		b := &n.stops[j]
		d := geo.Distance(a.lon, a.lat, b.lon, b.lat)
		if d > 4*reach {
			break
		}
		if ok != nil && !ok(b) {
			continue
		}
		w := b.weight * math.Exp(-d/reach)
		if sum += w; r.Float64()*sum < w {
			got = int(j)
		}
	}
	return got
}
