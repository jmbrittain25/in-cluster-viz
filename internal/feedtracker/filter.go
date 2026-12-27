package feedtracker

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// The filter is an interacting multiple model estimator with two motion models,
// calm and agile (Blom and Bar-Shalom 1988; Bar-Shalom, Li and Kirubarajan,
// "Estimation with Applications to Tracking and Navigation", 2001, ch. 11.6).
// In both the velocity is an Ornstein-Uhlenbeck process: it wanders about zero
// with a standard deviation sigma and forgets itself in tau seconds. Over times
// much shorter than tau that is the usual nearly constant velocity model with
// noise density 2 sigma²/tau; over long gaps the speed stays possible, which a
// constant velocity model does not promise.

// mat6 is a covariance ordered e, n, u, ve, vn, vu in local axes.
type mat6 [6][6]float64

// motion is one model in one domain.
type motion struct {
	sigma, tau   float64 // horizontal, m/s and s
	sigmaU, tauU float64 // vertical
}

// dynamics of a domain.
type dynamics struct {
	model   [2]motion // calm, agile
	agile   float64   // share of time spent agile
	switchS float64   // seconds after which the model is as good as forgotten
	vmax    float64   // m/s, for a first rough gate
	start   float64   // m/s, one sigma of an unknown velocity on each axis
	terrain float64   // m²/s of wander in altitude for things that follow the ground
}

// Things on the surface climb too: roads by a few percent, and ships heave with
// the waves by some tenths of a metre a second.
var domains = [4]dynamics{
	wire.Ground:   {[2]motion{{14, 900, 0.7, 30}, {12, 90, 0.7, 30}}, 0.35, 180, 45, 13, 2},
	wire.Maritime: {[2]motion{{6, 180e3, 0.3, 3}, {6, 1200, 0.3, 3}}, 0.15, 1200, 32, 7, 0},
	wire.Air:      {[2]motion{{200, 1.5e6, 1.5, 600}, {130, 250, 7, 100}}, 0.2, 200, 450, 140, 0},
}

// gauss is one Gaussian over position and velocity.
type gauss struct {
	lon, lat, alt float64
	v             [3]float64 // east, north, up
	p             mat6
}

// estimate is the whole belief about one object at one time.
type estimate struct {
	t      float64 // seconds since 1970
	m      [2]gauss
	mu     [2]float64
	domain [4]float64 // probability of ground, maritime and air, by wire.Kind
}

func (e *estimate) kind() wire.Kind {
	k := wire.Ground
	for _, o := range [2]wire.Kind{wire.Maritime, wire.Air} {
		if e.domain[o] > e.domain[k] {
			k = o
		}
	}
	return k
}

// ou gives the terms of an Ornstein-Uhlenbeck step: x += a v, v *= f, and the
// noise that it adds. A step back in time has the same statistics.
func ou(sigma, tau, dt float64) (a, f, qxx, qxv, qvv float64) {
	s := math.Abs(dt) / tau
	f = math.Exp(-s)
	a = tau * -math.Expm1(-s)
	v := sigma * sigma
	if s < 1e-3 { // the exact terms cancel
		qxx = 2 * v * tau * tau * s * s * s / 3
	} else {
		qxx = v * tau * tau * (2*s - 3 + 4*f - f*f)
	}
	qxv, qvv = v*a*a/tau, -v*math.Expm1(-2*s)
	if dt < 0 {
		a, qxv = -a, -qxv
	}
	return
}

func (g *gauss) predict(m *motion, terrain, dt float64) {
	if dt == 0 {
		return
	}
	a, f, qxx, qxv, qvv := ou(m.sigma, m.tau, dt)
	b, h, uxx, uxv, uvv := ou(m.sigmaU, m.tauU, dt)
	de, dn := a*g.v[0], a*g.v[1]
	lon, lat := g.lon, g.lat
	if d := math.Hypot(de, dn); d < 2000 {
		g.lon, g.lat = geo.Step(lon, lat, de, dn)
	} else {
		g.lon, g.lat, _ = geo.GreatCircle(lon, lat, math.Atan2(de, dn), d)
	}
	g.alt += b * g.v[2]
	A := [3]float64{a, a, b}
	B := [3]float64{f, f, h}
	p := &g.p
	for i := range 3 { // P = F P Fᵀ, rows and then columns
		for j := range 6 {
			p[i][j] += A[i] * p[i+3][j]
			p[i+3][j] *= B[i]
		}
	}
	for j := range 3 {
		for i := range 6 {
			p[i][j] += A[j] * p[i][j+3]
			p[i][j+3] *= B[j]
		}
	}
	for i := range 3 {
		x, c, v := qxx, qxv, qvv
		if i == 2 {
			x, c, v = uxx+terrain*math.Abs(dt), uxv, uvv
		}
		p[i][i] += x
		p[i][i+3] += c
		p[i+3][i] += c
		p[i+3][i+3] += v
		g.v[i] *= B[i]
	}
	// The local axes turn with the meridians.
	g.turn(geo.WrapLon(g.lon-lon) * geo.Deg * math.Sin((lat+g.lat)/2*geo.Deg))
}

// turn rotates velocity and covariance clockwise by a.
func (g *gauss) turn(a float64) {
	if math.Abs(a) < 1e-6 {
		return
	}
	s, k := math.Sincos(a)
	g.v[0], g.v[1] = g.v[0]*k+g.v[1]*s, g.v[1]*k-g.v[0]*s
	for _, i := range [2]int{0, 3} {
		for j := range 6 {
			x, y := g.p[i][j], g.p[i+1][j]
			g.p[i][j], g.p[i+1][j] = x*k+y*s, y*k-x*s
		}
		for j := range 6 {
			x, y := g.p[j][i], g.p[j][i+1]
			g.p[j][i], g.p[j][i+1] = x*k+y*s, y*k-x*s
		}
	}
}

// mix is the Gaussian with the mean and covariance of a weighted sum of two.
func mix(a, b *gauss, wa, wb float64) gauss {
	if wa+wb <= 0 {
		return *a
	}
	k := wb / (wa + wb)
	o := *a
	e, n := geo.Offset(a.lon, a.lat, b.lon, b.lat)
	d := [6]float64{e, n, b.alt - a.alt, b.v[0] - a.v[0], b.v[1] - a.v[1], b.v[2] - a.v[2]}
	o.lon, o.lat = geo.Step(a.lon, a.lat, k*e, k*n)
	o.alt += k * d[2]
	for i := range 6 {
		if i >= 3 {
			o.v[i-3] += k * d[i]
		}
		for j := range 6 {
			o.p[i][j] = (1-k)*a.p[i][j] + k*b.p[i][j] + k*(1-k)*d[i]*d[j]
		}
	}
	return o
}

func (e *estimate) merged() gauss { return mix(&e.m[0], &e.m[1], e.mu[0], e.mu[1]) }

// predict moves the belief to time t, forwards or back, as a thing of kind k.
func (e *estimate) predict(k wire.Kind, t float64) {
	dt := t - e.t
	e.t = t
	if dt == 0 {
		return
	}
	d := &domains[k]
	// Mixing: how likely the model changed since the last measurement.
	c := -math.Expm1(-math.Abs(dt) / d.switchS)
	toAgile, toCalm := c*d.agile, c*(1-d.agile)
	w00, w10 := e.mu[0]*(1-toAgile), e.mu[1]*toCalm
	w01, w11 := e.mu[0]*toAgile, e.mu[1]*(1-toCalm)
	m0, m1 := mix(&e.m[0], &e.m[1], w00, w10), mix(&e.m[0], &e.m[1], w01, w11)
	e.m[0], e.m[1] = m0, m1
	e.mu[0], e.mu[1] = w00+w10, w01+w11
	for i := range e.m {
		m := d.model[i]
		if k == wire.Air && i == 1 {
			// What changes the velocity is turning, which goes with speed.
			m.sigma *= min(max(math.Hypot(e.m[i].v[0], e.m[i].v[1])/200, 0.3), 1.2)
		}
		e.m[i].predict(&m, d.terrain, dt)
	}
	// Few things change domain: about one in a day of tracking.
	s := -math.Expm1(-math.Abs(dt)/86400) / 3
	for _, k := range kinds {
		e.domain[k] += s * (1 - 3*e.domain[k])
	}
}

var kinds = [3]wire.Kind{wire.Ground, wire.Maritime, wire.Air}

// row is one scalar measurement: h·x = z, with unit variance. z is relative to
// the position lon, lat of the observation.
type row struct {
	h [6]float64
	z float64
}

// observation is what the filter needs of one file, kept for filtering again.
type observation struct {
	t        float64
	kind     wire.Kind  // what it most likely is
	is       [4]float64 // likelihood of each domain; all alike if unknown
	lon, lat float64
	alt      float64
	rows     [6]row
	n        int
	ee, nn   float64 // variances of the place
	norm     float64 // log of the density lost by scaling the rows
}

// place adds the position with its local covariance. Surface objects are
// measured along the surface; their altitude is a measurement of its own.
func (o *observation) place(c geo.Cov3) {
	ee, en, eu, nn, nu, uu := c[0]+1, c[1], c[2], c[3]+1, c[4], c[5]+1
	if o.kind != wire.Air {
		eu, nu = 0, 0
		if o.kind == wire.Maritime {
			o.alt, uu = 0, 1
		}
	}
	// Cholesky: the rows of L⁻¹ make the errors independent with unit variance.
	o.ee, o.nn = ee, nn
	l0 := math.Sqrt(ee)
	l1 := en / l0
	l2 := math.Sqrt(math.Max(nn-l1*l1, 0.25))
	l3 := eu / l0
	l4 := (nu - l3*l1) / l2
	l5 := math.Sqrt(math.Max(uu-l3*l3-l4*l4, 0.25))
	r0 := [6]float64{1 / l0}
	r1 := [6]float64{-l1 / l0 / l2, 1 / l2}
	r2 := [6]float64{-(l3*r0[0] + l4*r1[0]) / l5, -l4 * r1[1] / l5, 1 / l5}
	for _, h := range [3][6]float64{r0, r1, r2} {
		o.rows[o.n] = row{h: h, z: h[2] * o.alt}
		o.n++
	}
	o.norm -= math.Log(l0 * l2)
	if o.kind == wire.Air {
		o.norm -= math.Log(l5)
	}
}

// velocity adds a measurement of the velocity along a direction.
func (o *observation) velocity(e, n, u, z, sigma float64) {
	o.rows[o.n] = row{h: [6]float64{0, 0, 0, e / sigma, n / sigma, u / sigma}, z: z / sigma}
	o.n++
	o.norm -= math.Log(sigma)
}

// correct applies an observation and returns the squared distance and
// the log likelihood. The altitude of things on the
// surface corrects the state but says nothing about which thing it is, except
// that a thing that flies high is not among them.
func (g *gauss) correct(o *observation, flies bool) (d2, logL float64) {
	e, n := geo.Offset(o.lon, o.lat, g.lon, g.lat)
	x := [6]float64{e, n, g.alt, g.v[0], g.v[1], g.v[2]}
	p := &g.p
	logL = o.norm
	for i := range o.n {
		r := &o.rows[i]
		var ph [6]float64
		s, nu := 1.0, r.z
		for a := range 6 {
			for b := range 6 {
				ph[a] += p[a][b] * r.h[b]
			}
		}
		for a := range 6 {
			s += r.h[a] * ph[a]
			nu -= r.h[a] * x[a]
		}
		for a := range 6 {
			k := ph[a] / s
			x[a] += k * nu
			for b := range 6 {
				p[a][b] -= k * ph[b]
			}
		}
		switch {
		case i != 2 || o.kind == wire.Air:
			d2 += nu * nu / s
			logL -= 0.5 * (nu*nu/s + math.Log(2*math.Pi*s))
		case flies: // unless it was about to land
			d2 += nu * nu / s
			logL -= 0.5 * nu * nu / s
		}
	}
	for a := range 6 {
		p[a][a] = math.Max(p[a][a], 1e-6)
		for b := range a {
			m := (p[a][b] + p[b][a]) / 2
			p[a][b], p[b][a] = m, m
		}
	}
	g.lon, g.lat = geo.Step(o.lon, o.lat, x[0], x[1])
	g.alt, g.v = x[2], [3]float64{x[3], x[4], x[5]}
	return
}

// correct updates both models and weighs them by how well they foretold o.
func (e *estimate) correct(o *observation) (d2, logL float64) {
	flies := e.kind() == wire.Air
	d0, l0 := e.m[0].correct(o, flies)
	d1, l1 := e.m[1].correct(o, flies)
	top := math.Max(l0, l1)
	a, b := e.mu[0]*math.Exp(l0-top), e.mu[1]*math.Exp(l1-top)
	logL = top + math.Log(a+b)
	e.mu[0] = min(max(a/(a+b), 1e-3), 1-1e-3)
	e.mu[1] = 1 - e.mu[0]
	// What the sensor says of the domain, and speeds that only aircraft reach.
	g := e.merged()
	speed := math.Hypot(g.v[0], g.v[1]) - 2*math.Sqrt(g.p[3][3]+g.p[4][4])
	sum := 0.0
	for _, k := range kinds {
		w := o.is[k]
		if speed > domains[k].vmax {
			w *= 1e-3
		}
		e.domain[k] = e.domain[k]*w + 1e-9
		sum += e.domain[k]
	}
	for _, k := range kinds {
		e.domain[k] /= sum
	}
	return math.Min(d0, d1), logL
}

// far spares the full comparison for what is out of reach on one axis alone.
func (e *estimate) far(o *observation) bool {
	for i := range e.m {
		g := &e.m[i]
		x, y := geo.Offset(o.lon, o.lat, g.lon, g.lat)
		if x*x < 40*(g.p[0][0]+o.ee) && y*y < 40*(g.p[1][1]+o.nn) {
			return false
		}
	}
	return true
}

// begin makes a belief from one observation.
func begin(o *observation) estimate {
	d := &domains[o.kind]
	g := gauss{lon: o.lon, lat: o.lat, alt: o.alt}
	for i := range 2 {
		g.p[i][i] = 1e10
		g.p[i+3][i+3] = d.start * d.start
	}
	g.p[2][2] = 1e8
	if o.kind == wire.Air {
		g.p[5][5] = 25
	}
	e := estimate{t: o.t, m: [2]gauss{g, g}, mu: [2]float64{1 - d.agile, d.agile}}
	for _, k := range kinds {
		e.domain[k] = 1.0 / 3
	}
	e.correct(o)
	return e
}

// dynamicsFor picks the motion model for a step from a belief to a measurement:
// that of the livelier of what the track is and what the sensor saw.
func dynamicsFor(a, b wire.Kind) wire.Kind {
	switch {
	case a == wire.Air || b == wire.Air:
		return wire.Air
	case a == wire.Ground || b == wire.Ground:
		return wire.Ground
	}
	return wire.Maritime
}

// state converts to the form of the files, with Earth-fixed velocity and covariance.
func (g *gauss) state(t float64) wire.State {
	s := wire.State{T: int64(math.Round(t * 1000)), Lon: g.lon, Lat: g.lat, Alt: float32(g.alt)}
	r := geo.Transpose(geo.ENU(g.lon, g.lat))
	v := geo.Vec3(g.v).Mul(&r)
	s.Vel = [3]float32{float32(v[0]), float32(v[1]), float32(v[2])}
	var q mat6 // both blocks of three turned: T P Tᵀ
	for i := range 6 {
		for j := range 6 {
			for a := range 3 {
				for b := range 3 {
					q[i][j] += r[i%3][a] * g.p[i/3*3+a][j/3*3+b] * r[j%3][b]
				}
			}
		}
	}
	k := 0
	for i := range 6 {
		for j := i; j < 6; j++ {
			s.Cov[k] = float32(q[i][j])
			k++
		}
	}
	return s
}
