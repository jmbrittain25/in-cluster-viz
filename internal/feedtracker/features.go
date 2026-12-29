package feedtracker

import (
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// Features lets every track carry an estimate of what the thing looks like in
// its state, beside place and velocity. The filter does not know of it.
type Features interface {
	New() FeatureState
}

// FeatureState is the part of one track. course is that of the track in radians
// from north and sigma its uncertainty: what radar sees depends on the side.
type FeatureState interface {
	// Compare is the log likelihood ratio that a detection is this thing rather
	// than any other, from features alone. It does not change the state.
	Compare(d *feed.Detection, course, sigma float64) float64
	// Take puts a detection into the state.
	Take(d *feed.Detection, course, sigma float64)
	// Alike is the log likelihood ratio that two states are of one thing.
	Alike(o FeatureState) float64
	// Join takes in all that another state has seen.
	Join(o FeatureState)
	// Say gives classes, likeliest first, and the length with its deviation.
	Say() (classes []feed.Guess, length, sigma float64)
}

// Ways to use features.
const (
	OwnFeatures   = "own"   // size and strength, as this tracker compares them itself
	NoFeatures    = "none"  // a purely kinematic tracker
	StateFeatures = "state" // Features in the state of each track
)

// Modes lists them.
var Modes = []string{OwnFeatures, NoFeatures, StateFeatures}

// Use sets one of the Modes. f is needed for StateFeatures only.
func (tr *Tracker) Use(mode string, f Features) {
	tr.Scorer, tr.features = nil, nil
	switch mode {
	case NoFeatures:
		tr.Scorer = func(string, *feed.Detection, float64, float64) float64 { return 0 }
	case StateFeatures:
		tr.features = f
	}
}

// compare is what features say for a detection and a track.
func (tr *Tracker) compare(t *track, d *feed.Detection, l *radarLook, o *observation, m *match) float64 {
	switch {
	case tr.Scorer != nil:
		return tr.Scorer(t.id, d, m.course, m.wide)
	case t.features != nil:
		return t.features.Compare(d, m.course, m.wide)
	}
	return tr.resembles(t, l, o.kind, m)
}

// alike is what features say for two tracks being one thing.
func (t *track) alike(o *track) float64 {
	if t.features == nil || o.features == nil {
		return 0
	}
	return t.features.Alike(o.features)
}

// describe puts what the features say into a point.
func (t *track) describe(p *feed.TrackPoint) {
	if t.features != nil {
		p.Classes, p.Length, p.LengthSigma = t.features.Say()
	}
}

func knownMode(m string) bool { return slices.Contains(Modes, m) }

// doubt notes that a source nearly went elsewhere.
func (t *track) doubt(id string, lead, limit float64) {
	if lead < limit {
		if t.close == nil {
			t.close = map[string]float64{}
		}
		t.close[id] = math.Round(lead*100) / 100
	}
}
