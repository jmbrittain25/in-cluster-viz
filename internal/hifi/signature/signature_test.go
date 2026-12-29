package signature

import (
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
)

func db(x float64) float64 { return 10 * math.Log10(max(x, 1e-12)) }

// point is a model of ideal points only.
func point(parts ...part) *Model {
	s := &shape{parts: parts, lo: vec{-20, -20, -5}, hi: vec{20, 20, 5}}
	s.castShadows()
	return &Model{shape: s, scale: vec{1, 1, 1}}
}

func dot(x, y, z, sigma float64) part {
	return part{kind: ellipsoid, flat: true, p: vec{x, y, z}, la: 1e-9, lb: 1e-9, lc: 1e-9, gain: sigma / (math.Pi * 1e-18), n: vec{}}
}

type band struct{ lo, hi float64 }

// medians are what open sources give for X band, dBsm, over azimuths at 10 to
// 60 degrees of elevation; docs/hifi/sections/signature.md says which.
var medians = map[string]band{
	"car": {0, 13}, "pickup": {3, 15}, "box_truck": {10, 22}, "tractor_trailer": {13, 27}, "bus": {10, 24},
	"tracked_vehicle": {8, 22}, "radar_vehicle": {12, 26}, "amphibious_vehicle": {7, 20},
	"container_ship": {43, 53}, "bulk_carrier": {41, 51}, "tanker": {43, 53}, "ferry": {38, 48},
	"fishing_boat": {10, 25}, "patrol_boat": {20, 30}, "frigate": {31, 41}, "fast_boat": {0, 10},
	"airliner": {13, 23}, "widebody": {17, 28}, "turboprop": {9, 20}, "business_jet": {4, 15}, "light_aircraft": {0, 7},
	"fighter": {2, 12}, "transport": {13, 24}, "drone": {-5, 5}, "helicopter": {5, 15}, "seaplane": {9, 20},
}

func TestMedians(t *testing.T) {
	for _, c := range class.All {
		var all []float64
		for v := range uint64(4) {
			m := For(c.ID, v)
			for az := -180.0; az < 180; az += 3.1 {
				for _, el := range []float64{10, 25, 40, 60} {
					all = append(all, db(m.RCS(Look{az, el, 9.6e9, 100e6, "HH"})))
				}
			}
		}
		slices.Sort(all)
		q := func(p float64) float64 { return all[int(p*float64(len(all)-1))] }
		t.Logf("%-20s %4d parts  10%% %5.1f  median %5.1f  90%% %5.1f  max %5.1f dBsm", c.ID, len(For(c.ID, 0).shape.parts), q(.1), q(.5), q(.9), q(1))
		if r, ok := medians[c.ID]; !ok || q(.5) < r.lo || q(.5) > r.hi {
			t.Errorf("%s: median %.1f dBsm is not in %v", c.ID, q(.5), r)
		}
	}
}

func TestPointIsCalibrated(t *testing.T) {
	for _, win := range []string{"rect", "hann", "hamming", "taylor35"} {
		l := Look{0, 0, 9.6e9, 300e6, "HH"}
		bin := c0 / (2 * l.Bandwidth) / oversample
		m := point(dot(7*bin, 0, 0, 12))
		if s := m.RCS(l); math.Abs(s/12-1) > 1e-3 {
			t.Errorf("RCS of a 12 m² point is %v", s)
		}
		p := m.Profile(l, win)
		at := int(p.Ref) - 7
		if s := p.Sigma[at]; math.Abs(s/12-1) > 1e-3 || slices.Max(p.Sigma) != s {
			t.Errorf("%s: the peak of a 12 m² point is %v in the expected bin", win, s)
		}
	}
}

// The quick transform must give what the plain sum over scatterers gives.
func TestProfileIsTheDirectSum(t *testing.T) {
	for _, id := range []string{"car", "frigate"} {
		m := For(id, 5)
		l := Look{37, 30, 9.6e9, 200e6, "HH"}
		rcs, p := m.Measure(l, "taylor35")
		n := planFor(len(p.Sigma)).n * 2 / 3
		field := m.Response(l, n)
		mean, sum := 0.0, 0.0
		win := windowFor("taylor35")
		for i, v := range field {
			mean += (real(v)*real(v) + imag(v)*imag(v)) / float64(n)
			sum += win.at((float64(i)+0.5)/float64(n) - 0.5)
		}
		if math.Abs(rcs/mean-1) > 1e-3 {
			t.Errorf("%s: RCS %v, direct %v", id, rcs, mean)
		}
		top := slices.Max(p.Sigma)
		for i, s := range p.Sigma {
			var re, im float64
			for k, v := range field {
				x := (float64(k)+0.5)/float64(n) - 0.5
				a := 4 * math.Pi * l.Bandwidth * x / c0 * (float64(i) - p.Ref) * p.Bin
				sin, cos := math.Sincos(a)
				w := win.at(x) / sum
				re += w * (real(v)*cos - imag(v)*sin)
				im += w * (real(v)*sin + imag(v)*cos)
			}
			if d := math.Abs(s - re*re - im*im); d > 1e-3*top {
				t.Fatalf("%s: bin %d is %v, direct %v", id, i, s, re*re+im*im)
			}
		}
	}
}

func TestEnergyOfProfileIsRCS(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, c := range class.All {
		m := For(c.ID, 3)
		for range 5 {
			l := Look{360 * r.Float64(), 5 + 60*r.Float64(), 9.6e9, 150e6, "HH"}
			rcs, p := m.Measure(l, "rect")
			sum := 0.0
			for _, s := range p.Sigma {
				sum += s
			}
			// The bins stop a little beyond the entity and lose far sidelobes.
			if q := sum / p.Spread / rcs; q < 0.9 || q > 1.001 {
				t.Errorf("%s at %.0f/%.0f: profile holds %.3f of the RCS", c.ID, l.Az, l.El, q)
			}
		}
	}
}

func TestResolution(t *testing.T) {
	l := Look{0, 0, 9.6e9, 300e6, "HH"}
	cell := c0 / (2 * l.Bandwidth)
	// Width at half power in resolution cells (Harris 1978, Carrara et al.).
	for win, want := range map[string]float64{"rect": 0.886, "hann": 1.44, "hamming": 1.30, "taylor35": 1.19} {
		at := func(d float64) float64 {
			p := point(dot(d*cell, 0, 0, 1)).Profile(l, win)
			return p.Sigma[int(p.Ref)]
		}
		lo, hi := 0.0, 2.0
		for range 40 {
			if mid := (lo + hi) / 2; at(mid) > 0.5 {
				lo = mid
			} else {
				hi = mid
			}
		}
		if math.Abs(2*lo-want) > 0.02 {
			t.Errorf("%s: %.3f cells wide at half power, not %.3f", win, 2*lo, want)
		}
	}
	// Two points two cells apart are two peaks when their echoes are in
	// opposition half way: a quarter of a wavelength more does that.
	p := point(dot(-cell, 0, 0, 1), dot(cell+c0/l.Frequency/4, 0, 0, 1)).Profile(l, "taylor35")
	mid := p.Sigma[int(p.Ref)]
	if a := slices.Max(p.Sigma); mid > a/4 {
		t.Errorf("two points two cells apart are not apart: %v between peaks of %v", mid, a)
	}
}

func TestExtentFollowsGeometry(t *testing.T) {
	for _, id := range []string{"container_ship", "tanker", "tractor_trailer", "airliner"} {
		c := class.Get(id)
		for _, az := range []float64{0, 30, 60, 90, 135, 180} {
			l := Look{az, 15, 9.6e9, 150e6, "HH"}
			s, k := math.Sincos(az * math.Pi / 180)
			e := math.Cos(15 * math.Pi / 180)
			want := (c.Length*math.Abs(k)+c.Width*math.Abs(s))*e + c.Height*math.Sin(15*math.Pi/180)
			m := For(id, 9)
			if got := m.Extent(l); math.Abs(got/want-1) > 0.03 {
				t.Errorf("%s at %v: extent %.1f m, not %.1f", id, az, got, want)
			}
			// The echo fills a good part of that, but for a flash that
			// drowns the rest, and stays inside it.
			p := m.Profile(l, "hann")
			top, first, last := slices.Max(p.Sigma), -1, 0
			for i, v := range p.Sigma {
				if v > top*1e-3 {
					if first < 0 {
						first = i
					}
					last = i
				}
			}
			if got := float64(last-first) * p.Bin; az != 0 && az != 90 && az != 180 && got < 0.4*want || got > want+8*p.Bin {
				t.Errorf("%s at %v: echo over %.1f m of %.1f", id, az, got, want)
			}
		}
	}
}

func TestSidesAreAlike(t *testing.T) {
	for _, c := range class.All {
		var left, right float64
		n := 0.0
		for v := range uint64(6) {
			m := For(c.ID, v)
			for az := 3.0; az < 180; az += 4 {
				left += db(m.RCS(Look{-az, 30, 9.6e9, 100e6, "HH"}))
				right += db(m.RCS(Look{az, 30, 9.6e9, 100e6, "HH"}))
				n++
			}
		}
		if d := (left - right) / n; math.Abs(d) > 2 {
			t.Errorf("%s: left and right differ by %.1f dB on average", c.ID, d)
		}
	}
}

func TestSameEntitySameEcho(t *testing.T) {
	l := Look{44, 33, 9.6e9, 300e6, "HH"}
	a, b := For("bus", 77).Profile(l, "hann"), For("bus", 77).Profile(l, "hann")
	if !slices.Equal(a.Sigma, b.Sigma) {
		t.Error("one entity has two profiles for one look")
	}
	if c := For("bus", 78).Profile(l, "hann"); slices.Equal(a.Sigma, c.Sigma) {
		t.Error("two entities have the same profile")
	}
}

func TestBodyHidesFarSide(t *testing.T) {
	m := For("tanker", 1)
	share := func(az float64) float64 {
		near, all := 0.0, 0.0
		for _, s := range m.Scatterers(Look{az, 10, 9.6e9, 0, "HH"}) {
			if s.Y > 0.45*42 {
				near += s.Sigma
			}
			all += s.Sigma
		}
		return near / all
	}
	if a, b := share(90), share(-90); a < 20*b {
		t.Errorf("the right side gives %.3f of the echo from the right and %.3f from the left", a, b)
	}
}

// Ideal shapes against the formulas of the textbooks.
func TestIdealShapes(t *testing.T) {
	const f = 10e9
	lam := c0 / f
	see := func(q part, az, el float64) float64 {
		q.flat = true
		if q.gain == 0 {
			q.gain = 1
		}
		s := newScene(Look{Az: az, El: el, Frequency: f, Pol: "HH"})
		sigma, _, _ := q.echo(&s)
		return sigma
	}
	check := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(db(got)-db(want)) > 0.1 {
			t.Errorf("%s: %.2f dBsm, not %.2f", name, db(got), db(want))
		}
	}
	p := part{kind: plate, n: ahead, a: right, b: up, la: 0.5, lb: 0.3}
	check("plate", see(p, 0, 0), 4*math.Pi*0.15*0.15/(lam*lam))
	p.sa, p.sb = 1e-5, 1e-5
	check("nearly flat plate", see(p, 0, 0), 4*math.Pi*0.15*0.15/(lam*lam))
	check("sphere", see(part{kind: ellipsoid, n: ahead, la: 0.4, lb: 0.4, lc: 0.4}, 20, 10), math.Pi*0.16)
	check("cylinder", see(part{kind: cylinder, a: up, la: 1, lb: 0.1}, 77, 0), 2*math.Pi*0.1/lam)
	check("dihedral", see(part{kind: dihedral, n: ahead, a: right, b: up, la: 0.4, lb: 0.2, lc: 0.2}, 0, 45), 8*math.Pi*0.04*0.16/(lam*lam))
	corner := math.Atan(1/math.Sqrt2) * 180 / math.Pi
	check("trihedral", see(part{kind: trihedral, n: ahead, a: right, b: up, la: 0.3}, 45, corner), 4*math.Pi*0.0081/(3*lam*lam))
	check("edge", see(part{kind: edge, a: right, la: 1}, 0, 0), 1/math.Pi)
}

func TestBandsAndPolarisations(t *testing.T) {
	for _, c := range class.All {
		mean := func(f float64, pol string) float64 {
			s, n := 0.0, 0.0
			for v := range uint64(3) {
				for az := 1.0; az < 360; az += 7 {
					s += db(For(c.ID, v).RCS(Look{az, 30, f, 100e6, pol}))
					n++
				}
			}
			return s / n
		}
		x := mean(9.6e9, "HH")
		for _, f := range []float64{5e9, 17e9} {
			if d := mean(f, "HH") - x; math.Abs(d) > 6 || math.IsNaN(d) {
				t.Errorf("%s: %.1f dB from X band at %.0f GHz", c.ID, d, f/1e9)
			}
		}
		if d := mean(9.6e9, "VV") - x; math.Abs(d) > 4 {
			t.Errorf("%s: VV is %.1f dB from HH", c.ID, d)
		}
		if d := mean(9.6e9, "HV") - x; d > -5 || d < -20 {
			t.Errorf("%s: HV is %.1f dB from HH", c.ID, d)
		}
	}
}

// Any direction and band must do, from many goroutines at once.
func TestOddLooks(t *testing.T) {
	var all sync.WaitGroup
	for _, c := range class.All {
		all.Go(func() {
			r := rand.New(rand.NewPCG(4, 4))
			for v := range uint64(40) { // fine bins leave no room for a part outside the box
				For(c.ID, v).RCS(Look{360 * r.Float64(), 180*r.Float64() - 90, 9.6e9, 2e9, "HH"})
			}
			for _, l := range []Look{{0, 90, 9.6e9, 600e6, "HH"}, {-540, -80, 5e9, 1e6, "VV"}, {90, 0, 17e9, 1.2e9, "HV"}, {180, -20, 9.6e9, 20e6, "HH"}} {
				rcs, p := For(c.ID, 8).Measure(l, "hamming")
				if !(rcs > 0) || math.IsInf(rcs, 0) || len(p.Sigma) == 0 || !(slices.Max(p.Sigma) > 0) || p.Ref < 0 || int(p.Ref) >= len(p.Sigma) {
					t.Errorf("%s %+v: RCS %v, %d bins", c.ID, l, rcs, len(p.Sigma))
				}
			}
		})
	}
	all.Wait()
}

// With many parts of like strength the RCS over small steps of aspect has the
// exponential spread of Swerling's first case: its deviation equals its mean.
func TestSpeckle(t *testing.T) {
	m := For("bulk_carrier", 2)
	var x []float64
	for az := 30.0; az < 50; az += 0.02 {
		x = append(x, m.RCS(Look{az, 35, 9.6e9, 0, "HH"}))
	}
	mean, sq := 0.0, 0.0
	for _, v := range x {
		mean += v / float64(len(x))
	}
	for _, v := range x {
		sq += (v - mean) * (v - mean) / float64(len(x))
	}
	if q := math.Sqrt(sq) / mean; q < 0.75 || q > 1.3 {
		t.Errorf("deviation of RCS is %.2f of its mean", q)
	}
}

func BenchmarkMeasure(b *testing.B) {
	for _, id := range []string{"container_ship", "tanker", "frigate", "airliner", "car"} {
		m := For(id, 1)
		b.Run(id, func(b *testing.B) {
			b.ReportAllocs()
			for i := range b.N {
				m.Measure(Look{float64(i%360) + 0.3, 30, 9.6e9, 150e6, "HH"}, "taylor35")
			}
		})
	}
}
