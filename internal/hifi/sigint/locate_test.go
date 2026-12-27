package sigint

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// cluster is three receivers 580 km up in a triangle, near 30 E, 33 N, flying
// north-east at 7.4 km/s.
func cluster() []receiver {
	var rs []receiver
	for _, p := range [][2]float64{{30, 33}, {31.1, 34}, {31.7, 32.6}} {
		b := geo.Transpose(geo.ENU(p[0], p[1]))
		rs = append(rs, receiver{geo.ToECEF(p[0], p[1], 580e3), geo.Vec3{5200, 5300, 0}.Mul(&b), 25, 0.01})
	}
	return rs
}

// The derivatives against differences of the measurement itself.
func TestJacobian(t *testing.T) {
	r := cluster()[0]
	lon, lat, alt := 27.3, 36.1, 4000.0
	enu := geo.ENU(lon, lat)
	back := geo.Transpose(enu)
	p, vl := geo.ToECEF(lon, lat, alt), geo.Vec3{120, -160, 4}
	v := vl.Mul(&back)
	dr, dv := jacobian(&r, p, v, &enu)
	at := func(k int, d float64) (float64, float64) {
		var dp, dvel geo.Vec3
		if k < 3 {
			dp[k] = d
		} else {
			dvel[k-3] = d
		}
		a, b := observe([]receiver{r}, p.Add(dp.Mul(&back)), v.Add(dvel.Mul(&back)))
		return a[0], b[0]
	}
	for k := range 6 {
		h := 10.0
		if k >= 3 {
			h = 0.1
		}
		r1, v1 := at(k, h)
		r0, v0 := at(k, -h)
		if a := (r1 - r0) / (2 * h); math.Abs(a-dr[k]) > 1e-6 {
			t.Errorf("dr/dx%d %.8f, by differences %.8f", k, dr[k], a)
		}
		if a := (v1 - v0) / (2 * h); math.Abs(a-dv[k]) > 1e-7 {
			t.Errorf("dv/dx%d %.9f, by differences %.9f", k, dv[k], a)
		}
	}
}

// Emitters drawn from the prior, located many times: the errors must scatter as
// the solution says, for a ship and for an aircraft.
func TestCovariance(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for name, pr := range map[string]prior{"ship": {30, 6, 0.3, 1e6, 12}, "aircraft": {8500, 145, 5, 1e6, 12}} {
		rs := cluster()
		const n = 4000
		var got, said [3]float64
		nees, in := 0.0, 0
		for range n {
			lon, lat := 27.3, 36.1
			b := geo.Transpose(geo.ENU(lon, lat))
			v := geo.Vec3{pr.speed * rng.NormFloat64(), pr.speed * rng.NormFloat64(), pr.climb * rng.NormFloat64()}
			r, d := observe(rs, geo.ToECEF(lon, lat, pr.height*rng.NormFloat64()), v.Mul(&b))
			for i := range rs {
				r[i] += rs[i].sigmaR*rng.NormFloat64() + 1e5 // the common part must not matter
				d[i] += rs[i].sigmaV*rng.NormFloat64() - 300
			}
			f, err := locate(rs, r, d, pr, lon, lat)
			if err != nil {
				t.Fatal(name, err)
			}
			e, no := geo.Offset(lon, lat, f.lon, f.lat)
			a, c, g := f.cov[0][0], f.cov[0][1], f.cov[1][1]
			x := (g*e*e - 2*c*e*no + a*no*no) / (a*g - c*c)
			nees += x / n
			if x < 5.991 {
				in++
			}
			for i, w := range [3]float64{e * e, e * no, no * no} {
				got[i] += w / n
			}
			for i, w := range [3]float64{a, c, g} {
				said[i] += w / n
			}
		}
		t.Logf("%s: sigma east %.0f (said %.0f), north %.0f (%.0f) m, NEES %.2f, %.1f%% within the 95%% ellipse", name,
			math.Sqrt(got[0]), math.Sqrt(said[0]), math.Sqrt(got[2]), math.Sqrt(said[2]), nees, 100*float64(in)/n)
		if math.Abs(nees-2) > 0.2 || math.Abs(got[0]/said[0]-1) > 0.12 || math.Abs(got[2]/said[2]-1) > 0.12 {
			t.Errorf("%s: scatter %v, said %v, NEES %.2f", name, got, said, nees)
		}
	}
}
