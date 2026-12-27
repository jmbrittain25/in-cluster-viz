package fusion

import (
	"fmt"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Cutter turns the output of the tracker into pieces. It needs nothing from the
// tracker but its track points: which detections stand behind each of them. The
// states of the tracker are not used as measurements, because they hold the same
// detections and would count them twice.
type Cutter struct {
	cut   Cut
	hits  map[string]*Hit // detections that no track has claimed yet
	open  map[string]*Piece
	parts map[string]int
	gate  *GateModel
}

func NewCutter(c Cut, gate *GateModel) *Cutter {
	return &Cutter{cut: c, hits: map[string]*Hit{}, open: map[string]*Piece{}, parts: map[string]int{}, gate: gate}
}

// Detect remembers a detection until a track claims it.
func (c *Cutter) Detect(d *feed.Detection) {
	h := NewHit(d)
	h.bogus = c.gate.Prob(GateFeatures(d, h.Water))
	c.hits[d.ID] = h
}

// Unclaimed takes out the detections that arrived before t and that no track
// wanted until now.
func (c *Cutter) Unclaimed(t float64) []*Hit {
	var o []*Hit
	for _, id := range sortedKeys(c.hits) {
		if h := c.hits[id]; h.arrived < t {
			o = append(o, h)
			delete(c.hits, id)
		}
	}
	return o
}

// Track takes one track point and returns the pieces that it changed.
func (c *Cutter) Track(tp *feed.TrackPoint) []*Piece {
	var changed []*Piece
	p := c.open[tp.ID]
	mark := func() {
		if p != nil && (len(changed) == 0 || changed[len(changed)-1] != p) {
			changed = append(changed, p)
		}
	}
	for _, id := range tp.Sources {
		h := c.hits[id]
		if h == nil {
			continue // not a detection, or claimed already
		}
		delete(c.hits, id)
		if h.bogus > 0.95 {
			continue
		}
		was := p
		if p != nil && h.Obs.T >= p.Hits[len(p.Hits)-1].Obs.T {
			lead, close := tp.Close[id]
			if c.cut.splitAt(p, h) || close && lead < c.cut.Close {
				p.done = true
				mark() // a last time
				p = nil
			}
		}
		if p == nil {
			part := c.parts[tp.ID]
			c.parts[tp.ID]++
			p = &Piece{ID: fmt.Sprintf("%s.%d", tp.ID, part), Track: tp.ID, Part: part, Kind: kindOf(h)}
			c.open[tp.ID] = p
			if was != nil {
				was.next = p
			}
		}
		p.insert(h)
		mark()
	}
	if tp.Status == "dropped" && p != nil {
		p.done = true
		mark()
		delete(c.open, tp.ID)
	}
	return changed
}

func kindOf(h *Hit) wire.Kind {
	switch {
	case h.Mode == wire.Air:
		return wire.Air
	case h.Water > 0.5:
		return wire.Maritime
	}
	return wire.Ground
}

// insert keeps the hits in order of time: detections can arrive a little late.
func (p *Piece) insert(h *Hit) {
	i := len(p.Hits)
	for i > 0 && p.Hits[i-1].Obs.T > h.Obs.T {
		i--
	}
	p.Hits = append(p.Hits, nil)
	copy(p.Hits[i+1:], p.Hits[i:])
	p.Hits[i] = h
	if i == len(p.Hits)-1 {
		p.lead(i)
		return
	}
	for i := range p.Hits { // it came late: once more from the start
		p.lead(i)
	}
}
