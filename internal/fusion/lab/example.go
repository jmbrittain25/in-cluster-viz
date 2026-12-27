package lab

import (
	"cmp"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// Example is what happened to one true entity, to draw it.
type Example struct {
	Entity, Class, Group string
	Right                float64                 // share of its detections that are with the fused entity
	Truth                [][3]float64            // t, lon, lat
	Tracks               map[string][][3]float64 // its detections by track of the tracker
	Reports              [][3]float64
	Images               [][3]float64
	Record               *fusion.Record
}

// Examples lists entities that the tracker lost most often and the fusion put
// together again, most often first.
func (r *Recording) Examples(pts []feedtracker.Point, e *fusion.Engine, most int) (o []Example) {
	owner, groups, track := r.Owner(), r.Groups(), Sources(pts)
	all, tracks := map[string]int{}, map[string]map[string][][3]float64{}
	for i := range r.Items {
		d := r.Items[i].Detection
		if d == nil || owner[d.ID] == "" {
			continue
		}
		who := owner[d.ID]
		all[who]++
		if track[d.ID] == "" {
			continue
		}
		if tracks[who] == nil {
			tracks[who] = map[string][][3]float64{}
		}
		tracks[who][track[d.ID]] = append(tracks[who][track[d.ID]], [3]float64{float64(d.Collected.Unix()), d.Position.Lon, d.Position.Lat})
	}
	mains := Mains(e, owner)
	got := map[string]*fusion.Entity{}
	have := map[string]int{}
	for x, who := range mains {
		n, wrong := 0, 0
		for _, k := range x.Nodes {
			if k.Piece != nil {
				for _, h := range k.Piece.Hits {
					if owner[h.ID] == who {
						n++
					} else {
						wrong++
					}
				}
			}
		}
		if wrong*20 < n && n > have[who] {
			got[who], have[who] = x, n
		}
	}
	for who, x := range got {
		b := r.Beings[who]
		right := float64(have[who]) / float64(all[who])
		if b == nil || right < 0.8 || len(tracks[who]) < 4 {
			continue
		}
		g := Example{Entity: who, Class: b.Class, Group: groups[who], Right: right, Tracks: tracks[who]}
		from, to := x.Span()
		for t := from; t <= to; t += 60 {
			if lon, lat, ok := r.At(b, t); ok {
				g.Truth = append(g.Truth, [3]float64{t, lon, lat})
			}
		}
		if x.Stream != nil {
			for _, k := range x.Stream.Reports {
				g.Reports = append(g.Reports, [3]float64{k.T, k.Lon, k.Lat})
			}
		}
		for _, n := range x.Nodes {
			if n.Image != nil {
				g.Images = append(g.Images, [3]float64{n.A.T, n.A.Lon, n.A.Lat})
			}
		}
		g.Record = e.Graph.Record(x, x.Trail())
		o = append(o, g)
	}
	slices.SortFunc(o, func(a, b Example) int {
		return cmp.Or(cmp.Compare(len(b.Tracks), len(a.Tracks)), cmp.Compare(a.Entity, b.Entity))
	})
	return o[:min(most, len(o))]
}
