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
	// The same for a run of the simulator, whose entities crowd in ports.
	runGate = 5e3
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
	s := New(st, set.Name, stale, moments(set.From, set.To))
	n, err := s.Advance(ctx, set.To)
	if err == nil {
		slog.Info("tracker scored", "dataset", set.Name, "moments", n, "took", time.Since(begun).Round(100*time.Millisecond))
	}
	return err
}

// Scorer goes through the moments of a dataset in order, as far as there is
// data, and can go on from there later.
type Scorer struct {
	st    *store.Store
	name  string
	stale time.Duration
	left  []time.Time
	// Seen, for a run of the simulator, gives when each entity was last measured,
	// by what had arrived at a moment. See Fair.
	Seen func(ctx context.Context, at time.Time) (map[string]time.Time, error)
	// Kinds are the other domains that an entity may be tracked in: an aircraft
	// on an apron is on the ground, but a tracker may well call it air.
	Kinds map[string]wire.Kind

	last map[string]string // object to the track that last followed it
	due  map[int64][]guess
}

// guess is a projection made earlier, waiting for the truth at the time it is for.
type guess struct {
	object string
	lead   int
	p      store.FullState
	kind   wire.Kind
}

// Fair says how long ago an entity may have been measured last to count as one
// that a tracker should follow. Most entities of a run are parked or out of
// sight for hours, and no tracker can know of those. One that was measured
// within Matchable may still be what a track follows.
const (
	Fair      = 30 * time.Minute
	Matchable = 6 * time.Hour
)

// Fresh is how old a report may be to judge its velocity in a run. The report
// states the velocity, and how sure it is, for its own time. What turns or stops
// later says nothing about either, and satellites come by only every few minutes.
const Fresh = 20 * time.Second

// vague says that a track claims no place to speak of: by its own covariance it
// is 95% sure only of an area wider than the distance within which it could
// match. In a run, such a track without an object is not a false one.
func vague(c geo.Cov3) bool {
	widest := (c[0]+c[3])/2 + math.Hypot((c[0]-c[3])/2, c[1])
	return widest*chi95Flat > runGate*runGate
}

func New(st *store.Store, name string, stale time.Duration, at []time.Time) *Scorer {
	return &Scorer{st: st, name: name, stale: stale, left: at, last: map[string]string{}, due: map[int64][]guess{}}
}

// Moments returns the times to score in a dataset.
func Moments(from, to time.Time) []time.Time { return moments(from, to) }

// Advance scores the moments up to a time, and returns how many it scored.
func (r *Scorer) Advance(ctx context.Context, until time.Time) (n int, err error) {
	for len(r.left) > 0 && !r.left[0].After(until) {
		done, err := r.moment(ctx, r.left[0])
		if err != nil {
			return n, err
		}
		r.left = r.left[1:]
		if done {
			n++
		}
	}
	return n, nil
}

func (r *Scorer) moment(ctx context.Context, at time.Time) (bool, error) {
	st, last, due := r.st, r.last, r.due
	tracks, err := st.TrackStates(ctx, r.name, at, r.stale)
	if err != nil {
		return false, err
	}
	truth, err := st.TruthAt(ctx, r.name, at.Add(time.Second), nil)
	if err != nil {
		return false, err
	}
	if len(truth) == 0 {
		return false, nil
	}
	var seen map[string]time.Time
	if r.Seen != nil {
		if seen, err = r.Seen(ctx, at); err != nil {
			return false, err
		}
		// What the tracker gave up is no track any more, as on the map.
		notes, err := st.TrackNotes(ctx, r.name, store.Window{From: at.Add(-r.stale), To: at})
		if err != nil {
			return false, err
		}
		tracks = slices.DeleteFunc(tracks, func(t store.TrackState) bool { return notes[t.ID].Status == "dropped" })
		truth = slices.DeleteFunc(truth, func(o wire.Truth) bool { return at.Sub(seen[o.Object]) > Matchable })
	}
	for i := range truth {
		move(&truth[i], at)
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
	near := gate
	if r.Seen != nil {
		near = runGate
	}
	pairs := match(tracks, truth, near, r.Kinds)
	var rows []store.Match
	var faults []store.Fault
	tracked, followed := make([]bool, len(truth)), make([]bool, len(tracks))
	for _, m := range pairs {
		t, o := &tracks[m.track], &truth[m.truth]
		tracked[m.truth], followed[m.track] = true, true
		c := get(o.Kind, 0)
		c.tracks++
		c.matched++
		c.add(m.dist, t.FullState, o)
		if r.Seen == nil || at.Sub(t.T) <= Fresh {
			c.addVelocity(t, o)
		}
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
		if !ok && r.Seen != nil && at.Sub(seen[truth[i].Object]) > Fair {
			continue
		}
		get(truth[i].Kind, 0).truth++
		if !ok {
			faults = append(faults, store.Fault{Fault: store.Missed, ID: truth[i].Object})
		}
	}
	for i, ok := range followed {
		if !ok && (r.Seen == nil || !vague(tracks[i].Cov)) {
			get(tracks[i].Kind, 0).tracks++
			faults = append(faults, store.Fault{Fault: store.FalseTrack, ID: tracks[i].ID})
		}
	}
	// Check the projections that were made for this moment, and for the
	// few minutes since the last one.
	then := map[int64]map[string]*wire.Truth{} // by the time of the look, which many share
	for ms, gs := range due {
		if ms > at.UnixMilli() {
			continue
		}
		delete(due, ms)
		when := time.UnixMilli(ms)
		look := r.lookAt(when)
		where := then[look.UnixMilli()]
		if where == nil {
			ts, err := st.TruthAt(ctx, r.name, look, nil)
			if err != nil {
				return false, err
			}
			where = make(map[string]*wire.Truth, len(ts))
			for i := range ts {
				where[ts[i].Object] = &ts[i]
			}
			then[look.UnixMilli()] = where
		}
		for _, g := range gs {
			if state := where[g.object]; state != nil {
				o := *state
				move(&o, when)
				c := get(g.kind, g.lead)
				c.matched++
				c.add(geo.Distance(g.p.Lon, g.p.Lat, o.Lon, o.Lat), g.p, &o)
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
		}
		if len(c.velErrs) > 0 {
			s.VelInside95 = float32(c.velInside) / float32(len(c.velErrs))
		}
		out = append(out, s)
	}
	if err := st.SaveScores(ctx, r.name, at, out, rows, faults); err != nil {
		return false, err
	}
	return true, nil
}

// lookAt is the moment whose newest true states serve for a projection to when.
// The truth of a run is written on the minute, and its tracks report at any
// second. One look for each minute then finds the same as one for each track,
// hundreds of times faster.
func (r *Scorer) lookAt(when time.Time) time.Time {
	at := when.Add(time.Second)
	if r.Seen != nil {
		at = at.Truncate(time.Minute)
	}
	return at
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
func match(tracks []store.TrackState, truth []wire.Truth, gate float64, also map[string]wire.Kind) []pair {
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
		if o := also[truth[i].Object]; o != wire.Unknown && o != truth[i].Kind {
			k.k = o
			grid[k] = append(grid[k], i)
		}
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
