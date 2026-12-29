package fusion

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// TrackFeatures is the evidence of the fusion as a part of the state of a
// tracker: an example of what a low-latency tracker can do by itself. It knows
// radar only, and needs nothing from the fusion while it runs.
type TrackFeatures struct {
	Libs   Libraries
	Tune   Tune
	Weight float64 // of a comparison, against the tracker's kinematic score
	Least  float64 // limits of a comparison: features advise, kinematics decide
	Most   float64
	prior  Evidence
}

// NewTrackFeatures has weight and limits chosen on the training day. They are wider
// than those of the hook, since the tracker feels them at once and can recover.
func NewTrackFeatures(l *Learned, libs Libraries) *TrackFeatures {
	return &TrackFeatures{libs, l.Tune, 1, -12, 6, l.Prior()}
}

// New is the state of a track that begins.
func (f *TrackFeatures) New() feedtracker.FeatureState {
	return &trackState{f: f, looks: NewEvidence(), ground: NewEvidence(), sides: map[int]int{}}
}

// trackState is what a track remembers: two short lists of numbers that detections
// add to, and how many looks came from each side.
type trackState struct {
	f      *TrackFeatures
	looks  Evidence // of strength and profile
	ground Evidence // of terrain and search mode
	places int
	sides  map[int]int
}

// evidence is the state as one log likelihood for each cell.
func (s *trackState) evidence() Evidence {
	e := NewEvidence()
	if n := float64(len(s.sides)); n > 0 {
		e.Add(s.looks, effective(n, s.f.Tune.Across)/n)
	}
	if n := float64(s.places); n > 0 {
		e.Add(s.ground, effective(n, 0.3)/n)
	}
	return e
}

func (s *trackState) look(d *feed.Detection, course, sigma float64) (Look, Evidence) {
	l := Prepare(d, course, math.Min(sigma, 2))
	return l, s.f.Libs.For(d.HRR.Bandwidth).Evidence(&l, s.f.Tune.HRRTrust)
}

func (s *trackState) Compare(d *feed.Detection, course, sigma float64) float64 {
	if len(s.sides) == 0 {
		return 0
	}
	_, z := s.look(d, course, sigma)
	e, p := s.evidence(), s.f.prior
	return clamp(s.f.Weight*(logSum(sum(e, z), p)-logSum(e, p)-logSum(z, p)), s.f.Least, s.f.Most)
}

func (s *trackState) Take(d *feed.Detection, course, sigma float64) {
	l, z := s.look(d, course, sigma)
	k := int(l.Az/s.f.Tune.SideDeg) + 1000*int(l.El/15)
	// Looks from one side repeat each other: each says less than the one before.
	n := float64(s.sides[k])
	s.looks.Add(z, effective(n+1, s.f.Tune.Repeat)-effective(n, s.f.Tune.Repeat))
	s.sides[k]++
	s.places++
	if wire.ParseKind(d.Mode) == wire.Air {
		s.ground.Add(modeEvidence(1), 1)
		return
	}
	c := d.Position.ENU()
	s.ground.Add(TerrainEvidence(Water(d.Position.Lon, d.Position.Lat, [3]float64{c[0] + 4, c[1], c[3] + 4})), 1)
	s.ground.Add(modeEvidence(0), 1)
}

func (s *trackState) Alike(o feedtracker.FeatureState) float64 {
	b, ok := o.(*trackState)
	if !ok {
		return 0
	}
	return clamp(s.f.Weight*Same(s.evidence(), b.evidence(), s.f.prior), s.f.Least, s.f.Most)
}

func (s *trackState) Join(o feedtracker.FeatureState) {
	b, ok := o.(*trackState)
	if !ok {
		return
	}
	s.looks.Add(b.looks, 1)
	s.ground.Add(b.ground, 1)
	s.places += b.places
	for k, n := range b.sides {
		s.sides[k] += n
	}
}

func (s *trackState) Say() ([]feed.Guess, float64, float64) {
	b := s.evidence().Beliefs(s.f.prior)
	return b.Guesses(), round(b.Length, 1), round(b.Sigma, 1)
}
