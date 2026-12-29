package feedtracker

import (
	"math"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// strength is a state of one number: the mean radar cross section.
type strength struct{ n, sum float64 }

type strengths struct{}

func (strengths) New() FeatureState { return &strength{} }

func (s *strength) mean() float64 { return s.sum / s.n }

func (s *strength) Compare(d *feed.Detection, _, _ float64) float64 {
	return 3 - min(math.Abs(d.RCS-s.mean()), 15)
}
func (s *strength) Take(d *feed.Detection, _, _ float64) { s.n, s.sum = s.n+1, s.sum+d.RCS }
func (s *strength) Alike(o FeatureState) float64 {
	return 3 - math.Abs(s.mean()-o.(*strength).mean())
}
func (s *strength) Join(o FeatureState) {
	b := o.(*strength)
	s.n, s.sum = s.n+b.n, s.sum+b.sum
}
func (s *strength) Say() ([]feed.Guess, float64, float64) {
	return []feed.Guess{{Name: "thing", Prob: 1}}, s.mean(), 1
}

// Two ships meet, one far brighter than the other, while nothing is seen. They
// turn back, so that place and speed speak for the wrong one.
func meet(t *testing.T) *scene {
	s := newScene(5)
	seen := func(t float64) bool { return t < 3000 || t > 3900 }
	a := &thing{name: "a", mode: "maritime", lon: 28, lat: 33, speed: 8, course: math.Pi / 2, length: 200, seen: seen}
	b := &thing{name: "b", mode: "maritime", lon: 28.55, lat: 33, speed: 8, course: -math.Pi / 2, seen: seen}
	s.play([]*thing{a, b}, 0, 3450, 300)
	a.course, b.course = b.course, a.course
	s.play([]*thing{a, b}, 3450, 7200, 300)
	order(s.items)
	return s
}

func run(s *scene, tr *Tracker) (out []Point) {
	for _, v := range s.items {
		out = append(out, tr.Add(v)...)
	}
	return append(out, tr.Finish()...)
}

func TestFeaturesInState(t *testing.T) {
	s := meet(t)
	mixed := map[string]int{}
	for _, mode := range []string{NoFeatures, StateFeatures} {
		tr := NewTracker()
		tr.Use(mode, strengths{})
		ps := run(s, tr)
		_, mixed[mode] = s.score(t, ps)
		for _, p := range ps {
			if (p.Length > 0) != (mode == StateFeatures) {
				t.Fatalf("%s: a point says length %v", mode, p.Length)
			}
		}
	}
	if mixed[NoFeatures] == 0 || mixed[StateFeatures] != 0 {
		t.Errorf("detections in the wrong track: %v", mixed)
	}
}

func TestSaysWhatWasClose(t *testing.T) {
	s := meet(t)
	tr := NewTracker()
	tr.Use(NoFeatures, nil)
	tr.Close = 5
	n := 0
	for _, p := range run(s, tr) {
		for id, lead := range p.Close {
			n++
			if lead >= 5 {
				t.Errorf("%s was ahead by %v", id, lead)
			}
		}
	}
	if n == 0 {
		t.Error("nothing was close where two ships met")
	}
	for _, p := range run(s, NewTracker()) {
		if p.Close != nil {
			t.Fatal("close choices are named without being asked for")
		}
	}
}
