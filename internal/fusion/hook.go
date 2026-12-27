package fusion

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// The optional way back into the tracker: a number to add to the score of one
// detection for one track. It holds features only. Place and speed must stay out
// of it, because the tracker has them already and would count them twice.

// Template is what is known of the thing behind a track, ready for comparison:
// one number for each cell of class and length. Late reports, images and earlier
// passes are in it, as soon as they are matched to the track.
type Template struct {
	Ev    Evidence
	total float64
	round int
}

type hook struct {
	made   map[string]*Template
	recent map[string]Evidence // of detections that came after the last round
}

const (
	mostFor     = 3 // limits of a score: features advise, kinematics decide
	mostAgainst = -5
)

// Template returns that of a track, or nil if nothing is known yet.
func (e *Engine) Template(track string) *Template {
	n := e.lastOf[track]
	if n == nil || n.ent == nil {
		if r := e.hook.recent[track]; r != nil {
			return &Template{Ev: r, total: logSum(r, e.Graph.prior)}
		}
		return nil
	}
	t := e.hook.made[track]
	if t == nil || t.round != e.rounds {
		ev := e.Graph.Evidence(n.ent)
		if r := e.hook.recent[track]; r != nil {
			ev.Add(r, 1)
		}
		t = &Template{ev, logSum(ev, e.Graph.prior), e.rounds}
		e.hook.made[track] = t
	}
	return t
}

// Score is the log likelihood ratio that a detection is the thing that a track
// follows, rather than something else, from features alone. course (radians from
// north) and its sigma are those of the track. No answer from memory: zero.
func (e *Engine) Score(track string, d *feed.Detection, course, sigma float64) float64 {
	t := e.Template(track)
	if t == nil {
		return 0
	}
	z := e.look(d, course, sigma)
	p := e.Graph.prior
	s := logSum(sum(t.Ev, z), p) - t.total - logSum(z, p)
	return clamp(e.Learned.Feature*s, mostAgainst, mostFor)
}

// look is the evidence of one detection.
func (e *Engine) look(d *feed.Detection, course, sigma float64) Evidence {
	l := Prepare(d, course, math.Min(sigma, 2))
	return e.Libs.For(d.HRR.Bandwidth).Evidence(&l, e.Learned.Tune.HRRTrust)
}

// follow keeps the templates of tracks up to date between two rounds.
func (h *hook) follow(e *Engine, p *Piece) {
	if e.lastOf[p.Track] != nil && e.nodes[p] != nil {
		return // the next round will do; one look more changes little
	}
	hit := p.Hits[len(p.Hits)-1]
	if hit.raw == nil {
		return
	}
	r := h.recent[p.Track]
	if r == nil {
		r = NewEvidence()
		h.recent[p.Track] = r
		if hit.Mode != wire.Air {
			r.Add(TerrainEvidence(hit.Water), 1)
		}
	}
	r.Add(e.look(hit.raw, p.tip.Course(), courseDoubt(&p.tip)), 0.5)
}
