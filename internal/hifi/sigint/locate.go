package sigint

import (
	"errors"
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

const light = 299792458.0 // m/s

// receiver is one satellite of a cluster at one moment, with the errors of its
// time and frequency measurements as metres and metres a second.
type receiver struct {
	pos, vel       geo.Vec3
	sigmaR, sigmaV float64
}

// prior is what is assumed about an emitter before it is located: that it is near
// the surface and moves no faster than such emitters do.
type prior struct {
	height    float64 // m, one sigma around zero
	speed     float64 // m/s, one sigma on each of east and north
	climb     float64 // m/s
	maxMajor  float64 // m; a worse solution is no solution
	iterLimit int
}

// fix is a solution: a place, and the covariance in local axes of east, north
// and up, then of the velocity on them.
type fix struct {
	lon, lat, alt float64
	cov           [6][6]float64
}

// observe gives range and range rate from each receiver to an emitter.
func observe(rs []receiver, p, v geo.Vec3) (rng, rate []float64) {
	rng, rate = make([]float64, len(rs)), make([]float64, len(rs))
	for i, r := range rs {
		d := p.Sub(r.pos)
		rng[i] = d.Norm()
		rate[i] = d.Dot(v.Sub(r.vel)) / rng[i]
	}
	return
}

// jacobian of range and range rate of one receiver by emitter position and
// velocity, both in local axes. With u the unit vector from receiver to emitter
// and w the relative velocity: dr/dp = u, d(rate)/dp = (w - u (u.w)) / r and
// d(rate)/dv = u (Ho and Chan, IEEE Trans. AES 33(3), 1997).
func jacobian(r *receiver, p, v geo.Vec3, enu *[3][3]float64) (dr, dv [6]float64) {
	d := p.Sub(r.pos)
	n := d.Norm()
	u := d.Scale(1 / n)
	w := v.Sub(r.vel)
	g := w.Sub(u.Scale(u.Dot(w))).Scale(1 / n)
	ul, gl := u.Mul(enu), g.Mul(enu)
	for k := range 3 {
		dr[k], dv[k], dv[k+3] = ul[k], gl[k], ul[k]
	}
	return
}

// locate finds the emitter from times and frequencies of arrival, given as range
// and range rate with an unknown common offset each: the moment of sending and
// the exact frequency are not known, so only the differences between receivers
// count, which are TDOA and FDOA. It iterates Gauss and Newton's weighted least
// squares on position and velocity, with the prior as further measurements; the
// covariance is (JᵀWJ)⁻¹ at the solution.
func locate(rs []receiver, rng, rate []float64, pr prior, lon, lat float64) (fix, error) {
	f := fix{lon: lon, lat: lat}
	var vel [3]float64 // east, north, up
	priors := [6]float64{2: pr.height, 3: pr.speed, 4: pr.speed, 5: pr.climb}
	for range pr.iterLimit {
		enu := geo.ENU(f.lon, f.lat)
		back := geo.Transpose(enu)
		p, v := geo.ToECEF(f.lon, f.lat, f.alt), geo.Vec3(vel).Mul(&back)
		var a [6][6]float64
		var b [6]float64
		// The unknown offsets are taken out with W = D - D11ᵀD / 1ᵀD1, which
		// gives the same as differences with their full covariance.
		var sr, sv float64
		var mr, mv [6]float64
		var cr, cv float64
		pr0, pv0 := observe(rs, p, v)
		for i := range rs {
			jr, jv := jacobian(&rs[i], p, v, &enu)
			wr, wv := 1/(rs[i].sigmaR*rs[i].sigmaR), 1/(rs[i].sigmaV*rs[i].sigmaV)
			er, ev := rng[i]-pr0[i], rate[i]-pv0[i]
			sr, sv, cr, cv = sr+wr, sv+wv, cr+wr*er, cv+wv*ev
			for k := range 6 {
				mr[k] += wr * jr[k]
				mv[k] += wv * jv[k]
				b[k] += wr*jr[k]*er + wv*jv[k]*ev
				for l := range 6 {
					a[k][l] += wr*jr[k]*jr[l] + wv*jv[k]*jv[l]
				}
			}
		}
		x := [6]float64{0, 0, f.alt, vel[0], vel[1], vel[2]}
		for k := range 6 {
			b[k] -= mr[k]*cr/sr + mv[k]*cv/sv
			for l := range 6 {
				a[k][l] -= mr[k]*mr[l]/sr + mv[k]*mv[l]/sv
			}
			if priors[k] > 0 {
				w := 1 / (priors[k] * priors[k])
				a[k][k] += w
				b[k] -= w * x[k]
			}
		}
		inv, ok := invert(a)
		if !ok {
			return f, errors.New("the geometry does not fix a place")
		}
		var dx [6]float64
		for k := range 6 {
			for l := range 6 {
				dx[k] += inv[k][l] * b[l]
			}
		}
		f.lon, f.lat = geo.Step(f.lon, f.lat, dx[0], dx[1])
		f.alt += dx[2]
		for k := range 3 {
			vel[k] += dx[k+3]
		}
		f.cov = inv
		if math.Hypot(dx[0], dx[1]) < 1 && math.Abs(dx[2]) < 1 {
			if major, _, _ := geo.Ellipse(inv[0][0], inv[0][1], inv[1][1]); major > pr.maxMajor {
				return f, errors.New("too uncertain")
			}
			return f, nil
		}
	}
	return f, errors.New("does not converge")
}

// invert a symmetric positive definite matrix by Gauss and Jordan, scaled so
// that metres and metres a second mix well.
func invert(a [6][6]float64) (out [6][6]float64, ok bool) {
	const n = 6
	var s [n]float64
	for i := range n {
		if a[i][i] <= 0 {
			return out, false
		}
		s[i] = 1 / math.Sqrt(a[i][i])
	}
	for i := range n {
		for j := range n {
			a[i][j] *= s[i] * s[j]
		}
		out[i][i] = 1
	}
	for c := range n {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		if math.Abs(a[p][c]) < 1e-12 {
			return out, false
		}
		a[c], a[p] = a[p], a[c]
		out[c], out[p] = out[p], out[c]
		k := 1 / a[c][c]
		for j := range n {
			a[c][j] *= k
			out[c][j] *= k
		}
		for r := range n {
			if r == c {
				continue
			}
			k := a[r][c]
			for j := range n {
				a[r][j] -= k * a[c][j]
				out[r][j] -= k * out[c][j]
			}
		}
	}
	for i := range n {
		for j := range n {
			out[i][j] *= s[i] * s[j]
		}
	}
	return out, true
}
