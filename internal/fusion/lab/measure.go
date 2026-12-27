package lab

import (
	"math"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Report is everything that is measured of one replay.
type Report struct {
	Name          string
	Hours         float64
	Tracker       Identity
	Fused         Identity
	TrackerGroups map[string]Identity
	FusedGroups   map[string]Identity
	Pieces        Identity
	Signals       Match
	Loose         Match
	Class         ClassScore // of fused entities
	TrackClass    ClassScore // of tracks, by the guesses that the tracker makes
	Calibration   []Bucket
	Known         map[string][2]Known   // by group: tracker, then fusion
	Lag           map[string][][2]Known // by group and lag: see Hindsight
	Returns       []Return
	Remembered    float64 // entities that have to be kept at hand
	Seconds       float64
}

// Match says how often something was given to the right entity.
type Match struct{ All, Given, Right int }

// ClassScore is how well the class of an entity is known, weighted by hits.
type ClassScore struct {
	N    float64
	Top  float64 // share where the likeliest class is the right one
	Log  float64 // mean log probability of the right class
	Size float64 // median error of the length as a share of it
}

// Bucket compares stated with actual chances of a match.
type Bucket struct {
	Stated, Actual float64
	N              int
}

// Known says for what share of the time, from the first to the last time that
// an entity was seen, its place is known, and how well.
type Known struct {
	Minutes     int
	Covered     float64 // some estimate no more than 30 minutes from data
	Near        float64 // and within 500 m of the truth, or 2 km in the air
	Median, P90 float64 // metres, of what is covered
}

// Owner maps files to their first true entity.
func (r *Recording) Owner() map[string]string {
	o := map[string]string{}
	for i := range r.Items {
		if it := &r.Items[i]; len(it.Entities) > 0 {
			o[it.Header().ID] = it.Entities[0]
		}
	}
	return o
}

// Mains gives each fused entity the true one that most of its files come from.
func Mains(e *fusion.Engine, owner map[string]string) map[*fusion.Entity]string {
	o := map[*fusion.Entity]string{}
	for x := range e.Graph.Entities {
		c := map[string]int{}
		for _, n := range x.Nodes {
			if n.Piece == nil {
				c[owner[n.ID]]++
				continue
			}
			for _, h := range n.Piece.Hits {
				c[owner[h.ID]]++
			}
		}
		if x.Stream != nil {
			c[owner[x.Stream.First]] += len(x.Stream.Reports)
		}
		best, all := "", 0
		for k, v := range c {
			all += v
			if v > c[best] || v == c[best] && k < best {
				best = k
			}
		}
		o[x] = best
	}
	return o
}

// Measure compares tracks and fused entities with the truth.
func Measure(r *Recording, pts []feedtracker.Point, e *fusion.Engine) *Report {
	groups, owner := r.Groups(), r.Owner()
	was, is := r.Pairs(Sources(pts)), r.Pairs(Entities(e))
	rep := &Report{Hours: r.End.Sub(r.Start).Hours(), Tracker: ScoreIdentity(was), Fused: ScoreIdentity(is),
		TrackerGroups: ByGroup(was, groups), FusedGroups: ByGroup(is, groups), Known: map[string][2]Known{}}
	mains := Mains(e, owner)
	for i := range r.Items {
		if it := &r.Items[i]; it.Signal != nil {
			rep.Signals.All++
		}
	}
	for _, m := range e.Matched {
		rep.Signals.Given++
		if owner[m.ID] != "" && mains[m.Entity] == owner[m.ID] {
			rep.Signals.Right++
		}
	}
	pieces := map[string]string{}
	var size []float64
	for x := range e.Graph.Entities {
		n := 0.0
		for _, p := range x.Nodes {
			if p.Piece != nil {
				n += float64(len(p.Piece.Hits))
				for _, h := range p.Piece.Hits {
					pieces[h.ID] = p.ID
				}
			}
		}
		for _, h := range x.Loose() {
			rep.Loose.Given++
			if owner[h.ID] == mains[x] && owner[h.ID] != "" {
				rep.Loose.Right++
			}
		}
		if b := r.Beings[mains[x]]; b != nil && n > 0 {
			g := e.Graph.Beliefs(x)
			rep.Class.add(n, g.Of(b.Class), g.Guesses()[0].Name == b.Class)
			size = append(size, math.Abs(g.Length-b.Length)/b.Length)
		}
	}
	rep.Loose.All = len(owner) // of all files; only a scale
	rep.Class.finish(size)
	rep.Pieces = ScoreIdentity(r.Pairs(pieces))

	// The tracker's own opinion of the class, from its last point on each track.
	last := map[string]*feedtracker.Point{}
	hits := map[string]map[string]int{}
	for i := range pts {
		last[pts[i].ID] = &pts[i]
		if hits[pts[i].ID] == nil {
			hits[pts[i].ID] = map[string]int{}
		}
		for _, s := range pts[i].Sources {
			hits[pts[i].ID][owner[s]]++
		}
	}
	for id, p := range last {
		best, n := "", 0
		for k, v := range hits[id] {
			n += v
			if v > hits[id][best] || v == hits[id][best] && k < best {
				best = k
			}
		}
		if b := r.Beings[best]; b != nil && len(p.Classes) > 0 {
			q := 0.0
			for _, c := range p.Classes {
				if c.Name == b.Class {
					q = c.Prob
				}
			}
			rep.TrackClass.add(float64(n), max(q, 0.002), p.Classes[0].Name == b.Class)
		}
	}
	rep.TrackClass.finish(nil)

	// Are chances of matches what they claim to be?
	label := map[*fusion.Node]string{}
	for _, l := range r.Label(e) {
		label[l.Node] = l.Entity
	}
	var buckets [10]Bucket
	for _, n := range e.Graph.Nodes {
		p, ok := n.Chance()
		b := n.Before()
		if !ok || b == nil || label[n] == "" || label[b] == "" {
			continue
		}
		k := min(9, int(p*10))
		buckets[k].N++
		buckets[k].Stated += p
		if label[n] == label[b] {
			buckets[k].Actual++
		}
	}
	for _, b := range buckets {
		if b.N > 0 {
			rep.Calibration = append(rep.Calibration, Bucket{b.Stated / float64(b.N), b.Actual / float64(b.N), b.N})
		}
	}
	r.places(rep, pts, e, owner, groups)
	rep.Returns = r.Returns(e)
	rep.Remembered = Remembered(e, float64(r.Start.Unix()), float64(r.End.Unix()))
	return rep
}

func (c *ClassScore) add(n, p float64, right bool) {
	c.N += n
	c.Log += n * math.Log(p+1e-4)
	if right {
		c.Top += n
	}
}

func (c *ClassScore) finish(size []float64) {
	if c.N > 0 {
		c.Log, c.Top = c.Log/c.N, c.Top/c.N
	}
	if len(size) > 0 {
		sort.Float64s(size)
		c.Size = size[len(size)/2]
	}
}

const (
	stale = 1800.0 // seconds from data after which a place is not known any more
	every = 300.0
)

// places measures how much of the time each true entity's place is known, once
// all data is in. For each entity the best of its tracks counts, and the same
// for the fused entities.
func (r *Recording) places(rep *Report, pts []feedtracker.Point, e *fusion.Engine, owner, groups map[string]string) {
	tracks := map[string][]*feedtracker.Point{}
	mine := map[string]map[string]bool{}
	note := func(m map[string]map[string]bool, who, what string) {
		if who != "" {
			if m[who] == nil {
				m[who] = map[string]bool{}
			}
			m[who][what] = true
		}
	}
	for i := range pts {
		p := &pts[i]
		if p.Status == "confirmed" || len(p.Sources) > 0 {
			tracks[p.ID] = append(tracks[p.ID], p)
		}
		for _, s := range p.Sources {
			note(mine, owner[s], p.ID)
		}
	}
	for _, t := range tracks {
		sort.SliceStable(t, func(i, j int) bool { return t[i].T < t[j].T })
	}
	trails := map[string]*fusion.Piece{}
	fused := map[string]map[string]bool{}
	seen := map[string][2]float64{}
	see := func(who string, t float64) {
		if who == "" {
			return
		}
		s, ok := seen[who]
		if !ok {
			s = [2]float64{t, t}
		}
		seen[who] = [2]float64{min(s[0], t), max(s[1], t)}
	}
	for x := range e.Graph.Entities {
		trails[x.ID] = x.Trail()
		for _, n := range x.Nodes {
			if n.Piece == nil {
				note(fused, owner[n.ID], x.ID)
				continue
			}
			for _, h := range n.Piece.Hits {
				note(fused, owner[h.ID], x.ID)
			}
		}
		if x.Stream != nil {
			note(fused, owner[x.Stream.First], x.ID)
		}
	}
	for i := range r.Items {
		if it := &r.Items[i]; it.Detection != nil && len(it.Entities) > 0 {
			see(it.Entities[0], float64(it.Detection.Collected.UnixMilli())/1000)
		}
	}
	type acc struct {
		n   int
		err []float64
		hit int
	}
	sum := map[string]*[2]acc{}
	for who, s := range seen {
		b := r.Beings[who]
		near := 500.0
		if b.States[0].Domain == 3 || groups[who][:3] == "air" {
			near = 2000
		}
		for _, g := range []string{groups[who], "all"} {
			if sum[g] == nil {
				sum[g] = &[2]acc{}
			}
		}
		for t := math.Ceil(s[0]/every) * every; t <= s[1]; t += every {
			lon, lat, ok := r.At(b, t)
			if !ok {
				continue
			}
			best := [2]float64{math.Inf(1), math.Inf(1)}
			for id := range mine[who] {
				l := tracks[id]
				i := sort.Search(len(l), func(i int) bool { return float64(l[i].T)/1000 > t })
				if i > 0 && t-float64(l[i-1].T)/1000 <= stale {
					p := l[i-1]
					// The tracker knows the past only as it saw it then, moved on.
					rot := geo.ENU(p.Lon, p.Lat)
					v := geo.Vec3{float64(p.Vel[0]), float64(p.Vel[1]), float64(p.Vel[2])}.Mul(&rot)
					dt := t - float64(p.T)/1000
					x, y := geo.Step(p.Lon, p.Lat, v[0]*dt, v[1]*dt)
					best[0] = min(best[0], geo.Distance(x, y, lon, lat))
				}
			}
			for id := range fused[who] {
				tr := trails[id]
				if tr == nil {
					continue
				}
				if k, wait, ok := tr.Around(t); ok && wait <= stale {
					best[1] = min(best[1], geo.Distance(k.Lon, k.Lat, lon, lat))
				}
			}
			for _, g := range []string{groups[who], "all"} {
				for j := range 2 {
					a := &sum[g][j]
					a.n++
					if !math.IsInf(best[j], 1) {
						a.err = append(a.err, best[j])
						if best[j] < near {
							a.hit++
						}
					}
				}
			}
		}
	}
	for g, a := range sum {
		var k [2]Known
		for j := range 2 {
			k[j] = Known{Minutes: a[j].n * int(every/60)}
			if n := len(a[j].err); n > 0 {
				sort.Float64s(a[j].err)
				k[j].Covered, k[j].Near = float64(n)/float64(a[j].n), float64(a[j].hit)/float64(a[j].n)
				k[j].Median, k[j].P90 = a[j].err[n/2], a[j].err[n*9/10]
			}
		}
		rep.Known[g] = k
	}
}

// At gives the true place at a time, between the minutes.
func (r *Recording) At(b *Being, t float64) (lon, lat float64, ok bool) {
	x := (t - float64(r.Start.Unix())) / 60
	i := int(x)
	if x < 0 || i+1 >= len(b.States) {
		return 0, 0, false
	}
	// Cubic through both places and speeds.
	f := x - float64(i)
	a, c := &b.States[i], &b.States[i+1]
	de, dn := geo.Offset(a.Lon, a.Lat, c.Lon, c.Lat)
	h := func(d, v0, v1 float64) float64 {
		return d*(3*f*f-2*f*f*f) + 60*v0*(f-2*f*f+f*f*f) + 60*v1*(f*f*f-f*f)
	}
	lon, lat = geo.Step(a.Lon, a.Lat, h(de, float64(a.VE), float64(c.VE)), h(dn, float64(a.VN), float64(c.VN)))
	return lon, lat, true
}
