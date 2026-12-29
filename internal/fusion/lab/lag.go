package lab

import (
	"math"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Lags are the ages, in seconds, at which the past is looked at again.
var Lags = []float64{0, 600, 1800, 3600, 7200, 14400, 28800}

// Hindsight measures, while a replay runs, what was known at each moment of the
// present and of the past: with data that takes minutes to hours to arrive, the
// place where something was an hour ago can be clearer than where it is now.
type Hindsight struct {
	r      *Recording
	owner  map[string]string
	groups map[string]string
	tracks map[string][]*feedtracker.Point // by true entity, in order of issue
	seen   map[string][2]float64
	next   float64
	sum    map[string]*[2][]lagAcc
}

type lagAcc struct {
	n, hit int
	err    []float64
}

func (r *Recording) Hindsight(pts []feedtracker.Point) *Hindsight {
	h := &Hindsight{r: r, owner: r.Owner(), groups: r.Groups(), tracks: map[string][]*feedtracker.Point{}, seen: map[string][2]float64{}, sum: map[string]*[2][]lagAcc{}}
	// A track belongs to the entity that most of its detections are of.
	c := map[string]map[string]int{}
	for i := range pts {
		if c[pts[i].ID] == nil {
			c[pts[i].ID] = map[string]int{}
		}
		for _, s := range pts[i].Sources {
			c[pts[i].ID][h.owner[s]]++
		}
	}
	main := map[string]string{}
	for id, m := range c {
		best := ""
		for k, v := range m {
			if v > m[best] || v == m[best] && k < best {
				best = k
			}
		}
		main[id] = best
	}
	for i := range pts {
		if who := main[pts[i].ID]; who != "" {
			h.tracks[who] = append(h.tracks[who], &pts[i])
		}
	}
	for i := range r.Items {
		if it := &r.Items[i]; it.Detection != nil && len(it.Entities) > 0 {
			t := float64(it.Detection.Collected.UnixMilli()) / 1000
			s, ok := h.seen[it.Entities[0]]
			if !ok {
				s = [2]float64{t, t}
			}
			h.seen[it.Entities[0]] = [2]float64{min(s[0], t), max(s[1], t)}
		}
	}
	h.next = float64(r.Start.Unix()) + 2*3600
	return h
}

// Look takes the measure at a time, if one is due.
func (h *Hindsight) Look(now float64, e *fusion.Engine) {
	if now < h.next {
		return
	}
	h.next += 1800
	mine := map[string][]*fusion.Entity{}
	for x, who := range Mains(e, h.owner) {
		mine[who] = append(mine[who], x)
	}
	fresh := map[string][]*fusion.Piece{}
	for _, p := range e.Fresh() {
		if who := h.owner[p.Hits[0].ID]; who != "" {
			fresh[who] = append(fresh[who], p)
		}
	}
	for who, s := range h.seen {
		b := h.r.Beings[who]
		near := 500.0
		if h.groups[who][:3] == "air" {
			near = 2000
		}
		for l, lag := range Lags {
			t := now - lag
			if t < s[0] || t > s[1] {
				continue
			}
			lon, lat, ok := h.r.At(b, t)
			if !ok {
				continue
			}
			best := [2]float64{math.Inf(1), math.Inf(1)}
			// The newest point of each track that was issued by now and is of
			// before t; tracks do not look back.
			ps := h.tracks[who]
			n := sort.Search(len(ps), func(i int) bool { return float64(ps[i].Issued)/1000 > now })
			done := map[string]bool{}
			for i := n - 1; i >= 0 && len(done) < 8; i-- {
				p := ps[i]
				dt := t - float64(p.T)/1000
				if dt < 0 || done[p.ID] {
					continue
				}
				done[p.ID] = true
				if dt > stale {
					continue
				}
				rot := geo.ENU(p.Lon, p.Lat)
				v := geo.Vec3{float64(p.Vel[0]), float64(p.Vel[1]), float64(p.Vel[2])}.Mul(&rot)
				x, y := geo.Step(p.Lon, p.Lat, v[0]*dt, v[1]*dt)
				best[0] = min(best[0], geo.Distance(x, y, lon, lat))
			}
			for _, x := range mine[who] {
				if k, wait, ok := x.At(t); ok && wait <= stale {
					best[1] = min(best[1], geo.Distance(k.Lon, k.Lat, lon, lat))
				}
			}
			for _, p := range fresh[who] {
				if k := p.Now(); k.T <= t && t-k.T <= stale {
					k = p.Ahead(t)
					best[1] = min(best[1], geo.Distance(k.Lon, k.Lat, lon, lat))
				}
			}
			kind := "silent"
			if g := h.groups[who]; len(g) > 7 && g[len(g)-7:] == "reports" {
				kind = "reports"
			}
			for _, g := range []string{"all", kind} {
				if h.sum[g] == nil {
					h.sum[g] = &[2][]lagAcc{make([]lagAcc, len(Lags)), make([]lagAcc, len(Lags))}
				}
				for j := range 2 {
					a := &h.sum[g][j][l]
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
}

// Results gives, by group and lag, what tracker and fusion knew.
func (h *Hindsight) Results() map[string][][2]Known {
	o := map[string][][2]Known{}
	for g, a := range h.sum {
		o[g] = make([][2]Known, len(Lags))
		for j := range 2 {
			for l := range Lags {
				x := &a[j][l]
				k := Known{Minutes: x.n}
				if n := len(x.err); n > 0 {
					sort.Float64s(x.err)
					k.Covered, k.Near, k.Median, k.P90 = float64(n)/float64(x.n), float64(x.hit)/float64(x.n), x.err[n/2], x.err[n*9/10]
				}
				o[g][l][j] = k
			}
		}
	}
	return o
}
