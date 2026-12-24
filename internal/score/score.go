// Package score compares a tracker's output with the truth: position error,
// missed and false tracks, identity switches, and whether the stated
// uncertainty holds the true position as often as it claims.
package score

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

const (
	// A track further than this from every true object matches nothing.
	gate = 20e3
	// chi-square at 95%, for 3 and 2 degrees of freedom
	chi95     = 7.815
	chi95Flat = 5.991
)

// Leads are the look-ahead times scored, in minutes. Zero is the current state.
var Leads = []int{0, 5, 15, 30, 60}

// moments returns the times to score: about every ten minutes, and closer
// together in a short recording. They leave the tracker some time to get going.
// The steps are uneven, in whole minutes, as truth usually is. With even steps
// every check could fall right on a report of a tracker that reports at round
// times, and miss how far its tracks drift from the truth until the next one.
// The steps are odd, so that checks on a tracker that reports every two minutes
// find a fresh and an old report in turn, which the page's charts even out.
func moments(from, to time.Time) []time.Time {
	long := to.Sub(from)
	steps := []time.Duration{9, 11, 9}
	switch {
	case long <= 40*time.Minute:
		steps = []time.Duration{1}
	case long <= 80*time.Minute:
		steps = []time.Duration{3, 1, 3}
	case long <= 200*time.Minute:
		steps = []time.Duration{5, 3, 5}
	}
	at := from.Add(min(10*time.Minute, long/5))
	if t := at.Truncate(time.Minute); t.Before(at) {
		at = t.Add(time.Minute)
	}
	var out []time.Time
	for i := 0; !at.After(to); i++ {
		out = append(out, at)
		at = at.Add(steps[i%len(steps)] * time.Minute)
	}
	return out
}

type tally struct {
	truth, tracks, matched, switches int
	errs                             []float64
	inside                           int
	velErrs                          []float64
	velInside                        int
}

// Run scores a whole dataset and stores the result. A track counts until stale
// after its last report, as it does on the map.
func Run(ctx context.Context, st *store.Store, set store.Dataset, stale time.Duration) error {
	if set.Truth == 0 || set.Tracks == 0 {
		return nil
	}
	begun := time.Now()
	if err := st.ClearScores(ctx, set.Name); err != nil {
		return err
	}
	last := map[string]string{} // object to the track that last followed it
	// Projections made earlier, waiting for the truth at the time they predict.
	type guess struct {
		object string
		lead   int
		p      store.FullState
		kind   wire.Kind
	}
	due := map[int64][]guess{}
	n := 0
	for _, at := range moments(set.From, set.To) {
		tracks, err := st.TrackStates(ctx, set.Name, at, stale)
		if err != nil {
			return err
		}
		truth, err := st.TruthAt(ctx, set.Name, at.Add(time.Second), nil)
		if err != nil {
			return err
		}
		if len(truth) == 0 {
			continue
		}
		byID := make(map[string]*wire.Truth, len(truth))
		for i := range truth {
			move(&truth[i], at)
			byID[truth[i].Object] = &truth[i]
		}
		tallies := map[[2]int]*tally{}
		get := func(k wire.Kind, lead int) *tally {
			t := tallies[[2]int{int(k), lead}]
			if t == nil {
				t = &tally{}
				tallies[[2]int{int(k), lead}] = t
			}
			return t
		}
		for i := range truth {
			get(truth[i].Kind, 0).truth++
		}
		pairs := match(tracks, truth)
		var rows []store.Match
		var faults []store.Fault
		tracked, followed := make([]bool, len(truth)), make([]bool, len(tracks))
		for i := range tracks {
			get(tracks[i].Kind, 0).tracks++
		}
		for _, m := range pairs {
			t, o := &tracks[m.track], &truth[m.truth]
			tracked[m.truth], followed[m.track] = true, true
			c := get(o.Kind, 0)
			c.matched++
			c.add(m.dist, t.FullState, o)
			c.addVelocity(t, o)
			if prev := last[o.Object]; prev != "" && prev != t.ID {
				c.switches++
				faults = append(faults, store.Fault{Fault: store.Switched, ID: o.Object})
			}
			last[o.Object] = t.ID
			rows = append(rows, store.Match{Track: t.ID, Object: o.Object, Err: float32(m.dist)})
			for _, p := range t.Projected {
				lead := int(math.Round(p.T.Sub(t.T).Minutes()))
				if slices.Contains(Leads, lead) && lead > 0 {
					due[p.T.UnixMilli()] = append(due[p.T.UnixMilli()], guess{o.Object, lead, p, o.Kind})
				}
			}
		}
		for i, ok := range tracked {
			if !ok {
				faults = append(faults, store.Fault{Fault: store.Missed, ID: truth[i].Object})
			}
		}
		for i, ok := range followed {
			if !ok {
				faults = append(faults, store.Fault{Fault: store.FalseTrack, ID: tracks[i].ID})
			}
		}
		// Check the projections that were made for this moment, and for the
		// few minutes since the last one.
		for ms, gs := range due {
			if ms > at.UnixMilli() {
				continue
			}
			delete(due, ms)
			when := time.UnixMilli(ms)
			where := byID
			if !when.Equal(at) {
				then, err := st.TruthAt(ctx, set.Name, when.Add(time.Second), nil)
				if err != nil {
					return err
				}
				where = map[string]*wire.Truth{}
				for i := range then {
					move(&then[i], when)
					where[then[i].Object] = &then[i]
				}
			}
			for _, g := range gs {
				if o := where[g.object]; o != nil {
					c := get(g.kind, g.lead)
					c.matched++
					c.add(geo.Distance(g.p.Lon, g.p.Lat, o.Lon, o.Lat), g.p, o)
				}
			}
		}
		var out []store.Score
		for k, c := range tallies {
			slices.Sort(c.errs)
			slices.Sort(c.velErrs)
			q := func(errs []float64, f float64) float32 {
				if len(errs) == 0 {
					return 0
				}
				return float32(errs[min(len(errs)-1, int(f*float64(len(errs))))])
			}
			s := store.Score{T: at, Kind: wire.Kind(k[0]).String(), LeadMin: uint16(k[1]), Matched: uint32(c.matched),
				ErrMedian: q(c.errs, 0.5), ErrP95: q(c.errs, 0.95), VelMedian: q(c.velErrs, 0.5)}
			if k[1] == 0 {
				s.Truth, s.Tracks, s.Switches = uint32(c.truth), uint32(c.tracks), uint32(c.switches)
				s.Missed, s.False = uint32(max(0, c.truth-c.matched)), uint32(max(0, c.tracks-c.matched))
			}
			if c.matched > 0 {
				s.Inside95 = float32(c.inside) / float32(c.matched)
				s.VelInside95 = float32(c.velInside) / float32(c.matched)
			}
			out = append(out, s)
		}
		if err := st.SaveScores(ctx, set.Name, at, out, rows, faults); err != nil {
			return err
		}
		n++
	}
	slog.Info("tracker scored", "dataset", set.Name, "moments", n, "took", time.Since(begun).Round(100*time.Millisecond))
	return nil
}

func move(o *wire.Truth, at time.Time) {
	dt := float64(at.UnixMilli()-o.T) / 1000
	o.Lon, o.Lat = geo.Step(o.Lon, o.Lat, float64(o.VE)*dt, float64(o.VN)*dt)
	o.Alt += o.VU * float32(dt)
}

func (c *tally) add(dist float64, s store.FullState, o *wire.Truth) {
	c.errs = append(c.errs, dist)
	// Measure the offset in the frame of the estimate, in three dimensions.
	r := geo.ENU(s.Lon, s.Lat)
	d := geo.ToECEF(o.Lon, o.Lat, float64(o.Alt)).Sub(geo.ToECEF(s.Lon, s.Lat, float64(s.Alt))).Mul(&r)
	if dist > 30e3 {
		// Over long distances the ground curves away from the flat frame.
		e, n := geo.Offset(s.Lon, s.Lat, o.Lon, o.Lat)
		d = geo.Vec3{e, n, float64(o.Alt - s.Alt)}
	}
	if inside95(d, s.Cov) {
		c.inside++
	}
}

func (c *tally) addVelocity(t *store.TrackState, o *wire.Truth) {
	d := geo.Vec3{float64(o.VE), float64(o.VN), float64(o.VU)}.Sub(t.Vel)
	c.velErrs = append(c.velErrs, math.Hypot(d[0], d[1]))
	if inside95(d, t.VelCov) {
		c.velInside++
	}
}

// inside95 reports whether an offset lies in the ellipsoid that should hold 95%
// of them. A tracker that keeps ships or cars on the surface states no
// uncertainty in height, and is judged on the map only.
func inside95(d geo.Vec3, c geo.Cov3) bool {
	if c[5] <= 1e-6*max(c[0], c[3]) {
		det := c[0]*c[3] - c[1]*c[1]
		return det > 0 && (c[3]*d[0]*d[0]-2*c[1]*d[0]*d[1]+c[0]*d[1]*d[1])/det <= chi95Flat
	}
	m, ok := mahalanobis(d, c)
	return ok && m <= chi95
}

func mahalanobis(d geo.Vec3, c geo.Cov3) (float64, bool) {
	a, b, e, f, g, h := c[0], c[1], c[2], c[3], c[4], c[5]
	A, B, C := f*h-g*g, e*g-b*h, b*g-e*f
	det := a*A + b*B + e*C
	if det <= 0 {
		return 0, false
	}
	D, E, F := a*h-e*e, b*e-a*g, a*f-b*b
	return (d[0]*(A*d[0]+B*d[1]+C*d[2]) + d[1]*(B*d[0]+D*d[1]+E*d[2]) + d[2]*(C*d[0]+E*d[1]+F*d[2])) / det, true
}

type pair struct {
	track, truth int
	dist         float64
}

// match pairs tracks with true objects of the same type one to one, nearest
// pairs first.
func match(tracks []store.TrackState, truth []wire.Truth) []pair {
	type cell struct {
		k    wire.Kind
		x, y int
	}
	const deg = 0.25
	cols := int(360 / deg)
	key := func(k wire.Kind, lon, lat float64) cell {
		return cell{k, int((geo.WrapLon(lon) + 180) / deg), int((lat + 90) / deg)}
	}
	grid := map[cell][]int{}
	for i := range truth {
		k := key(truth[i].Kind, truth[i].Lon, truth[i].Lat)
		grid[k] = append(grid[k], i)
	}
	var cands []pair
	for i := range tracks {
		t := &tracks[i]
		c := key(t.Kind, t.Lon, t.Lat)
		wide := int(math.Ceil(gate / (111e3 * deg * math.Max(0.02, math.Cos(t.Lat*geo.Deg)))))
		for dx := -wide; dx <= wide; dx++ {
			for dy := -1; dy <= 1; dy++ {
				for _, j := range grid[cell{c.k, ((c.x+dx)%cols + cols) % cols, c.y + dy}] {
					if d := geo.Distance(t.Lon, t.Lat, truth[j].Lon, truth[j].Lat); d <= gate {
						cands = append(cands, pair{i, j, d})
					}
				}
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].dist < cands[j].dist })
	usedT, usedO := make([]bool, len(tracks)), make([]bool, len(truth))
	var out []pair
	for _, c := range cands {
		if !usedT[c.track] && !usedO[c.truth] {
			usedT[c.track], usedO[c.truth] = true, true
			out = append(out, c)
		}
	}
	return out
}
