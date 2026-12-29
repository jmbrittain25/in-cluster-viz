package lab

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
)

// Tracking is one way to run the stand-in for the low-latency tracker.
type Tracking struct {
	Mode     string // one of feedtracker.Modes
	Features feedtracker.Features
	// Eager is added to every score: what looks like the worth of features may
	// only be that of a tracker that takes detections more readily.
	Eager float64
	// Oracle is how far the truth may bend a score, either way. It is the most that
	// a tracker could gain that kept all choices within reach open, and later
	// always chose rightly among them.
	Oracle float64
	// Tile, if not zero, is the size in degrees of regions with a tracker each that
	// hand nothing over to each other: the worst that a distributed tracker can do.
	Tile float64
	// Close makes the tracker say where another choice was this near.
	Close float64
}

// Track runs a tracker over the detections of a recording.
func (r *Recording) Track(o Tracking) []feedtracker.Point {
	owner := map[string]string{}
	if o.Oracle > 0 {
		owner = r.Owner()
	}
	trackers := map[[2]int]*feedtracker.Tracker{}
	var order [][2]int
	most := newMajority(owner)
	var out []feedtracker.Point
	keep := func(tile [2]int, pts []feedtracker.Point) {
		for _, p := range pts {
			for _, s := range p.Sources {
				most.add(p.ID, s)
			}
			if o.Tile > 0 {
				p.ID = fmt.Sprintf("%s@%d,%d", p.ID, tile[0], tile[1])
			}
			out = append(out, p)
		}
	}
	for i := range r.Items {
		d := r.Items[i].Detection
		if d == nil {
			continue
		}
		var tile [2]int
		if o.Tile > 0 {
			tile = [2]int{int(math.Floor(d.Position.Lon / o.Tile)), int(math.Floor(d.Position.Lat / o.Tile))}
		}
		tr := trackers[tile]
		if tr == nil {
			tr = feedtracker.NewTracker()
			tr.Use(o.Mode, o.Features)
			tr.Eager, tr.Close = o.Eager, o.Close
			if o.Oracle > 0 {
				tr.Scorer = func(track string, d *feed.Detection, _, _ float64) float64 {
					t, e := most.of(track), owner[d.ID]
					switch {
					case t == "" || e == "":
						return 0
					case t == e:
						return o.Oracle
					}
					return -o.Oracle
				}
			}
			trackers[tile] = tr
			order = append(order, tile)
		}
		keep(tile, tr.Add(d))
	}
	for _, t := range order {
		keep(t, trackers[t].Finish())
	}
	slices.SortStableFunc(out, func(a, b feedtracker.Point) int { return cmp.Compare(a.Issued, b.Issued) })
	return out
}

// majority knows which entity most detections of each track are from.
type majority struct {
	owner map[string]string
	n     map[string]map[string]int
	best  map[string]string
}

func newMajority(owner map[string]string) *majority {
	return &majority{owner, map[string]map[string]int{}, map[string]string{}}
}

func (m *majority) add(track, detection string) {
	e := m.owner[detection]
	if e == "" {
		return
	}
	c := m.n[track]
	if c == nil {
		c = map[string]int{}
		m.n[track] = c
	}
	c[e]++
	if b := m.best[track]; b == "" || c[e] > c[b] {
		m.best[track] = e
	}
}

func (m *majority) of(track string) string { return m.best[track] }
