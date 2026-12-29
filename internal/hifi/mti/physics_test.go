package mti

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

func TestFrameRoundTrip(t *testing.T) {
	f := newFrame(geo.ToECEF(20, 33, 1000e3), geo.Vec3{2000, 6000, 3000})
	p := geo.ToECEF(30, 35, 200)
	dist, u, w := f.look(p)
	if q := f.pos.Add(f.direction(u, w).Scale(dist)); q.Sub(p).Norm() > 1e-3 {
		t.Errorf("off by %v m", q.Sub(p).Norm())
	}
	q, ok := onSurface(&f, u, w, 200)
	if !ok || q.Sub(p).Norm() > 5 {
		t.Errorf("surface off by %v m", q.Sub(p).Norm())
	}
}

// marcum is the chance to pass a threshold for a steady total signal: a sum over
// how many extra looks a Poisson count of the signal adds.
func marcum(n int, snr, limit float64) float64 {
	p, sum := math.Exp(-snr), 0.0
	for k := range int(snr+12*math.Sqrt(snr)) + 40 {
		sum += p * upperGamma(n+k, limit)
		p *= snr / float64(k+1)
	}
	return sum
}

func TestDetectionFollowsMarcum(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	// The threshold against Albersheim's equation, which holds within 0.2 dB
	// for 1e-7 < Pfa < 1e-3 and Pd from 0.1 to 0.9.
	for _, n := range []int{1, 3, 72} {
		const pfa, pd = 1e-6, 0.9
		a, b := math.Log(0.62/pfa), math.Log(pd/(1-pd))
		perLook := -5*math.Log10(float64(n)) + (6.2+4.54/math.Sqrt(float64(n)+0.44))*math.Log10(a+0.12*a*b+1.7*b)
		got := marcum(n, undB(perLook)*float64(n), threshold(n, pfa))
		if math.Abs(got-pd) > 0.06 {
			t.Errorf("n=%d: Pd %.3f at the SNR that Albersheim gives for %.1f", n, got, pd)
		}
	}
	for _, snr := range []float64{40, 60, 80, 110} {
		const n, runs = 72, 20000
		limit, hits := threshold(n, 1e-9), 0
		for range runs {
			if received(r, n, snr) > limit {
				hits++
			}
		}
		want := marcum(n, snr, limit)
		if got := float64(hits) / runs; math.Abs(got-want) > 4*math.Sqrt(want*(1-want)/runs)+1e-3 {
			t.Errorf("SNR %.0f: Pd %.4f, want %.4f", snr, got, want)
		}
	}
}

func TestFalseAlarmRate(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 1))
	const n, pfa, runs = 60, 1e-3, 400000
	limit, hits := threshold(n, pfa), 0
	excess, model := 0.0, 0.0
	for range runs {
		if p := received(r, n, 0); p > limit {
			hits++
			excess += p - limit
			model += receivedNoise(r, n, limit) - limit
		}
	}
	if got := float64(hits) / runs; math.Abs(got-pfa) > 4*math.Sqrt(pfa/runs) {
		t.Errorf("Pfa %.2e, want %.2e", got, pfa)
	}
	if k := model / excess; k < 0.8 || k > 1.35 {
		t.Errorf("false alarms are %.2f times as far over the threshold as noise is", k)
	}
}

// Slow targets vanish in the clutter notch; fast ones keep all of their energy.
func TestNotch(t *testing.T) {
	cfg := Defaults()
	c := clutter{cnr: 100, spread: 0.1, noise: undB(cfg.Radar.Mismatch)}
	was := 0.0
	for _, v := range []float64{0, 0.5, 1, 2, 4, 8, 12} {
		kept, info := cfg.Radar.notch(v, 5000, 7000, c)
		if kept < was || kept > 1 || info < 0 || info > 1 {
			t.Errorf("at %v m/s %.4f of the energy is left, less than at lower speed (%.4f)", v, kept, was)
		}
		was = kept
	}
	if was < 0.9 {
		t.Errorf("a fast target keeps only %.2f", was)
	}
	slow, _ := cfg.Radar.notch(0, 5000, 7000, c)
	blind, _ := cfg.Radar.notch(lightSpeed/cfg.Radar.Frequency*5000/2, 5000, 7000, c)
	if slow > 0.02 || math.Abs(blind-slow) > 1e-9 {
		t.Errorf("standing %.4f, at the blind speed %.4f", slow, blind)
	}
	// The filter by brute force: noise and one interferer on 64 channels.
	const channels, v = 64, 3.0
	du := v / 7000
	var g complex128
	for k := range channels {
		x := (float64(k)+0.5)/channels - 0.5
		s, co := math.Sincos(2 * math.Pi * cfg.Radar.Length * x * du * cfg.Radar.Frequency / lightSpeed)
		g += complex(co/channels, s/channels)
	}
	want := 1 - 100.0/101*(real(g)*real(g)+imag(g)*imag(g))
	if got, _ := cfg.Radar.notch(v, 5000, 7000, clutter{cnr: 100}); math.Abs(got-want) > 0.01 {
		t.Errorf("at %v m/s %.3f is left, want %.3f", v, got, want)
	}
}

func TestReflectivity(t *testing.T) {
	// At X-band, 10 degrees and sea state 3 published values lie between about
	// -40 and -30 dB, with VV some dB above HH.
	hh, vv := db(seaClutter(10, 3, 9.8, "HH")), db(seaClutter(10, 3, 9.8, "VV"))
	if hh < -40 || hh > -30 || vv < hh || vv > hh+8 {
		t.Errorf("sea: HH %.1f dB, VV %.1f dB", hh, vv)
	}
	if a, b := seaClutter(10, 1, 9.8, "HH"), seaClutter(10, 5, 9.8, "HH"); a > b/10 {
		t.Errorf("sea state 1 gives %.1f dB and 5 gives %.1f dB", db(a), db(b))
	}
	// 10 mm/h: 0.22 dB/km each way over 6 km at 30 degrees, and clear air.
	if l := -db(attenuation(30, 10)); math.Abs(l-2.84) > 0.1 {
		t.Errorf("rain takes %.2f dB", l)
	}
}
