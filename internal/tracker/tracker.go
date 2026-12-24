// Package tracker is the prototype's stand-in for the real tracker: a constant
// velocity Kalman filter for each object with nearest-match association. It
// sees measurements only, never the truth.
package tracker

import (
	"fmt"
	"math"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type Config struct {
	ReportSeconds  int       `yaml:"report_seconds"`  // how often every track is reported; new ones do not wait for it
	ProjectMinutes []float64 `yaml:"project_minutes"` // look-ahead of each projected state
	ConfirmHits    int       `yaml:"confirm_hits"`
	Prefix         string    `yaml:"prefix"` // keeps ids unique across runs
}

func Defaults() Config {
	return Config{ReportSeconds: 120, ProjectMinutes: []float64{5, 10, 15, 20, 25, 30, 40, 45, 50, 60}, ConfirmHits: 5}
}

// params are per domain. Process noise is a continuous white acceleration.
type params struct {
	q, qUp   float64 // horizontal and vertical noise density, m²/s³
	maxSpeed float64 // m/s, one sigma of the starting velocity
	coast    float64 // seconds a confirmed track lives without a measurement
	maxSigma float64 // metres of horizontal uncertainty before it is dropped
}

var domains = [4]params{
	wire.Unknown:  {1, 0.01, 50, 600, 10e3},
	wire.Ground:   {1.2, 0.005, 14, 1500, 8e3},
	wire.Maritime: {0.02, 0.0005, 8, 2400, 8e3},
	wire.Air:      {6, 1.5, 150, 600, 20e3},
}

type mat6 [6][6]float64

// track state is geodetic position, local ENU velocity and a covariance in the
// local ENU frame ordered e, n, u, ve, vn, vu.
type track struct {
	id            int
	kind          wire.Kind
	t             float64 // seconds
	lon, lat, alt float64
	v             [3]float64
	p             mat6
	hits          int
	born, last    float64
	confirmed     bool
	reported      bool
	dead          bool
	cell          cellKey
}

type cellKey struct {
	kind wire.Kind
	x, y int16
}

const cellDeg = 0.5

func keyOf(k wire.Kind, lon, lat float64) cellKey {
	return cellKey{k, int16(math.Floor((lon + 180) / cellDeg)), int16(math.Floor(lat / cellDeg))}
}

// Tracker consumes measurements in time order.
type Tracker struct {
	cfg    Config
	tracks []*track
	grid   map[cellKey][]*track
	next   int
	report float64 // when to report new tracks next
	all    float64 // when to report all of them next
	sweep  float64
}

// newEvery is how many seconds a new track waits for its first report at most.
const newEvery = 5

func New(cfg Config) *Tracker {
	return &Tracker{cfg: cfg, grid: map[cellKey][]*track{}}
}

func (tr *Tracker) Count() (confirmed, all int) {
	for _, t := range tr.tracks {
		if t.confirmed {
			confirmed++
		}
	}
	return confirmed, len(tr.tracks)
}

// Process folds in measurements sorted by time and returns the reports that
// fell due. until is the time (ms) up to which the input is now complete.
func (tr *Tracker) Process(ms []wire.Measurement, until int64) []wire.Track {
	every := float64(tr.cfg.ReportSeconds)
	step := min(newEvery, every)
	var out []wire.Track
	if tr.report == 0 {
		first := float64(until) / 1000
		if len(ms) > 0 {
			first = float64(ms[0].T) / 1000
		}
		tr.report, tr.all = math.Ceil(first/step)*step, math.Ceil(first/every)*every
	}
	i := 0
	for end := float64(until) / 1000; tr.report <= end; tr.report += step {
		for ; i < len(ms) && float64(ms[i].T)/1000 <= tr.report; i++ {
			tr.update(&ms[i])
		}
		out = append(out, tr.reports(tr.report, tr.report < tr.all)...)
		if tr.report >= tr.all {
			tr.all += every
		}
	}
	for ; i < len(ms); i++ {
		tr.update(&ms[i])
	}
	return out
}

func (tr *Tracker) update(m *wire.Measurement) {
	t := float64(m.T) / 1000
	if t >= tr.sweep {
		tr.prune(t)
		tr.sweep = t + 5
	}
	k := keyOf(m.Kind, m.Lon, m.Lat)
	var best *track
	bestCost := math.Inf(1)
	rot := geo.ENU(m.Lon, m.Lat)
	var c64 geo.Cov3
	for i, v := range m.Cov {
		c64[i] = float64(v)
	}
	r := c64.Rotate(&rot)
	cosLat := math.Max(0.05, math.Cos(m.Lat*geo.Deg))
	for dx := int16(-1); dx <= 1; dx++ {
		// Skip neighbour columns that are out of reach.
		if off := m.Lon + 180 - float64(k.x)*cellDeg; (dx == -1 && off > 0.25/cosLat) || (dx == 1 && cellDeg-off > 0.25/cosLat) {
			continue
		}
		for dy := int16(-1); dy <= 1; dy++ {
			if off := m.Lat - float64(k.y)*cellDeg; (dy == -1 && off > 0.25) || (dy == 1 && cellDeg-off > 0.25) {
				continue
			}
			nk := cellKey{k.kind, int16((int(k.x) + int(dx) + 720) % 720), k.y + dy}
			for _, c := range tr.grid[nk] {
				d, logDet, ok := c.distance(m, &r, t)
				if !ok || d > 16.27 { // chi-square, 3 degrees of freedom, 99.9%
					continue
				}
				// Compare likelihoods, not distances: a vague track would
				// otherwise look close to everything and steal measurements.
				// Established tracks come before unconfirmed ones.
				cost := d + logDet
				if !c.confirmed {
					cost += 1e6
				}
				if cost < bestCost {
					best, bestCost = c, cost
				}
			}
		}
	}
	if best == nil {
		tr.start(m, &r, t)
		return
	}
	best.predict(t)
	best.correct(m, &r)
	best.hits++
	best.last = t
	if !best.confirmed && best.hits >= tr.cfg.ConfirmHits {
		best.confirmed = true
		if old := tr.resume(best); old != nil {
			best.id = old.id
			tr.drop(old)
		} else {
			tr.next++
			best.id = tr.next
		}
	}
	tr.move(best)
}

func (tr *Tracker) start(m *wire.Measurement, r *geo.Cov3, t float64) {
	d := domains[m.Kind]
	n := &track{kind: m.Kind, t: t, lon: m.Lon, lat: m.Lat, alt: float64(m.Alt), hits: 1, born: t, last: t}
	n.p[0][0], n.p[0][1], n.p[0][2] = r[0], r[1], r[2]
	n.p[1][0], n.p[1][1], n.p[1][2] = r[1], r[3], r[4]
	n.p[2][0], n.p[2][1], n.p[2][2] = r[2], r[4], r[5]
	n.p[3][3], n.p[4][4] = d.maxSpeed*d.maxSpeed, d.maxSpeed*d.maxSpeed
	n.p[5][5] = 1
	if m.Kind == wire.Air {
		n.p[5][5] = 64
	}
	n.cell = keyOf(n.kind, n.lon, n.lat)
	tr.tracks = append(tr.tracks, n)
	tr.grid[n.cell] = append(tr.grid[n.cell], n)
}

func (tr *Tracker) unlink(t *track) {
	l := tr.grid[t.cell]
	for i, o := range l {
		if o == t {
			l[i] = l[len(l)-1]
			l[len(l)-1] = nil
			if len(l) == 1 {
				delete(tr.grid, t.cell)
			} else {
				tr.grid[t.cell] = l[:len(l)-1]
			}
			return
		}
	}
}

func (tr *Tracker) move(t *track) {
	if k := keyOf(t.kind, t.lon, t.lat); k != t.cell {
		tr.unlink(t)
		t.cell = k
		tr.grid[k] = append(tr.grid[k], t)
	}
}

// resume finds a coasting track that a newly confirmed one most likely
// continues, so an object keeps its id across a gap in coverage or a sharp turn.
func (tr *Tracker) resume(n *track) *track {
	var best *track
	bestD := 13.8 // chi-square, 2 degrees of freedom, 99.9%
	for dx := -1; dx <= 1; dx++ {
		for dy := int16(-1); dy <= 1; dy++ {
			k := cellKey{n.kind, int16((int(n.cell.x) + dx + 720) % 720), n.cell.y + dy}
			for _, o := range tr.grid[k] {
				if !o.confirmed || o == n || o.last > n.born {
					continue
				}
				w := *o
				w.predict(n.t)
				e, nn := geo.Offset(w.lon, w.lat, n.lon, n.lat)
				a, b, c := w.p[0][0]+n.p[0][0], w.p[0][1]+n.p[0][1], w.p[1][1]+n.p[1][1]
				det := a*c - b*b
				if d := (e*e*c - 2*e*nn*b + nn*nn*a) / det; det > 0 && d < bestD {
					best, bestD = o, d
				}
			}
		}
	}
	return best
}

func (tr *Tracker) drop(t *track) {
	tr.unlink(t)
	t.dead = true
}

func (tr *Tracker) prune(now float64) {
	keep := tr.tracks[:0]
	for _, t := range tr.tracks {
		if t.dead {
			continue
		}
		d := domains[t.kind]
		idle := now - t.last
		drop := idle > d.coast
		if !t.confirmed {
			drop = idle > 12
		} else if idle > 10 {
			t.predict(now) // keep coasting tracks in the right grid cell
			tr.move(t)
			drop = drop || math.Sqrt(math.Max(t.p[0][0], t.p[1][1])) > d.maxSigma
		}
		if drop {
			tr.drop(t)
		} else {
			keep = append(keep, t)
		}
	}
	clear(tr.tracks[len(keep):])
	tr.tracks = keep
}

// distance is the squared Mahalanobis distance of a measurement from the track
// moved to time t, without changing the track.
func (c *track) distance(m *wire.Measurement, r *geo.Cov3, t float64) (d2, logDet float64, ok bool) {
	dt := math.Max(0, t-c.t)
	e, n := geo.Offset(c.lon, c.lat, m.Lon, m.Lat)
	e -= c.v[0] * dt
	n -= c.v[1] * dt
	u := float64(m.Alt) - c.alt - c.v[2]*dt
	q := domains[c.kind]
	s := func(i int, noise float64) float64 {
		return c.p[i][i] + 2*dt*c.p[i][i+3] + dt*dt*c.p[i+3][i+3] + noise*dt*dt*dt/3
	}
	// A cheap bound first: most candidates are far away.
	ve, vn := s(0, q.q)+r[0], s(1, q.q)+r[3]
	if e*e > 17*ve || n*n > 17*vn {
		return 0, 0, false
	}
	x := func(i, j int) float64 {
		return c.p[i][j] + dt*(c.p[i][j+3]+c.p[i+3][j]) + dt*dt*c.p[i+3][j+3]
	}
	inv, det, ok := invert(ve, x(0, 1)+r[1], x(0, 2)+r[2], vn, x(1, 2)+r[4], s(2, q.qUp)+r[5])
	if !ok {
		return 0, 0, false
	}
	return e*(inv[0]*e+inv[1]*n+inv[2]*u) + n*(inv[1]*e+inv[3]*n+inv[4]*u) + u*(inv[2]*e+inv[4]*n+inv[5]*u), math.Log(det), true
}

func invert(a, b, c, d, e, f float64) ([6]float64, float64, bool) {
	A, B, C := d*f-e*e, c*e-b*f, b*e-c*d
	det := a*A + b*B + c*C
	if det <= 0 {
		return [6]float64{}, 0, false
	}
	k := 1 / det
	return [6]float64{A * k, B * k, C * k, (a*f - c*c) * k, (b*c - a*e) * k, (a*d - b*b) * k}, det, true
}

// predict moves the track to time t. The mean follows a great circle at
// constant speed; the covariance grows in the local frame, turned to match.
func (c *track) predict(t float64) {
	dt := t - c.t
	if dt <= 0 {
		return
	}
	c.t = t
	speed := math.Hypot(c.v[0], c.v[1])
	if speed*dt < 2000 {
		e, n := c.v[0]*dt, c.v[1]*dt
		lon, lat := geo.Step(c.lon, c.lat, e, n)
		c.turn(geo.WrapLon(lon-c.lon) * geo.Deg * math.Sin((lat+c.lat)/2*geo.Deg))
		c.lon, c.lat = lon, lat
	} else {
		b := math.Atan2(c.v[0], c.v[1])
		lon, lat, b2 := geo.GreatCircle(c.lon, c.lat, b, speed*dt)
		c.turn(b2 - b)
		c.lon, c.lat = lon, lat
	}
	// Vertical motion is held only briefly: nothing climbs for an hour.
	const hold = 60
	decay := math.Exp(-dt / hold)
	c.alt = math.Max(-100, c.alt+c.v[2]*hold*(1-decay))
	c.v[2] *= decay

	q := domains[c.kind]
	f := &c.p
	for i := 0; i < 3; i++ { // rows: x += dt·v
		for j := 0; j < 6; j++ {
			f[i][j] += dt * f[i+3][j]
		}
	}
	for i := 0; i < 6; i++ { // columns
		for j := 0; j < 3; j++ {
			f[i][j] += dt * f[i][j+3]
		}
	}
	for i := 0; i < 3; i++ {
		n := q.q
		if i == 2 {
			n = q.qUp
		}
		f[i][i] += n * dt * dt * dt / 3
		f[i][i+3] += n * dt * dt / 2
		f[i+3][i] += n * dt * dt / 2
		f[i+3][i+3] += n * dt
	}
	// Real objects have a top speed, so velocity uncertainty saturates.
	for i := 3; i < 6; i++ {
		lim := q.maxSpeed * q.maxSpeed
		if i == 5 {
			lim = 100
		}
		if f[i][i] > lim {
			s := math.Sqrt(lim / f[i][i])
			for j := 0; j < 6; j++ {
				f[i][j] *= s
				f[j][i] *= s
			}
		}
	}
}

// turn rotates velocity and covariance clockwise by a (the meridians converge).
func (c *track) turn(a float64) {
	if math.Abs(a) < 1e-6 {
		return
	}
	s, k := math.Sincos(a)
	c.v[0], c.v[1] = c.v[0]*k+c.v[1]*s, c.v[1]*k-c.v[0]*s
	for _, i := range [2]int{0, 3} {
		for j := 0; j < 6; j++ {
			x, y := c.p[i][j], c.p[i+1][j]
			c.p[i][j], c.p[i+1][j] = x*k+y*s, y*k-x*s
		}
		for j := 0; j < 6; j++ {
			x, y := c.p[j][i], c.p[j][i+1]
			c.p[j][i], c.p[j][i+1] = x*k+y*s, y*k-x*s
		}
	}
}

func (c *track) correct(m *wire.Measurement, r *geo.Cov3) {
	e, n := geo.Offset(c.lon, c.lat, m.Lon, m.Lat)
	z := [3]float64{e, n, float64(m.Alt) - c.alt}
	p := &c.p
	inv, _, ok := invert(p[0][0]+r[0], p[0][1]+r[1], p[0][2]+r[2], p[1][1]+r[3], p[1][2]+r[4], p[2][2]+r[5])
	if !ok {
		return
	}
	si := [3][3]float64{{inv[0], inv[1], inv[2]}, {inv[1], inv[3], inv[4]}, {inv[2], inv[4], inv[5]}}
	var g [6][3]float64
	for i := 0; i < 6; i++ {
		for j := 0; j < 3; j++ {
			g[i][j] = p[i][0]*si[0][j] + p[i][1]*si[1][j] + p[i][2]*si[2][j]
		}
	}
	var dx [6]float64
	for i := range dx {
		dx[i] = g[i][0]*z[0] + g[i][1]*z[1] + g[i][2]*z[2]
	}
	h := *p
	for i := 0; i < 6; i++ {
		for j := i; j < 6; j++ {
			v := h[i][j] - (g[i][0]*h[0][j] + g[i][1]*h[1][j] + g[i][2]*h[2][j])
			p[i][j], p[j][i] = v, v
		}
	}
	c.lon, c.lat = geo.Step(c.lon, c.lat, dx[0], dx[1])
	c.alt += dx[2]
	for i := 0; i < 3; i++ {
		c.v[i] += dx[3+i]
	}
}

func (tr *Tracker) reports(t float64, onlyNew bool) []wire.Track {
	var out []wire.Track
	for _, c := range tr.tracks {
		if !c.confirmed || c.dead || onlyNew && c.reported {
			continue
		}
		c.reported = true
		w := *c
		w.predict(t)
		r := wire.Track{ID: fmt.Sprintf("%sT%06d", tr.cfg.Prefix, c.id), Issued: int64(t * 1000), Kind: c.kind, State: w.state()}
		r.Projected = make([]wire.State, 0, len(tr.cfg.ProjectMinutes))
		for _, m := range tr.cfg.ProjectMinutes {
			w.predict(t + m*60)
			r.Projected = append(r.Projected, w.state())
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// state converts to the wire form, with Earth-fixed velocity and covariance.
func (c *track) state() wire.State {
	s := wire.State{T: int64(math.Round(c.t * 1000)), Lon: c.lon, Lat: c.lat, Alt: float32(c.alt)}
	toENU := geo.ENU(c.lon, c.lat)
	r := geo.Transpose(toENU)
	v := geo.Vec3(c.v).Mul(&r)
	s.Vel = [3]float32{float32(v[0]), float32(v[1]), float32(v[2])}
	block := func(a, b int) (o [3][3]float64) {
		var t [3][3]float64
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				t[i][j] = r[i][0]*c.p[a][b+j] + r[i][1]*c.p[a+1][b+j] + r[i][2]*c.p[a+2][b+j]
			}
		}
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				o[i][j] = t[i][0]*r[j][0] + t[i][1]*r[j][1] + t[i][2]*r[j][2]
			}
		}
		return
	}
	pp, pv, vv := block(0, 0), block(0, 3), block(3, 3)
	k := 0
	for i := 0; i < 6; i++ {
		for j := i; j < 6; j++ {
			var x float64
			switch {
			case j < 3:
				x = pp[i][j]
			case i < 3:
				x = pv[i][j-3]
			default:
				x = vv[i-3][j-3]
			}
			s.Cov[k] = float32(x)
			k++
		}
	}
	return s
}
