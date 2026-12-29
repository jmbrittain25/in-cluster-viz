package fusion

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// The process noise in closed form must match many simulated paths.
func TestMotionNoise(t *testing.T) {
	m := Motion{Tau: 100, Sigma: 5}
	r := rand.New(rand.NewPCG(1, 1))
	for _, dt := range []float64{20, 100, 600} {
		const n, steps = 4000, 300
		var pp, pv, vv, mean float64
		h := dt / steps
		a := math.Exp(-h / m.Tau)
		b := m.Sigma * math.Sqrt(1-a*a)
		for range n {
			x, v := 0.0, 7.0
			for range steps {
				w := a*v + b*r.NormFloat64()
				x += (v + w) / 2 * h
				v = w
			}
			f, _ := m.step(dt)
			dx, dv := x-f[0][2]*7, v-f[2][2]*7
			mean += dx / n
			pp += dx * dx / n
			pv += dx * dv / n
			vv += dv * dv / n
		}
		_, q := m.step(dt)
		for i, c := range [][2]float64{{pp, q[0][0]}, {pv, q[0][2]}, {vv, q[2][2]}} {
			if math.Abs(c[0]-c[1]) > 0.1*c[1] {
				t.Errorf("dt %v term %d: simulated %.4g, formula %.4g", dt, i, c[0], c[1])
			}
		}
	}
}

// Errors of filter and smoother must be as large as they claim, and the
// smoother's must be smaller.
func TestSmootherIsConsistent(t *testing.T) {
	m := Motion{Tau: 1000, Sigma: 10, Keep: false}
	r := rand.New(rand.NewPCG(2, 1))
	var ef, es, cf, cs float64
	n := 0
	for range 300 {
		lon, lat, ve, vn := 33.0, 35.0, m.Sigma*r.NormFloat64(), m.Sigma*r.NormFloat64()
		var steps []Step
		var truth [][2]float64
		var k Kin
		for i := range 30 {
			tm := float64(i) * 30
			if i > 0 {
				f, q := m.step(30)
				l, _ := q.chol()
				z := [4]float64{r.NormFloat64(), r.NormFloat64(), r.NormFloat64(), r.NormFloat64()}
				w := l.vec(z)
				x := f.vec([4]float64{0, 0, ve, vn})
				lon, lat = geo.Step(lon, lat, x[0]+w[0], x[1]+w[1])
				ve, vn = x[2]+w[2], x[3]+w[3]
			}
			truth = append(truth, [2]float64{lon, lat})
			o := Obs{T: tm, R: [3]float64{100 * 100, 0, 50 * 50}, HasRate: true, UE: 0.6, UN: 0.8, RRate: 1}
			o.Lon, o.Lat = geo.Step(lon, lat, 100*r.NormFloat64(), 50*r.NormFloat64())
			o.Rate = 0.6*ve + 0.8*vn + r.NormFloat64()
			if i == 0 {
				k = Begin(&o, m.Sigma)
				steps = append(steps, Step{k, k, m})
				continue
			}
			p := k.Predict(tm, m)
			k = p
			k.Update(&o)
			steps = append(steps, Step{p, k, m})
		}
		sm := Smooth(steps)
		for i := 5; i < 25; i++ {
			d := func(k *Kin) (e2, chi float64) {
				e, n := geo.Offset(k.Lon, k.Lat, truth[i][0], truth[i][1])
				a, b, c := k.P[0][0], k.P[0][1], k.P[1][1]
				det := a*c - b*b
				return e*e + n*n, (e*e*c - 2*e*n*b + n*n*a) / det
			}
			e, c := d(&steps[i].Post)
			ef, cf = ef+e, cf+c
			e, c = d(&sm[i])
			es, cs = es+e, cs+c
			n++
		}
	}
	if math.Abs(cf/float64(n)-2) > 0.2 || math.Abs(cs/float64(n)-2) > 0.2 {
		t.Errorf("normalised squared errors should be 2: filter %.2f, smoother %.2f", cf/float64(n), cs/float64(n))
	}
	if es > 0.7*ef {
		t.Errorf("smoothing helps too little: %.1f m against %.1f m", math.Sqrt(es/float64(n)), math.Sqrt(ef/float64(n)))
	}
}

func TestFuseWeighsByCertainty(t *testing.T) {
	var a, b Kin
	a.Lat, b.Lat = 35, 35
	a.VE, b.VE = 0, 10
	for i := range 4 {
		a.P[i][i], b.P[i][i] = 1, 4
	}
	if o := Fuse(&a, &b); math.Abs(o.VE-2) > 1e-9 || math.Abs(o.P[2][2]-0.8) > 1e-9 {
		t.Errorf("got %v ± %v", o.VE, o.P[2][2])
	}
}
