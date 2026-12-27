package lab

import (
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// LearnGate fits the gate on the detections of a recording.
func (r *Recording) LearnGate() *fusion.GateModel {
	var x [][]float64
	var y []bool
	for i := range r.Items {
		if d := r.Items[i].Detection; d != nil {
			x = append(x, fusion.GateFeatures(d, fusion.NewHit(d).Water))
			y = append(y, len(r.Items[i].Entities) == 0)
		}
	}
	return fusion.LearnGate(x, y)
}

// GateScore says what flagging would do: at each threshold, the share of false
// alarms that it catches and the share of true detections that it hits too.
type GateScore struct {
	False, True int
	AUC         float64
	Curve       [][3]float64 // threshold, caught, wrongly flagged
	// ByFlag counts false alarms and true detections with each flag.
	ByFlag map[string][2]int
}

// ScoreGate runs the gate over a recording.
func (r *Recording) ScoreGate(l *fusion.Learned) GateScore {
	var bad, good []float64
	s := GateScore{ByFlag: map[string][2]int{}}
	for i := range r.Items {
		d := r.Items[i].Detection
		if d == nil {
			continue
		}
		v := l.Judge(d)
		k := 1
		if len(r.Items[i].Entities) == 0 {
			bad = append(bad, v.FalseProb)
			k = 0
		} else {
			good = append(good, v.FalseProb)
		}
		for _, f := range v.Flags {
			c := s.ByFlag[f]
			c[k]++
			s.ByFlag[f] = c
		}
	}
	slices.Sort(bad)
	slices.Sort(good)
	s.False, s.True = len(bad), len(good)
	above := func(v []float64, t float64) float64 {
		i, _ := slices.BinarySearch(v, t)
		return float64(len(v)-i) / float64(max(1, len(v)))
	}
	for _, x := range bad {
		s.AUC += 1 - above(good, x)
	}
	s.AUC /= float64(max(1, len(bad)))
	for t := 0.0; t <= 1.0001; t += 0.02 {
		s.Curve = append(s.Curve, [3]float64{t, above(bad, t), above(good, t)})
	}
	return s
}
