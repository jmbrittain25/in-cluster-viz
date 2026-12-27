package signature

import (
	"math"
	"math/bits"
	"math/cmplx"
	"sync"
)

// plan holds the tables for transforms of n = 3·2^m points.
type plan struct {
	n       int
	rev     []int32
	turn    []complex128 // exp(-2πi j/n)
	undo    []float64    // 1 / spectrum of the kernel, for the frequencies in the band
	half    []complex128 // exp(-πi j/n): half a step in frequency
	windows sync.Map     // windowFunc's name to *weighted
}

var plans [24]struct {
	once sync.Once
	p    *plan
}

// planFor returns the plan of the smallest size that holds n points.
func planFor(n int) *plan {
	m := 3
	for 3<<m < n {
		m++
	}
	e := &plans[m]
	e.once.Do(func() { e.p = newPlan(m) })
	return e.p
}

const (
	taps = 6   // bins that a point is spread over
	fine = 256 // steps between bins in the kernel table
)

// beta is the best shape of the kernel for this width and oversampling (Beatty,
// Nishimura and Pauly 2005).
var beta = math.Pi * math.Sqrt(math.Pow(taps/oversample*(oversample-0.5), 2)-0.8)

// kernel has the weights of the taps for a point that lies i/fine bins after the
// third of them.
var kernel = func() *[fine + 2][taps]float64 {
	var t [fine + 2][taps]float64
	for i := range t {
		for j := range taps {
			x := (float64(j) - taps/2 + 1 - float64(i)/fine) / (taps / 2)
			if q := 1 - x*x; q >= 0 {
				t[i][j] = bessel0(beta*math.Sqrt(q)) / taps
			}
		}
	}
	return &t
}()

// bessel0 is the modified Bessel function I0.
func bessel0(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1.0; term > sum*1e-17; k++ {
		term *= x / 2 / k * (x / 2 / k)
		sum += term
	}
	return sum
}

func newPlan(m int) *plan {
	two := 1 << m
	n := 3 * two
	p := &plan{n: n, rev: make([]int32, two), turn: make([]complex128, n)}
	for i := range p.rev {
		p.rev[i] = int32(bits.Reverse32(uint32(i)) >> (32 - m))
	}
	for i := range p.turn {
		p.turn[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(n))
	}
	k := n * 2 / 3
	p.undo = make([]float64, k)
	for j := range p.undo {
		// The Fourier transform of the kernel at this frequency, cycles a bin.
		f := (float64(j-k/2) + 0.5) / float64(n)
		z := math.Sqrt(beta*beta - math.Pi*taps*f*math.Pi*taps*f) // real inside the band for this beta
		p.undo[j] = z / math.Sinh(z)
	}
	p.half = make([]complex128, n)
	for i := range p.half {
		p.half[i] = cmplx.Rect(1, -math.Pi*float64(i)/float64(n))
	}
	return p
}

// spread adds a point of strength v at a place given in bins, which must be at
// least half the kernel away from both ends.
func (p *plan) spread(grid []complex128, at float64, v complex128) {
	i := int(at)
	f := (at - float64(i)) * fine
	row := int(f)
	f -= float64(row)
	t, u := &kernel[row], &kernel[row+1]
	g := grid[i-taps/2+1:][:taps]
	for j := range g {
		w := t[j] + f*(u[j]-t[j])
		g[j] += complex(real(v)*w, imag(v)*w)
	}
}

// fft transforms x in place; tmp is as long as x.
func (p *plan) fft(x, tmp []complex128) {
	two := p.n / 3
	// Three transforms of every third point, then one step that joins them.
	for r := range 3 {
		y := tmp[r*two : (r+1)*two]
		for i, j := range p.rev {
			y[i] = x[int(j)*3+r]
		}
		for half := 1; half < two; half *= 2 {
			step := p.n / (2 * half)
			for s := 0; s < two; s += 2 * half {
				a, b := y[s:s+half], y[s+half:s+2*half]
				b = b[:len(a)]
				for i := range a {
					t := p.turn[i*step] * b[i]
					a[i], b[i] = a[i]+t, a[i]-t
				}
			}
		}
	}
	a, b, c := tmp[:two], tmp[two:2*two], tmp[2*two:3*two]
	const h = 0.8660254037844386
	for i := range two {
		v, w := p.turn[i]*b[i], p.turn[2*i]*c[i]
		s, d := v+w, v-w
		m := a[i] - complex(real(s)/2, imag(s)/2)
		q := complex(imag(d)*h, -real(d)*h) // -i·h·d
		x[i], x[i+two], x[i+2*two] = a[i]+s, m+q, m-q
	}
}

// weighted is a window sampled at the frequencies of a plan.
type weighted struct {
	w            []float64
	sum, squares float64
}

func (p *plan) window(f windowFunc) ([]float64, float64, float64) {
	if e, ok := p.windows.Load(f.name); ok {
		w := e.(*weighted)
		return w.w, w.sum, w.squares
	}
	k := p.n * 2 / 3
	w := &weighted{w: make([]float64, k)}
	for j := range w.w {
		v := f.at((float64(j)+0.5)/float64(k) - 0.5)
		w.w[j] = v
		w.sum += v
		w.squares += v * v
	}
	p.windows.Store(f.name, w)
	return w.w, w.sum, w.squares
}

// windowFunc is a weight over the band, x from -½ to ½.
type windowFunc = *namedWindow

type namedWindow struct {
	name string
	at   func(x float64) float64
}

var windowsByName = map[string]windowFunc{
	"rect": {"rect", func(float64) float64 { return 1 }},
	"hann": {"hann", func(x float64) float64 { return 0.5 + 0.5*math.Cos(2*math.Pi*x) }},
	"hamming": {"hamming", func(x float64) float64 {
		return 0.54 + 0.46*math.Cos(2*math.Pi*x)
	}},
	"taylor35": {"taylor35", taylor(5, 35)},
}

func windowFor(name string) windowFunc {
	if w := windowsByName[name]; w != nil {
		return w
	}
	panic("signature: no window " + name)
}

// taylor is the Taylor window with the given sidelobes below the peak in dB, of
// which nbar-1 on each side are level (Carrara, Goodman and Majewski 1995).
func taylor(nbar int, down float64) func(float64) float64 {
	a := math.Acosh(math.Pow(10, down/20)) / math.Pi
	nb := float64(nbar)
	s2 := nb * nb / (a*a + (nb-0.5)*(nb-0.5))
	f := make([]float64, nbar)
	for m := 1; m < nbar; m++ {
		num, den := 1.0, 1.0
		for i := 1; i < nbar; i++ {
			d := float64(i) - 0.5
			num *= 1 - float64(m*m)/(s2*(a*a+d*d))
			if i != m {
				den *= 1 - float64(m*m)/float64(i*i)
			}
		}
		f[m] = num / (2 * den)
		if m%2 == 0 {
			f[m] = -f[m]
		}
	}
	return func(x float64) float64 {
		v := 1.0
		for m := 1; m < nbar; m++ {
			v += 2 * f[m] * math.Cos(2*math.Pi*float64(m)*x)
		}
		return v
	}
}
