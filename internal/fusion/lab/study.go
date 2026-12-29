package lab

import (
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// Study teaches the library from entities that reported what they are, as the
// fusion matched them. It goes over the stored detections a second time, as a
// nightly job would. It returns the better library and the number of looks.
func (r *Recording) Study(e *fusion.Engine) (fusion.Libraries, float64) {
	type label struct {
		class  []float64
		course float64
		doubt  float64
	}
	labels := map[string]label{}
	for x := range e.Graph.Entities {
		s := x.Stream
		if s == nil {
			continue
		}
		class := s.Stated(e.Learned.Prior())
		for _, n := range x.Nodes {
			if n.Piece == nil {
				continue
			}
			for i, h := range n.Piece.Hits {
				k := &n.Piece.Path[i]
				labels[h.ID] = label{class, k.Course(), k.CourseDoubt()}
			}
		}
	}
	st := fusion.NewStudy(e.Libs)
	for i := range r.Items {
		if d := r.Items[i].Detection; d != nil {
			if l, ok := labels[d.ID]; ok {
				st.See(d, l.course, l.doubt, l.class, 0.5)
			}
		}
	}
	return st.Libraries(), st.Seen
}
