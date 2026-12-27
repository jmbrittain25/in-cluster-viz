package lab

import (
	"context"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// Fuse runs the fusion over a recording and the output of a tracker, each file
// at its time. each, if not nil, is called before every file.
func (r *Recording) Fuse(ctx context.Context, e *fusion.Engine, points []feedtracker.Point, each func(now float64)) {
	j := 0
	for i := range r.Items {
		if ctx.Err() != nil {
			return
		}
		h := r.Items[i].Header()
		ms := h.Available.UnixMilli()
		for ; j < len(points) && points[j].Issued < ms; j++ {
			e.Add(&points[j].TrackPoint)
		}
		if each != nil {
			each(float64(ms) / 1000)
		}
		e.Add(r.Items[i].Value())
	}
	for ; j < len(points); j++ {
		e.Add(&points[j].TrackPoint)
	}
	e.Round()
}

// Entities maps each detection to its fused entity.
func Entities(e *fusion.Engine) map[string]string {
	o := map[string]string{}
	for ent := range e.Graph.Entities {
		for _, h := range ent.Loose() {
			o[h.ID] = ent.ID
		}
		for _, n := range ent.Nodes {
			if n.Piece != nil {
				for _, h := range n.Piece.Hits {
					o[h.ID] = ent.ID
				}
			}
		}
	}
	return o
}
