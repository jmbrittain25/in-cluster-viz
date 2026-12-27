package imagery

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// PlaceName names a site in tasks and images. A town's port and airfield have
// the same name in the world, so the kind goes with it.
func PlaceName(s *world.Site) string {
	if s.Kind == world.Ground {
		return s.Name
	}
	return s.Name + " " + string(s.Kind)
}

// need is how much images of one place are wanted.
type need struct {
	site    *world.Site
	aims    [][2]float64 // middles of images, best first, local metres
	next    int          // the aim of the next task
	prio    int          // 1, most urgent, to 5
	revisit time.Duration
	// hot is a time in which something is going on there: more images, sooner.
	hotFrom, hotTo time.Time
	taken          []moment // images that were made
}

type moment struct {
	at   time.Time
	kind string
}

// task is one planned image.
type task struct {
	id       int
	need     *need
	aim      [2]float64
	sat      *sat
	at       time.Time
	from, to time.Time // when the geometry allows it
	prio     int
	adHoc    bool
	wire     wire.Task
}

// request is a sudden wish for an image, whatever the regular plan says.
type request struct {
	need     *need
	made     time.Time
	deadline time.Time
	done     bool // taken, or its task is fixed
}

type planner struct {
	env      hifi.Env
	cfg      Config
	sats     []*sat
	needs    []*need
	requests []*request // by time made
	tasks    []*task    // planned and not yet taken, by time
	number   int
	nextPlan time.Time
}

// freeze is how long before an image its task can no longer change: commands
// are on their way to the satellite then.
const freeze = 40 * time.Minute

func newPlanner(env hifi.Env, cfg Config, sats []*sat, sites []world.Site) *planner {
	p := &planner{env: env, cfg: cfg, sats: sats, nextPlan: env.Start}
	r := env.Rand("imagery needs")
	hours := env.End.Sub(env.Start).Hours()
	for i := range sites {
		st := &sites[i]
		n := &need{site: st, aims: aims(st, sats)}
		// Ports and airfields are watched closest.
		switch st.Kind {
		case world.Port:
			n.prio, n.revisit = 2+r.IntN(3), 20*time.Hour
		case world.Airfield:
			n.prio, n.revisit = 2+r.IntN(3), 20*time.Hour
		default:
			n.prio, n.revisit = 3+r.IntN(3), 32*time.Hour
		}
		n.revisit = time.Duration(float64(n.revisit) * (0.6 + 0.2*float64(n.prio)) / cfg.Demand)
		if r.Float64() < 0.25 {
			from := env.Start.Add(time.Duration(r.Float64() * hours * float64(time.Hour)))
			n.hotFrom, n.hotTo = from, from.Add(time.Duration((12+24*r.Float64())*float64(time.Hour)))
		}
		p.needs = append(p.needs, n)
	}
	if cfg.AdHoc > 0 && len(p.needs) > 0 {
		q := env.Rand("imagery requests")
		for at := env.Start; ; {
			at = at.Add(time.Duration(q.ExpFloat64() / cfg.AdHoc * 24 * float64(time.Hour))).Truncate(time.Second)
			if !at.Before(env.End) {
				break
			}
			p.requests = append(p.requests, &request{need: p.needs[q.IntN(len(p.needs))], made: at, deadline: at.Add(time.Duration(10+14*q.Float64()) * time.Hour)})
		}
	}
	return p
}

// aims chooses where images of a site are centred: where most places to stand
// are, and then what is left if that is worth an image of its own.
func aims(st *world.Site, sats []*sat) [][2]float64 {
	side := math.Inf(1)
	for _, s := range sats {
		side = min(side, float64(s.Pixels)*s.GSD)
	}
	half := side*0.5 - 60
	var left []world.Slot
	for _, s := range st.Slots {
		if s.Kind != "anchorage" && math.Hypot(s.E, s.N) < st.Radius+side {
			left = append(left, s)
		}
	}
	all := len(left)
	var out [][2]float64
	for len(left) > 0 && len(out) < 3 {
		best, at := 0, [2]float64{}
		for _, c := range left {
			n, e, no := 0, 0.0, 0.0
			for _, s := range left {
				if math.Abs(s.E-c.E) < half*0.7 && math.Abs(s.N-c.N) < half*0.7 {
					n, e, no = n+1, e+s.E, no+s.N
				}
			}
			if n > best {
				best, at = n, [2]float64{e / float64(n), no / float64(n)}
			}
		}
		if len(out) > 0 && best*5 < all {
			break
		}
		out = append(out, at)
		left = slices.DeleteFunc(left, func(s world.Slot) bool {
			return math.Abs(s.E-at[0]) < half && math.Abs(s.N-at[1]) < half
		})
	}
	if len(out) == 0 {
		out = [][2]float64{{0, 0}}
	}
	return out
}

// step gives the tasks to publish now: new ones, new versions and cancellations.
func (p *planner) step(now time.Time) []*task {
	due := !now.Before(p.nextPlan)
	for _, r := range p.requests {
		due = due || r.made.Equal(now)
	}
	if !due {
		return nil
	}
	if !now.Before(p.nextPlan) {
		p.nextPlan = now.Add(p.cfg.PlanEvery)
	}
	return p.replan(now)
}

// due removes and returns the tasks of the second that starts now.
func (p *planner) due(now time.Time) []*task {
	n := 0
	for n < len(p.tasks) && p.tasks[n].at.Before(now.Add(time.Second)) {
		t := p.tasks[n]
		t.need.taken = append(t.need.taken, moment{t.at, t.sat.kind})
		n++
	}
	o := p.tasks[:n]
	p.tasks = p.tasks[n:]
	return o
}

// access is a chance to take an image: one pass of a satellite.
type access struct {
	need     *need
	sat      *sat
	from, to time.Time
	best     time.Time // highest above the horizon
	el       float64   // then, radians
	quality  float64   // 0 to 1, by geometry and light
	cloud    float64   // forecast
}

const lookEvery = 20 * time.Second

// accesses predicts every pass over every site from now to until.
func (p *planner) accesses(now, from, until time.Time) []access {
	type spot struct {
		ecef, up geo.Vec3
	}
	spots := make([]spot, len(p.needs))
	for i, n := range p.needs {
		spots[i] = spot{geo.ToECEF(n.site.Lon, n.site.Lat, n.site.Alt), geo.ENU(n.site.Lon, n.site.Lat)[2]}
	}
	middle := geo.ToECEF((world.West+world.East)/2, (world.South+world.North)/2, 0)
	var out []access
	for _, s := range p.sats {
		// No site of the region is in view from further than this.
		far := 1200e3 + s.AltitudeKm*1000*1.6
		var before, twice []float64 // sine of the elevation at each site, one and two looks ago
		for t := from; t.Before(until); t = t.Add(lookEvery) {
			pos, _ := s.At(t)
			if d := pos.Sub(middle).Norm(); d > far {
				before, twice = nil, nil
				// It cannot arrive sooner than this.
				if jump := time.Duration((d-far)/8000) * time.Second; jump > lookEvery {
					t = t.Add(jump - lookEvery)
				}
				continue
			}
			sines := make([]float64, len(spots))
			for i, q := range spots {
				d := pos.Sub(q.ecef)
				sines[i] = d.Dot(q.up) / d.Norm()
			}
			if twice != nil {
				for i := range spots {
					// The middle one of three looks was the highest: a parabola gives the moment.
					a, b, c := twice[i], before[i], sines[i]
					if b < a || b <= c || b < math.Cos((s.MaxAngle+1)*geo.Deg) {
						continue
					}
					at := t.Add(-lookEvery + time.Duration(0.5*(a-c)/(a-2*b+c)*float64(lookEvery)))
					if x, ok := p.window(s, p.needs[i], spots[i].ecef, at, now); ok && x.from.After(from) {
						out = append(out, x)
					}
				}
			}
			twice, before = before, sines
		}
	}
	return out
}

// window finds when during a pass the geometry holds, and how good it is.
func (p *planner) window(s *sat, n *need, ecef geo.Vec3, best, now time.Time) (access, bool) {
	incidence := func(t time.Time) float64 {
		pos, _ := s.At(t)
		el, _, _ := space.Elevation(ecef, pos)
		return 90 - el
	}
	a := access{need: n, sat: s, best: best, from: best, to: best}
	i0 := incidence(best)
	a.el = (90 - i0) * geo.Deg
	if i0 > s.MaxAngle-0.3 || i0 < s.MinAngle+0.3 {
		return a, false
	}
	most := 60 * time.Second
	if s.kind == sar {
		most = 5 * time.Second // the beam looks to the side, with little squint
	}
	const every = 5 * time.Second
	for d := every; d <= most && incidence(best.Add(d)) < s.MaxAngle; d += every {
		a.to = best.Add(d)
	}
	for d := every; d <= most && incidence(best.Add(-d)) < s.MaxAngle; d += every {
		a.from = best.Add(-d)
	}
	if s.kind == sar {
		a.quality = 0.8
		return a, true
	}
	sun, _ := space.Sun(n.site.Lon, n.site.Lat, best)
	if sun < 12 {
		return a, false
	}
	a.cloud = p.forecast(n.site, best, now)
	if a.cloud > p.cfg.MaxCloud {
		return a, false
	}
	a.quality = (1 - 0.5*i0/s.MaxAngle) * min(1, 0.6+sun/60) * math.Pow(1-a.cloud, 1.5)
	return a, true
}

// forecast is the cloud share that is expected at a place: the truth with an
// error that grows with how far ahead it is, and that changes from one forecast
// to the next. About 0.1 a few hours ahead and 0.25 a day ahead, as limited-area
// models have it.
func (p *planner) forecast(st *world.Site, at, now time.Time) float64 {
	noise := func(what string, k int64) float64 {
		h := fnv.New64a()
		fmt.Fprint(h, what, st.ID, k)
		return rand.New(rand.NewPCG(p.env.Seed, h.Sum64())).NormFloat64()
	}
	lead := math.Sqrt(max(0, at.Sub(now).Hours()) / 24)
	slot := at.Unix() / (3 * 3600)
	e := lead * (0.22*noise("lasting", slot) + 0.12*noise("changing", slot<<20|now.Unix()/3600%(1<<20)))
	return max(0, min(1, p.env.World.Weather(st.Lon, st.Lat, at).Cloud+0.04*noise("small", slot)+e))
}

// worth says how much an image at a time would add for a place, given those
// taken and those chosen already.
func (p *planner) worth(a *access, chosen []*task, now time.Time) (value float64, prio int, adHoc *request) {
	prio = a.need.prio
	rev := a.need.revisit.Hours()
	if a.best.After(a.need.hotFrom) && a.best.Before(a.need.hotTo) {
		prio, rev = max(1, prio-1), rev*0.6
	}
	// How well other images near that time serve already. One of the other kind
	// shows other things, so it counts for less.
	covered := 0.0
	near := func(at time.Time, kind string) {
		x := math.Exp(-math.Abs(a.best.Sub(at).Hours()) / rev)
		if kind != a.sat.kind {
			x *= 0.55
		}
		covered = max(covered, x)
	}
	for _, m := range a.need.taken {
		near(m.at, m.kind)
	}
	for _, t := range chosen {
		if t.need == a.need {
			near(t.at, t.sat.kind)
		}
	}
	value = (1 - covered) * a.quality * (1.3 - 0.15*float64(prio))
	for _, r := range p.requests {
		if r.need == a.need && !r.done && !r.made.After(now) && a.best.Before(r.deadline) {
			served := false
			for _, t := range chosen {
				served = served || t.need == a.need && t.adHoc
			}
			if !served {
				return 3 + a.quality - a.best.Sub(now).Hours()/24, 1, r
			}
		}
	}
	return value, prio, nil
}

// leastWorth is the value below which an image is not worth its cost.
const leastWorth = 0.18

// replan makes the plan anew and gives the tasks that differ from what was published.
func (p *planner) replan(now time.Time) (changed []*task) {
	free := now.Add(freeze)
	var chosen, old []*task
	for _, t := range p.tasks {
		if t.at.Before(free) {
			chosen = append(chosen, t)
		} else {
			old = append(old, t)
		}
	}
	for _, r := range p.requests {
		for _, m := range r.need.taken {
			r.done = r.done || m.at.After(r.made)
		}
	}
	all := p.accesses(now, free, now.Add(p.cfg.Horizon))
	type option struct {
		access
		was   *task // that this pass has in the published plan
		value float64
		stale bool // value may be too high by now
	}
	options := make([]*option, len(all))
	value := func(o *option) {
		o.value, _, _ = p.worth(&o.access, chosen, now)
		if o.was != nil {
			o.value *= 1.6 // changing a plan has a cost too
		}
		o.stale = false
	}
	for i, a := range all {
		o := &option{access: a}
		for _, t := range old {
			if t.need == a.need && t.sat == a.sat && t.at.Sub(a.best).Abs() < 5*time.Minute {
				o.was = t
			}
		}
		value(o)
		options[i] = o
	}
	for len(options) > 0 {
		var best *option
		for _, o := range options {
			if o.stale && (best == nil || o.value > best.value) {
				value(o)
			}
			if best == nil || o.value > best.value {
				best = o
			}
		}
		if best.value < leastWorth {
			break
		}
		options = slices.DeleteFunc(options, func(o *option) bool { return o == best })
		at, ok := p.fit(&best.access, best.was, chosen)
		if !ok {
			continue
		}
		_, prio, req := p.worth(&best.access, chosen, now)
		t := best.was
		if t == nil {
			p.number++
			t = &task{id: p.number, need: best.need, sat: best.sat, aim: best.need.aims[best.need.next%len(best.need.aims)]}
			best.need.next++
			p.fill(t, best.access, at, prio, req != nil, now)
			changed = append(changed, t)
		} else {
			old = slices.DeleteFunc(old, func(o *task) bool { return o == t })
			// fit keeps the time if it still can.
			if !t.at.Equal(at) || t.prio != prio {
				p.fill(t, best.access, at, prio, t.adHoc || req != nil, now)
				changed = append(changed, t)
			}
		}
		chosen = append(chosen, t)
		for _, o := range options {
			o.stale = o.stale || o.need == t.need
		}
	}
	// What is left of the old plan has lost its place: clouds, or something better.
	for _, t := range old {
		t.wire.Status, t.wire.Version, t.wire.Updated = "cancelled", t.wire.Version+1, now
		changed = append(changed, t)
	}
	slices.SortStableFunc(chosen, func(a, b *task) int { return cmp.Or(a.at.Compare(b.at), a.id-b.id) })
	p.tasks = chosen
	return changed
}

// fit finds a moment in a window at which the satellite is free and has had time
// to turn, as close to the best one as possible.
func (p *planner) fit(a *access, was *task, chosen []*task) (time.Time, bool) {
	ecef := geo.ToECEF(a.need.site.Lon, a.need.site.Lat, 0)
	orbit := 0
	free := func(at time.Time) bool {
		pos, _ := a.sat.At(at)
		los := ecef.Sub(pos)
		for _, t := range chosen {
			gap := t.at.Sub(at).Abs()
			if t.sat != a.sat || gap > 5*time.Minute {
				continue
			}
			q, _ := t.sat.At(t.at)
			l := geo.ToECEF(t.need.site.Lon, t.need.site.Lat, 0).Sub(q)
			angle := math.Acos(max(-1, min(1, los.Dot(l)/(los.Norm()*l.Norm())))) / geo.Deg
			if gap.Seconds() < a.sat.Settle+3+angle/a.sat.SlewRate {
				return false
			}
		}
		return true
	}
	for _, t := range chosen {
		if t.sat == a.sat && t.at.Sub(a.best).Abs() < 45*time.Minute {
			orbit++
		}
	}
	if orbit >= a.sat.PassLimit {
		return a.best, false
	}
	if was != nil && was.at.After(a.from) && was.at.Before(a.to) && free(was.at) {
		return was.at, true
	}
	for d := time.Duration(0); ; d += 2 * time.Second {
		early, late := !a.best.Add(-d).Before(a.from), !a.best.Add(d).After(a.to)
		switch {
		case !early && !late:
			return a.best, false
		case early && free(a.best.Add(-d)):
			return a.best.Add(-d), true
		case late && free(a.best.Add(d)):
			return a.best.Add(d), true
		}
	}
}

// fill writes what is decided into the task and makes its next version.
func (p *planner) fill(t *task, a access, at time.Time, prio int, adHoc bool, now time.Time) {
	t.at, t.from, t.to, t.prio, t.adHoc = at.Truncate(time.Millisecond), a.from, a.to, prio, adHoc
	st := t.need.site
	pos, vel := t.sat.At(t.at)
	f := t.frame(lookAt(geo.ToECEF(st.Lon, st.Lat, st.Alt), pos, vel))
	c := f.corners([2]float64{})
	name := PlaceName(st) + ", " + map[string]string{optical: "optical", sar: "SAR"}[t.sat.kind]
	if adHoc {
		name += ", ad hoc"
	}
	// The satellite may take it a little earlier or later than planned.
	start, end := t.at.Add(-15*time.Second), t.at.Add(15*time.Second)
	if start.Before(a.from) {
		start = a.from
	}
	if end.After(a.to) {
		end = a.to
	}
	t.wire = wire.Task{ID: fmt.Sprintf("task-%06d", t.id), Name: name, Polygon: [][2]float64{c[0], c[1], c[2], c[3]},
		Start: start.Truncate(time.Second), End: end.Truncate(time.Second).Add(time.Second), Satellite: t.sat.Name, Priority: prio,
		Status: "planned", Version: t.wire.Version + 1, Updated: now}
}
