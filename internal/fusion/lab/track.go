package lab

import (
	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
)

// Kinematic runs the stand-in for the low-latency tracker over the detections
// of a recording. scorer nil means that it uses no features at all.
func (r *Recording) Kinematic(scorer func(track string, d *feed.Detection, course, sigma float64) float64) []feedtracker.Point {
	tr := feedtracker.NewTracker()
	tr.Scorer = scorer
	if scorer == nil {
		tr.Scorer = func(string, *feed.Detection, float64, float64) float64 { return 0 }
	}
	var out []feedtracker.Point
	for i := range r.Items {
		if d := r.Items[i].Detection; d != nil {
			out = append(out, tr.Add(d)...)
		}
	}
	return append(out, tr.Finish()...)
}

// Pairs lists entity and identity of each detection, for ScoreIdentity.
func (r *Recording) Pairs(identity map[string]string) [][2]string {
	var o [][2]string
	for i := range r.Items {
		it := &r.Items[i]
		if it.Detection == nil {
			continue
		}
		e := ""
		if len(it.Entities) > 0 {
			e = it.Entities[0]
		}
		o = append(o, [2]string{e, identity[it.Detection.ID]})
	}
	return o
}

// Sources maps each detection to the track that used it.
func Sources(points []feedtracker.Point) map[string]string {
	o := map[string]string{}
	for i := range points {
		for _, s := range points[i].Sources {
			o[s] = points[i].ID
		}
	}
	return o
}

// featured is the stand-in with the comparison of size and strength that it
// brings along itself.
func (r *Recording) featured() []feedtracker.Point {
	tr := feedtracker.NewTracker()
	var out []feedtracker.Point
	for i := range r.Items {
		if d := r.Items[i].Detection; d != nil {
			out = append(out, tr.Add(d)...)
		}
	}
	return append(out, tr.Finish()...)
}
