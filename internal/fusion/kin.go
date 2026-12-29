package fusion

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// mat4 is a 4x4 matrix over east, north, east speed, north speed.
type mat4 [4][4]float64

func (a *mat4) mul(b *mat4) (o mat4) {
	for i := range 4 {
		for j := range 4 {
			o[i][j] = a[i][0]*b[0][j] + a[i][1]*b[1][j] + a[i][2]*b[2][j] + a[i][3]*b[3][j]
		}
	}
	return o
}

func (a *mat4) t() (o mat4) {
	for i := range 4 {
		for j := range 4 {
			o[i][j] = a[j][i]
		}
	}
	return o
}

func (a *mat4) add(b *mat4) (o mat4) {
	for i := range 4 {
		for j := range 4 {
			o[i][j] = a[i][j] + b[i][j]
		}
	}
	return o
}

func (a *mat4) sub(b *mat4) (o mat4) {
	for i := range 4 {
		for j := range 4 {
			o[i][j] = a[i][j] - b[i][j]
		}
	}
	return o
}

func (a *mat4) vec(v [4]float64) (o [4]float64) {
	for i := range 4 {
		o[i] = a[i][0]*v[0] + a[i][1]*v[1] + a[i][2]*v[2] + a[i][3]*v[3]
	}
	return o
}

func (a *mat4) symmetrize() {
	for i := range 4 {
		for j := i + 1; j < 4; j++ {
			m := (a[i][j] + a[j][i]) / 2
			a[i][j], a[j][i] = m, m
		}
	}
}

// chol gives the lower triangle L with L Lᵀ = a.
func (a *mat4) chol() (l mat4, ok bool) {
	for i := range 4 {
		for j := 0; j <= i; j++ {
			s := a[i][j]
			for k := range j {
				s -= l[i][k] * l[j][k]
			}
			if i == j {
				if s <= 0 {
					return l, false
				}
				l[i][i] = math.Sqrt(s)
			} else {
				l[i][j] = s / l[j][j]
			}
		}
	}
	return l, true
}

// inv inverts a symmetric positive matrix.
func (a *mat4) inv() (mat4, bool) {
	l, ok := a.chol()
	if !ok {
		return mat4{}, false
	}
	var o mat4
	for c := range 4 {
		var y [4]float64
		for i := range 4 {
			s := 0.0
			if i == c {
				s = 1
			}
			for k := range i {
				s -= l[i][k] * y[k]
			}
			y[i] = s / l[i][i]
		}
		for i := 3; i >= 0; i-- {
			s := y[i]
			for k := i + 1; k < 4; k++ {
				s -= l[k][i] * o[k][c]
			}
			o[i][c] = s / l[i][i]
		}
	}
	return o, true
}

const log2pi = 1.8378770664093453

// gauss4 is the log density of a zero-mean normal at d.
func gauss4(d [4]float64, s *mat4) float64 {
	l, ok := s.chol()
	if !ok {
		return math.Inf(-1)
	}
	q, det := 0.0, 0.0
	var y [4]float64
	for i := range 4 {
		v := d[i]
		for k := range i {
			v -= l[i][k] * y[k]
		}
		y[i] = v / l[i][i]
		q += y[i] * y[i]
		det += math.Log(l[i][i])
	}
	return -0.5*q - det - 2*log2pi
}

// Kin is where something is and how it moves over the ground, at one moment.
// The mean is a place on the ellipsoid; P is in local metres and m/s.
type Kin struct {
	T        float64 // seconds since the Unix epoch
	Lon, Lat float64
	VE, VN   float64
	P        mat4
}

func (k *Kin) Speed() float64  { return math.Hypot(k.VE, k.VN) }
func (k *Kin) Course() float64 { return math.Atan2(k.VE, k.VN) } // radians from north

// minus is a - b in local metres and m/s.
func (a *Kin) minus(b *Kin) [4]float64 {
	e, n := geo.Offset(b.Lon, b.Lat, a.Lon, a.Lat)
	return [4]float64{e, n, a.VE - b.VE, a.VN - b.VN}
}

func (k *Kin) shift(d [4]float64) {
	k.Lon, k.Lat = geo.Step(k.Lon, k.Lat, d[0], d[1])
	k.VE += d[2]
	k.VN += d[3]
}

// Motion is an Ornstein-Uhlenbeck velocity: it forgets where it was going after
// about Tau seconds, and then has a speed of about Sigma on each axis. Unlike
// free acceleration, the uncertainty of a long gap stays within reach of the
// entity. A long Tau with a small Sigma is steady motion: Keep then holds the
// old velocity as the mean, instead of coming to a halt.
type Motion struct {
	Tau   float64 `yaml:"tau_s"`
	Sigma float64 `yaml:"sigma_mps"`
	Keep  bool    `yaml:"keep"`
}

// step gives the transition and the process noise for dt seconds.
func (m Motion) step(dt float64) (f, q mat4) {
	x := dt / m.Tau
	e := math.Exp(-x)
	s2 := m.Sigma * m.Sigma
	b := m.Tau * (1 - e)
	// Integrals of the Ornstein-Uhlenbeck process started at a known velocity.
	qv := s2 * (1 - e*e)
	qpv := s2 * m.Tau * (1 - e) * (1 - e)
	qp := s2 * m.Tau * m.Tau * (2*x - 3 + 4*e - e*e)
	if x < 1e-2 { // series, against loss of digits
		qp = s2 * m.Tau * m.Tau * (2. / 3) * x * x * x
	}
	if m.Keep {
		e, b = 1, dt
	}
	for i := range 2 {
		f[i][i], f[i+2][i+2] = 1, e
		f[i][i+2] = b
		q[i][i], q[i+2][i+2] = qp, qv
		q[i][i+2], q[i+2][i] = qpv, qpv
	}
	return f, q
}

// Predict moves a state on by motion m to time t, which may not lie before it.
func (k Kin) Predict(t float64, m Motion) Kin {
	dt := t - k.T
	if dt <= 0 {
		return k
	}
	f, q := m.step(dt)
	x := f.vec([4]float64{0, 0, k.VE, k.VN})
	k.Lon, k.Lat = geo.Step(k.Lon, k.Lat, x[0], x[1])
	k.VE, k.VN = x[2], x[3]
	p := f.mul(&k.P)
	ft := f.t()
	p = p.mul(&ft)
	k.P = p.add(&q)
	k.T = t
	return k
}

// Obs is a linear measurement of a state: a position, and maybe a velocity or
// a rate of range.
type Obs struct {
	T        float64
	Lon, Lat float64
	R        [3]float64 // ee, en, nn
	HasVel   bool
	VE, VN   float64
	RV       float64 // variance of each axis of the velocity
	HasRate  bool
	Rate     float64 // along UE, UN
	UE, UN   float64
	RRate    float64
}

// Update corrects a state that is already at the time of o. It returns the log
// likelihood of the measurement given the state and its squared distance.
func (k *Kin) Update(o *Obs) (ll, d2 float64) {
	// Position, two axes at once.
	e, n := geo.Offset(k.Lon, k.Lat, o.Lon, o.Lat)
	a, b, c := k.P[0][0]+o.R[0], k.P[0][1]+o.R[1], k.P[1][1]+o.R[2]
	det := a*c - b*b
	if det <= 0 {
		return math.Inf(-1), math.Inf(1)
	}
	ia, ib, ic := c/det, -b/det, a/det
	d2 = e*e*ia + 2*e*n*ib + n*n*ic
	ll = -0.5*d2 - 0.5*math.Log(det) - log2pi
	var g [4][2]float64
	for i := range 4 {
		g[i][0] = k.P[i][0]*ia + k.P[i][1]*ib
		g[i][1] = k.P[i][0]*ib + k.P[i][1]*ic
	}
	var x [4]float64
	p := k.P
	for i := range 4 {
		x[i] = g[i][0]*e + g[i][1]*n
		for j := range 4 {
			k.P[i][j] = p[i][j] - g[i][0]*p[0][j] - g[i][1]*p[1][j]
		}
	}
	k.shift(x)
	k.P.symmetrize()
	line := func(h [4]float64, z, r float64) {
		ph := k.P.vec(h)
		s := r
		y := z - h[2]*k.VE - h[3]*k.VN
		for i := range 4 {
			s += h[i] * ph[i]
		}
		ll += -0.5*(y*y/s+math.Log(s)) - 0.5*log2pi
		d2 += y * y / s
		var x [4]float64
		for i := range 4 {
			x[i] = ph[i] / s * y
			for j := range 4 {
				k.P[i][j] -= ph[i] * ph[j] / s
			}
		}
		k.shift(x)
	}
	if o.HasRate {
		line([4]float64{0, 0, o.UE, o.UN}, o.Rate, o.RRate)
	}
	if o.HasVel {
		line([4]float64{0, 0, 1, 0}, o.VE, o.RV)
		line([4]float64{0, 0, 0, 1}, o.VN, o.RV)
	}
	return ll, d2
}

// Begin makes a state from one measurement and a prior speed on each axis.
func Begin(o *Obs, sigmaV float64) Kin {
	k := Kin{T: o.T, Lon: o.Lon, Lat: o.Lat}
	const wide = 1e14 // a flat prior on the place
	k.P[0][0], k.P[1][1], k.P[2][2], k.P[3][3] = wide, wide, sigmaV*sigmaV, sigmaV*sigmaV
	k.Update(o)
	// The flat prior costs digits: set the place directly.
	k.P[0][0], k.P[0][1], k.P[1][0], k.P[1][1] = o.R[0], o.R[1], o.R[1], o.R[2]
	k.Lon, k.Lat = o.Lon, o.Lat
	return k
}

// Fuse combines two independent estimates of the same moment.
func Fuse(a, b *Kin) Kin {
	s := a.P.add(&b.P)
	si, ok := s.inv()
	if !ok {
		return *a
	}
	g := a.P.mul(&si)
	o := *a
	o.shift(g.vec(b.minus(a)))
	gp := g.mul(&a.P)
	o.P = a.P.sub(&gp)
	o.P.symmetrize()
	return o
}

// Step is one stage of a filter run, kept for smoothing. M is the motion that
// led to it.
type Step struct {
	Pred, Post Kin
	M          Motion
}

// Smooth runs backward over a filter's stages (Rauch, Tung, Striebel) and gives
// the best estimate at each, with everything before and after used.
func Smooth(s []Step) []Kin {
	out := make([]Kin, len(s))
	if len(s) == 0 {
		return out
	}
	out[len(s)-1] = s[len(s)-1].Post
	for i := len(s) - 2; i >= 0; i-- {
		out[i] = back(&s[i].Post, &s[i+1].Pred, &out[i+1], s[i+1].M)
	}
	return out
}

// back corrects post by what a later smoothed state says. pred is post moved
// to the time of next by motion m.
func back(post, pred, next *Kin, m Motion) Kin {
	dt := pred.T - post.T
	if dt <= 0 {
		o := *next
		o.T = post.T
		return o
	}
	pi, ok := pred.P.inv()
	if !ok {
		return *post
	}
	f, _ := m.step(dt)
	ft := f.t()
	g := post.P.mul(&ft)
	g = g.mul(&pi)
	o := *post
	o.shift(g.vec(next.minus(pred)))
	d := next.P.sub(&pred.P)
	d = g.mul(&d)
	gt := g.t()
	d = d.mul(&gt)
	o.P = post.P.add(&d)
	o.P.symmetrize()
	return o
}
