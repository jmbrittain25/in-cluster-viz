// Command signaturedump writes numbers from internal/hifi/signature as .npy
// files, for docs/hifi/checks/signature.py to check and plot.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/signature"
)

var dir string

// save writes numbers as a NumPy array of 32-bit floats, or of 64-bit ones.
func save(name string, x []float64, wide bool, shape ...int) {
	f, err := os.Create(filepath.Join(dir, name+".npy"))
	if err != nil {
		log.Fatal(err)
	}
	kind := "<f4"
	if wide {
		kind = "<f8"
	}
	dims := ""
	for _, n := range shape {
		dims += fmt.Sprintf("%d,", n)
	}
	h := fmt.Sprintf("{'descr': '%s', 'fortran_order': False, 'shape': (%s), }", kind, dims)
	for (len(h)+11)%64 != 0 {
		h += " "
	}
	h += "\n"
	b := append([]byte("\x93NUMPY\x01\x00"), byte(len(h)), byte(len(h)>>8))
	b = append(b, h...)
	for _, v := range x {
		if wide {
			b = binary.LittleEndian.AppendUint64(b, math.Float64bits(v))
		} else {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(v)))
		}
	}
	if _, err := f.Write(b); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}

// chip is a profile laid in a fixed number of bins with the reference point in
// the middle; what does not fit is cut.
func chip(m *signature.Model, l signature.Look, window string, size int) []float64 {
	p := m.Profile(l, window)
	o := make([]float64, size)
	shift := size/2 - int(p.Ref)
	for i, v := range p.Sigma {
		if j := i + shift; j >= 0 && j < size {
			o[j] = v
		}
	}
	return o
}

const f0 = 9.6e9

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: signaturedump DIR")
	}
	dir = os.Args[1]
	polar()
	statistics()
	waterfalls()
	recognition()
	raw()
	fluctuation()
	bands()
	j, _ := json.Marshal(class.All)
	if err := os.WriteFile(filepath.Join(dir, "classes.json"), j, 0o644); err != nil {
		log.Fatal(err)
	}
}

// polar has the RCS every quarter of a degree at 30 degrees up, for 4 entities.
func polar() {
	var x []float64
	for _, c := range class.All {
		for v := range uint64(4) {
			m := signature.For(c.ID, v)
			for i := range 1440 {
				x = append(x, m.RCS(signature.Look{Az: float64(i) / 4, El: 30, Frequency: f0, Bandwidth: 100e6, Pol: "HH"}))
			}
		}
	}
	save("polar", x, false, len(class.All), 4, 1440)
}

// statistics has the RCS at random looks, 5 to 70 degrees up, in HH, VV and HV.
func statistics() {
	r := rand.New(rand.NewPCG(7, 7))
	var x []float64
	for _, c := range class.All {
		for _, pol := range []string{"HH", "VV", "HV"} {
			for range 3000 {
				m := signature.For(c.ID, r.Uint64N(200))
				x = append(x, m.RCS(signature.Look{Az: 360 * r.Float64(), El: 5 + 65*r.Float64(), Frequency: f0, Bandwidth: 100e6, Pol: pol}))
			}
		}
	}
	save("stats", x, false, len(class.All), 3, 3000)
}

func waterfalls() {
	for _, w := range []struct {
		class string
		band  float64
		size  int
	}{{"container_ship", 100e6, 380}, {"tanker", 100e6, 340}, {"tractor_trailer", 500e6, 150}, {"airliner", 300e6, 200}, {"frigate", 150e6, 260}, {"car", 600e6, 60}} {
		var x []float64
		for i := range 720 {
			l := signature.Look{Az: float64(i) / 2, El: 20, Frequency: f0, Bandwidth: w.band, Pol: "HH"}
			x = append(x, chip(signature.For(w.class, 11), l, "taylor35", w.size)...)
		}
		save("waterfall_"+w.class, x, false, 720, w.size)
	}
}

// recognition has profiles of a library of entities at known aspects and of
// others at aspects near those, for a nearest-template classifier.
func recognition() {
	r := rand.New(rand.NewPCG(3, 9))
	const size = 640
	look := func(az, el float64) signature.Look {
		return signature.Look{Az: az, El: el, Frequency: f0, Bandwidth: 200e6, Pol: "HH"}
	}
	var lib, probe, about []float64
	for _, c := range class.All {
		for a := range 24 {
			for v := range uint64(12) {
				lib = append(lib, chip(signature.For(c.ID, v), look(float64(a)*15+r.Float64()*4-2, 30), "taylor35", size)...)
			}
		}
		for range 60 {
			a := r.IntN(24)
			m := signature.For(c.ID, 1000+r.Uint64N(1000))
			probe = append(probe, chip(m, look(float64(a)*15+r.Float64()*4-2, 28+4*r.Float64()), "taylor35", size)...)
			about = append(about, float64(a))
		}
	}
	n := len(class.All)
	save("library", lib, false, n, 24, 12, size)
	save("probes", probe, false, n, 60, size)
	save("probes_az", about, false, n, 60)
	// The same entities again, a little later and from a little further round.
	var first, again []float64
	for _, c := range class.All {
		for k := range 60 {
			az := 360 * r.Float64()
			m := signature.For(c.ID, uint64(k))
			first = append(first, chip(m, look(az, 30), "taylor35", size)...)
			for _, d := range []float64{0.01, 0.1, 1, 5} {
				again = append(again, chip(m, look(az+d, 30), "taylor35", size)...)
			}
		}
	}
	save("same_first", first, false, n, 60, size)
	save("same_again", again, false, n, 60, 4, size)
}

// raw has scatterers of some looks and what the package makes of them.
func raw() {
	type look struct {
		Class, Pol, Window string
		Az, El, Band, RCS  float64
		Bin, Ref, Spread   float64
		Scatterers         [][5]float64
		Sigma              []float64
	}
	var o []look
	for i, id := range []string{"container_ship", "tanker", "tractor_trailer", "airliner", "helicopter", "car", "ferry", "fighter"} {
		for j, win := range []string{"rect", "hann", "hamming", "taylor35"} {
			l := signature.Look{Az: float64(17 + 41*i + 90*j), El: 15 + 10*float64(j), Frequency: f0, Bandwidth: 200e6, Pol: "HH"}
			m := signature.For(id, 4)
			rcs, p := m.Measure(l, win)
			q := look{id, l.Pol, win, l.Az, l.El, l.Bandwidth, rcs, p.Bin, p.Ref, p.Spread, nil, p.Sigma}
			for _, s := range m.Scatterers(l) {
				q.Scatterers = append(q.Scatterers, [5]float64{s.X, s.Y, s.Z, s.Sigma, s.Phase})
			}
			o = append(o, q)
		}
	}
	j, err := json.Marshal(o)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "raw.json"), j, 0o644); err != nil {
		log.Fatal(err)
	}
	// All parts that can be seen from anywhere above, at their best, for a map.
	for _, id := range []string{"container_ship", "tanker", "tractor_trailer", "airliner", "helicopter", "frigate"} {
		var x []float64
		for az := 0.0; az < 360; az += 10 {
			for _, el := range []float64{15, 35, 55} {
				for _, s := range signature.For(id, 11).Scatterers(signature.Look{Az: az, El: el, Frequency: f0, Pol: "HH"}) {
					x = append(x, s.X, s.Y, s.Z, s.Sigma)
				}
			}
		}
		save("parts_"+id, x, false, len(x)/4, 4)
	}
}

// fluctuation has the RCS at one frequency over tiny steps of aspect.
func fluctuation() {
	var x []float64
	for _, id := range []string{"bulk_carrier", "airliner", "tractor_trailer", "car"} {
		for v := range uint64(30) {
			m := signature.For(id, v)
			for i := range 400 {
				x = append(x, m.RCS(signature.Look{Az: 30 + float64(i)*0.05, El: 35, Frequency: f0, Pol: "HH"}))
			}
		}
	}
	save("fluctuation", x, false, 4, 30, 400)
}

// bands has the mean RCS over aspect from 5 to 17 GHz.
func bands() {
	var x []float64
	for _, c := range class.All {
		for f := 5e9; f < 17.1e9; f += 1e9 {
			s, n := 0.0, 0.0
			for v := range uint64(4) {
				for az := 1.0; az < 360; az += 3 {
					s += 10 * math.Log10(signature.For(c.ID, v).RCS(signature.Look{Az: az, El: 30, Frequency: f, Bandwidth: 100e6, Pol: "HH"}))
					n++
				}
			}
			x = append(x, s/n)
		}
	}
	save("bands", x, false, len(class.All), 13)
}
