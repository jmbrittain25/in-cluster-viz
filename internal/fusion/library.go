package fusion

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/signature"
)

// Looks is where a library learns what each class looks like: a model of
// reflections, or a store of labelled detections.
type Looks func(classID string, variant uint64, l signature.Look) signature.Profile

const (
	azBins  = 37 // every 5 degrees from the nose (0) to the tail (180); left mirrors right
	elBins  = 6  // every 15 degrees of elevation
	posBins = 48 // along the line of sight, over spread times the projected size
	spread  = 1.5
)

// Page is what one class looks like from one side: the mean and scatter of its
// total reflection, and how that is spread along the line of sight, relative to
// the size that the class has on that line.
type Page struct {
	Mean, SD float64 // dBsm
	Shape    [posBins]float32
	N        float64 // looks behind it
}

// Library holds a page for each class, side and elevation, for one bandwidth.
type Library struct {
	Bandwidth float64
	Pages     [][elBins][azBins]Page // by class; Other has none
}

// Projected is the length of a box of this size along a line of sight.
func Projected(length, width, height, az, el float64) float64 {
	sa, ca := math.Sincos(az * math.Pi / 180)
	se, ce := math.Sincos(el * math.Pi / 180)
	return (length*math.Abs(ca)+width*math.Abs(sa))*ce + height*math.Abs(se)
}

// BuildLibrary asks a model for looks at made-up members of every class.
// variants must not be those of entities to be recognised later.
func BuildLibrary(looks Looks, frequency, bandwidth float64, perPage int, seed uint64) *Library {
	n := len(Classes) - 1
	lib := &Library{Bandwidth: bandwidth, Pages: make([][elBins][azBins]Page, n)}
	var wg sync.WaitGroup
	gate := make(chan struct{}, 4)
	for c := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			r := rand.New(rand.NewPCG(seed, uint64(c)))
			k := &Classes[c]
			for e := range elBins {
				for a := range azBins {
					var acc pageSum
					for range perPage {
						az := math.Abs(float64(a)*5 + (r.Float64()-0.5)*7)
						if az > 180 {
							az = 360 - az
						}
						if r.IntN(2) == 0 {
							az = -az
						}
						el := (float64(e) + r.Float64()) * 15
						p := looks(k.ID, r.Uint64()|1<<63, signature.Look{Az: az, El: el, Frequency: frequency, Bandwidth: bandwidth, Pol: "HH"})
						acc.add(p.Sigma, p.Bin, 1/p.Spread, Projected(k.Length, k.Width, k.Height, az, el), 1)
					}
					lib.Pages[c][e][a] = acc.page()
				}
			}
		}()
	}
	wg.Wait()
	return lib
}

// pageSum gathers looks for one page.
type pageSum struct {
	n, m, m2 float64
	shape    [posBins]float64
}

// add takes one look. gain times the sum of the bins is the total in m².
func (s *pageSum) add(sigma []float64, bin, gain, size, w float64) {
	total := 0.0
	for _, v := range sigma {
		total += max(v, 0)
	}
	if total <= 0 {
		return
	}
	db := 10 * math.Log10(total*gain)
	s.n += w
	s.m += w * db
	s.m2 += w * db * db
	// Around the middle of the reflection: where the radar puts its reference
	// point is not known well enough.
	mid := centroid(sigma)
	per := size * spread / posBins
	for i, v := range sigma {
		// Spread each bin over the positions that it covers.
		lo := ((float64(i)-0.5-mid)*bin)/per + posBins/2
		hi := ((float64(i)+0.5-mid)*bin)/per + posBins/2
		for k := max(0, int(lo)); k <= int(hi) && k < posBins; k++ {
			o := min(hi, float64(k+1)) - max(lo, float64(k))
			if o > 0 {
				s.shape[k] += w * max(v, 0) / total * o / (hi - lo)
			}
		}
	}
}

func (s *pageSum) page() Page {
	if s.n == 0 {
		return Page{Mean: 10, SD: 15}
	}
	p := Page{Mean: math.Round(s.m/s.n*100) / 100, N: s.n}
	p.SD = math.Round(math.Sqrt(max(1, s.m2/s.n-s.m/s.n*s.m/s.n))*100) / 100
	t := 0.0
	for _, v := range s.shape {
		t += v
	}
	for i, v := range s.shape {
		p.Shape[i] = float32(math.Round(v/max(t, 1e-12)*2e4) / 2e4) // finer steps only cost space
	}
	return p
}

func centroid(sigma []float64) float64 {
	s, m := 0.0, 0.0
	for i, v := range sigma {
		s += max(v, 0)
		m += max(v, 0) * float64(i)
	}
	if s <= 0 {
		return float64(len(sigma)) / 2
	}
	return m / s
}

// Look is a detection made ready for comparison: its profile cut down to where
// the target is, in m².
type Look struct {
	Sigma []float64
	Bin   float64
	Noise float64 // m² in one bin
	RCS   float64 // dBsm, of the whole target
	Err   float64 // dB
	Az    float64 // degrees from the nose, 0 to 180
	El    float64
	Doubt float64 // one sigma of Az
}

// Prepare reads the profile of a detection whose target heads along course
// (radians from north), known to within doubt.
func Prepare(d *feed.Detection, course, doubt float64) Look {
	l := Look{Bin: d.HRR.BinSpacing, Noise: math.Pow(10, d.HRR.Noise/10), RCS: d.RCS, Err: d.RCSSigma, El: clamp(d.Grazing, 0, 89.9)}
	az := math.Mod(d.LookBearing-course*180/math.Pi+720, 360)
	if az > 180 {
		az = 360 - az
	}
	l.Az, l.Doubt = az, doubt*180/math.Pi
	p := make([]float64, len(d.HRR.Profile))
	for i, v := range d.HRR.Profile {
		p[i] = math.Pow(10, float64(v)/10)
	}
	// Keep the stretch between the outermost strong bins, and some around it.
	level := 6 * l.Noise
	lo, hi := -1, -1
	for i, v := range p {
		if v > level {
			if lo < 0 {
				lo = i
			}
			hi = i
		}
	}
	if lo < 0 {
		return l
	}
	pad := 3 + (hi-lo)/6
	lo, hi = max(0, lo-pad), min(len(p)-1, hi+pad)
	l.Sigma = p[lo : hi+1]
	if k := (len(l.Sigma) + mostBins - 1) / mostBins; k > 1 {
		var o []float64
		for i := 0; i < len(l.Sigma); i += k {
			s := 0.0
			for j := range k {
				if i+j < len(l.Sigma) {
					s += l.Sigma[i+j]
				} else {
					s += l.Noise
				}
			}
			o = append(o, s)
		}
		l.Sigma, l.Bin, l.Noise = o, l.Bin*float64(k), l.Noise*float64(k)
	}
	return l
}

// tail makes the spread of a bin's power around its mean: an exponential whose
// mean is itself uncertain, because no two members of a class are the same.
const tail = 3

// mostBins is how many bins of a look are compared. Long targets have more: then
// neighbours are added up, which loses little, as templates are not finer.
const mostBins = 40

// Evidence compares a look with every cell. trust below 1 makes up for what
// the library gets wrong; it is learned (Learned.HRRTrust).
func (lib *Library) Evidence(l *Look, trust float64) Evidence {
	e := NewEvidence()
	off := []float64{0}
	w := []float64{0}
	if l.Doubt > 5 {
		d := min(l.Doubt, 60) * 1.2
		off, w = []float64{-d, 0, d}, []float64{math.Log(0.25), math.Log(0.5), math.Log(0.25)}
	}
	var mid, total float64
	if len(l.Sigma) > 0 {
		clean := make([]float64, len(l.Sigma))
		for i, v := range l.Sigma {
			clean[i] = max(0, v-l.Noise)
			if v < 4*l.Noise {
				clean[i] = 0
			}
			total += clean[i]
		}
		mid = centroid(clean)
	}
	var cum [posBins + 1]float64
	el := min(elBins-1, int(l.El/15))
	for c := range Classes {
		first := c * len(scales)
		if Classes[c].ID == Other {
			for j := range scales {
				e[first+j] = gauss(l.RCS-10, 15) + trust*flatShape(l, total, mid, Cells[first+j].Length)
			}
			continue
		}
		var best [len(scales)]float64
		for j := range best {
			best[j] = math.Inf(-1)
		}
		for k, o := range off {
			az := math.Abs(l.Az + o)
			if az > 180 {
				az = 360 - az
			}
			p := &lib.Pages[c][el][min(azBins-1, int(az/5+0.5))]
			for i, v := range p.Shape {
				cum[i+1] = cum[i] + float64(v)
			}
			for j, s := range scales {
				cell := &Cells[first+j]
				sd := math.Hypot(math.Hypot(p.SD, l.Err), 1)
				v := w[k] + robust(l.RCS-p.Mean-20*math.Log10(s), sd, 0.03, 60)
				if total > 0 {
					v += trust * shapeFit(l, total, mid, &cum, Projected(cell.Length, cell.Width, cell.Height, az, l.El))
				}
				best[j] = addLog(best[j], v)
			}
		}
		copy(e[first:], best[:])
	}
	return e
}

func addLog(a, b float64) float64 {
	if a < b {
		a, b = b, a
	}
	if b-a < -30 {
		return a
	}
	return a + math.Log1p(math.Exp(b-a))
}

// shapeFit is the log likelihood of a profile, if the mean of the class has
// this size on the line of sight. The middle may be off by a few bins.
func shapeFit(l *Look, total, mid float64, cum *[posBins + 1]float64, size float64) float64 {
	per := size * spread / posBins
	at := func(x float64) float64 { // share of the reflection before x metres from the middle
		k := x/per + posBins/2
		if k <= 0 {
			return 0
		}
		if k >= posBins {
			return cum[posBins]
		}
		i := int(k)
		return cum[i] + (k-float64(i))*(cum[i+1]-cum[i])
	}
	best := math.Inf(-1)
	for _, sh := range [3]float64{-0.06, 0, 0.06} {
		// The sum of -log m - (tail+1) log(1+v/m), with few calls of the logarithm.
		ll, prod := 0.0, 1.0
		before := at((-0.5-mid)*l.Bin + sh*size)
		for i, v := range l.Sigma {
			next := at((float64(i)+0.5-mid)*l.Bin + sh*size)
			m := (total*(next-before) + l.Noise) * (tail - 1)
			before = next
			x := 1 + v/m
			x *= x
			prod *= m * x * x
			if i%8 == 7 {
				ll -= math.Log(prod)
				prod = 1
			}
		}
		ll -= math.Log(prod)
		best = max(best, ll)
	}
	return best + float64(len(l.Sigma))*math.Log(tail)
}

func flatShape(l *Look, total, mid, size float64) float64 {
	if total <= 0 {
		return 0
	}
	var cum [posBins + 1]float64
	for i := range cum {
		cum[i] = clamp((float64(i)/posBins-0.5)*spread+0.5, 0, 1)
	}
	return shapeFit(l, total, mid, &cum, size)
}
