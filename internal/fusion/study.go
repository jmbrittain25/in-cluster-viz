package fusion

import (
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// The library of what classes look like starts from physics and gets better with
// use. Entities that report what they are teach it: their detections are looks
// with a label. No truth is needed, and none is used.

// Study gathers labelled looks.
type Study struct {
	libs Libraries
	sums [][][elBins][azBins]pageSum
	Seen float64
}

func NewStudy(libs Libraries) *Study {
	s := &Study{libs: libs}
	for range libs {
		s.sums = append(s.sums, make([][elBins][azBins]pageSum, len(Classes)))
	}
	return s
}

// Stated gives the shares of the classes by the entity's own word alone. What
// the radar made of it stays out: a library must not teach itself.
func (s *Stream) Stated(prior Evidence) []float64 { return s.said.Beliefs(prior).Class }

const physicsLooks = 12 // looks that physics is worth, for one page

// See takes one detection of an entity whose class is stated.
func (s *Study) See(d *feed.Detection, course, doubt float64, class []float64, w float64) {
	l := Prepare(d, course, doubt)
	if l.Doubt > 15 || len(l.Sigma) == 0 {
		return
	}
	lib := s.libs.For(d.HRR.Bandwidth)
	n := 0
	for s.libs[n] != lib {
		n++
	}
	clean, total := make([]float64, len(l.Sigma)), 0.0
	for i, v := range l.Sigma {
		if v > 4*l.Noise {
			clean[i] = v - l.Noise
			total += clean[i]
		}
	}
	if total == 0 {
		return
	}
	gain := math.Pow(10, l.RCS/10) / total
	el, az := min(elBins-1, int(l.El/15)), min(azBins-1, int(l.Az/5+0.5))
	for c, p := range class {
		if p < 0.05 || Classes[c].ID == Other {
			continue
		}
		k := &Classes[c]
		s.sums[n][c][el][az].add(clean, l.Bin, gain, Projected(k.Length, k.Width, k.Height, l.Az, l.El), p*w)
	}
	s.Seen += w
}

// Libraries mixes what was seen into what was assumed. A class that was seen
// from some sides only is corrected on the others by its mean error, and one that
// was never seen by the mean error of all: that takes out what the radar's
// calibration gets wrong.
func (s *Study) Libraries() Libraries {
	var out Libraries
	for n, lib := range s.libs {
		o := &Library{Bandwidth: lib.Bandwidth, Pages: make([][elBins][azBins]Page, len(lib.Pages))}
		off, weight := make([]float64, len(lib.Pages)), make([]float64, len(lib.Pages))
		var all, classes float64
		for c := range lib.Pages {
			for e := range elBins {
				for a := range azBins {
					if q := &s.sums[n][c][e][a]; q.n > 0 {
						off[c] += q.m - q.n*lib.Pages[c][e][a].Mean
						weight[c] += q.n
					}
				}
			}
			if weight[c] > 0 {
				w := weight[c] / (weight[c] + physicsLooks)
				all += w * off[c] / weight[c]
				classes += w
			}
		}
		all /= classes + 2 // a few classes that need no correction, to be careful
		for c := range lib.Pages {
			d := (off[c] + physicsLooks*all) / (weight[c] + physicsLooks)
			for e := range elBins {
				for a := range azBins {
					p := lib.Pages[c][e][a]
					if Classes[c].ID != Other {
						p.Mean += d
					}
					if q := &s.sums[n][c][e][a]; q.n > 0 {
						t := physicsLooks + q.n
						m := (physicsLooks*p.Mean + q.m) / t
						v := (physicsLooks*(p.SD*p.SD+p.Mean*p.Mean)+q.m2)/t - m*m
						p.Mean, p.SD, p.N = m, math.Sqrt(max(1, v)), p.N+q.n
						sum := 0.0
						for _, x := range q.shape {
							sum += x
						}
						if sum > 0 {
							for i := range p.Shape {
								p.Shape[i] = float32((physicsLooks*float64(p.Shape[i]) + q.n*q.shape[i]/sum) / t)
							}
						}
					}
					o.Pages[c][e][a] = p
				}
			}
		}
		out = append(out, o)
	}
	return out
}

// Wrong spoils libraries on purpose, to see how much depends on them: each class
// is brighter or darker than it should be, longer or shorter, and differently
// from each side. by is one sigma of the error in decibels; lengths are off by
// 4 % for each of them.
func (l Libraries) Wrong(by float64, seed uint64) Libraries {
	r := rand.New(rand.NewPCG(seed, 5))
	bias, stretch := make([]float64, len(Classes)), make([]float64, len(Classes))
	for c := range Classes {
		bias[c], stretch[c] = by*r.NormFloat64()+by/2, math.Exp(0.04*by*r.NormFloat64())
	}
	var out Libraries
	for _, lib := range l {
		o := &Library{Bandwidth: lib.Bandwidth, Pages: make([][elBins][azBins]Page, len(lib.Pages))}
		for c := range lib.Pages {
			wave := by / 2 * r.NormFloat64()
			phase := 6 * r.Float64()
			for e := range elBins {
				for a := range azBins {
					p := lib.Pages[c][e][a]
					was := p.Shape
					if Classes[c].ID != Other {
						p.Mean += bias[c] + wave*math.Sin(float64(a)/4+phase)
						sum := float32(0)
						for i := range p.Shape {
							x := int(math.Round((float64(i)-posBins/2)/stretch[c] + posBins/2))
							p.Shape[i] = 0
							if x >= 0 && x < posBins {
								p.Shape[i] = was[x]
							}
							sum += p.Shape[i]
						}
						for i := range p.Shape {
							p.Shape[i] /= max(sum, 1e-9)
						}
					}
					o.Pages[c][e][a] = p
				}
			}
		}
		out = append(out, o)
	}
	return out
}
