package mti

import (
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

const (
	ground = iota
	maritime
	air
)

var modeNames = [3]string{"ground", "maritime", "air"}

// cell is a piece of the region that one dwell covers.
type cell struct {
	lon, lat, alt float64
	pos           geo.Vec3
	up            geo.Vec3
	size          float64 // metres across
	relief        float64 // m, spread of the heights
	land          float64 // share
	boost         float64
	// last is when each mode looked, in seconds since the start. A mode that has
	// no business here never looks.
	last [3]float64
	use  [3]bool
}

// makeCells divides the region. rnd spreads the first looks.
func makeCells(env hifi.Env, cfg *Config) []cell {
	box := geo.Box{Lon0: world.West, Lon1: world.East, Lat0: world.South, Lat1: world.North}
	if len(cfg.Region) > 0 {
		box = geo.NoBox()
		for _, p := range cfg.Region {
			box.Add(p[0], p[1])
		}
	}
	rnd := env.Rand("mti cells")
	var out []cell
	rows := int(math.Ceil((box.Lat1 - box.Lat0) / cfg.CellDeg))
	dlat := (box.Lat1 - box.Lat0) / float64(rows)
	for j := range rows {
		lat := box.Lat0 + (float64(j)+0.5)*dlat
		cols := int(math.Ceil((box.Lon1 - box.Lon0) * math.Cos(lat*geo.Deg) / cfg.CellDeg))
		dlon := (box.Lon1 - box.Lon0) / float64(cols)
		for i := range cols {
			lon := box.Lon0 + (float64(i)+0.5)*dlon
			if len(cfg.Region) > 0 && !inside(cfg.Region, lon, lat) {
				continue
			}
			c := cell{lon: lon, lat: lat, boost: 1, size: dlat * geo.Deg * geo.A}
			const n = 6
			var sum, sq float64
			for k := range n * n {
				x, y := lon+(float64(k%n)+0.5-n/2)*dlon/n, lat+(float64(k/n)+0.5-n/2)*dlat/n
				h := world.Height(x, y)
				sum, sq = sum+h, sq+h*h
				if !world.IsWater(x, y) {
					c.land += 1.0 / (n * n)
				}
			}
			c.alt = sum / (n * n)
			c.relief = math.Sqrt(max(0, sq/(n*n)-c.alt*c.alt))
			c.pos, c.up = geo.ToECEF(lon, lat, c.alt), geo.Vec3(geo.ENU(lon, lat)[2])
			for _, s := range env.World.Sites() {
				if geo.Distance(lon, lat, s.Lon, s.Lat) < c.size*0.7+s.Radius {
					c.boost = max(c.boost, cfg.SiteBoost)
				}
			}
			for _, a := range cfg.Areas {
				if geo.Distance(lon, lat, a.Lon, a.Lat) < a.Radius*1000 {
					c.boost = max(c.boost, a.Boost)
				}
			}
			c.use = [3]bool{c.land > 0, c.land < 1, true}
			for m, mode := range [3]*Mode{&cfg.Ground, &cfg.Maritime, &cfg.Air} {
				c.last[m] = -rnd.Float64() * 1.5 * mode.Goal
			}
			out = append(out, c)
		}
	}
	return out
}

func inside(poly [][2]float64, x, y float64) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a[1] > y) != (b[1] > y) && x < (b[0]-a[0])*(y-a[1])/(b[1]-a[1])+a[0] {
			in = !in
		}
	}
	return in
}

// view is a cell as one satellite sees it now.
type view struct {
	cell       int
	dist, u, w float64
	grazing    float64
	credit     [3]float64 // how much a look counts, 0 to 1
}

// views lists the cells within the field of regard.
func (s *System) views(f *frame, out []view) []view {
	// Most satellites are far away; this spares looking at each cell.
	h := f.pos.Norm() - s.centre.Norm()
	if far := math.Sqrt(2*geo.A*max(h, 0) + h*h); f.pos.Sub(s.centre).Norm() > far+s.radius {
		return out
	}
	sinMin, sinMax := math.Sin(s.cfg.MinGrazing*geo.Deg), math.Sin(s.cfg.MaxGrazing*geo.Deg)
	uMax := math.Sin(s.cfg.MaxSquint * geo.Deg)
	for i := range s.cells {
		c := &s.cells[i]
		d := f.pos.Sub(c.pos)
		dist := d.Norm()
		sg := d.Dot(c.up) / dist
		if sg < sinMin || sg > sinMax {
			continue
		}
		_, u, w := f.look(c.pos)
		if math.Abs(u) > uMax*math.Sqrt(1-sg*sg) { // u is the sine of the squint times the cosine of grazing
			continue
		}
		v := view{cell: i, dist: dist, u: u, w: w, grazing: math.Asin(sg) / geo.Deg}
		for m := range s.modes {
			gain, _, _ := s.budget(m, c.size, dist, u, w, sg)
			v.credit[m] = min(1, gain*s.enough[m])
		}
		out = append(out, v)
	}
	return out
}

// job is one possible dwell.
type job struct {
	v     view
	mode  int
	score float64
}

// plan orders the most overdue dwells for one satellite, the first one first.
func (s *System) plan(views []view, t float64) []job {
	s.jobs = s.jobs[:0]
	const keep = 48
	least := 0.0
	for _, v := range views {
		c := &s.cells[v.cell]
		for m := range s.modes {
			if !c.use[m] {
				continue
			}
			mode := s.modes[m]
			late := (t - c.last[m]) * c.boost / mode.Goal
			score := late * v.credit[m]
			if late < mode.Rest || score <= least {
				continue
			}
			s.jobs = append(s.jobs, job{v, m, score})
			if len(s.jobs) >= 4*keep { // keep only the best, to save time
				s.sortJobs()
				s.jobs = s.jobs[:keep]
				least = s.jobs[keep-1].score
			}
		}
	}
	s.sortJobs()
	return s.jobs
}

func (s *System) sortJobs() {
	slices.SortStableFunc(s.jobs, func(a, b job) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
}
