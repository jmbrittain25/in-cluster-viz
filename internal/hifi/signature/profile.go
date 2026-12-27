package signature

import (
	"math"
	"sync"
)

// oversample is how many bins there are for each resolution cell c/(2B).
const oversample = 1.5

// spare is how many bins a profile has beyond the entity on both sides, for the
// sidelobes of its ends.
const spare = 6

// Profile is reflected power by range, without noise. It is the discrete
// Fourier transform of the windowed response over the band, scaled so that a
// lone point scatterer of σ m² that is in the middle of a bin peaks at σ. The
// sum of all bins is then Spread times the RCS averaged over the band with the
// square of the window as weight, which for rect is what RCS returns.
type Profile struct {
	Bin    float64   // metres between bins
	Ref    float64   // the bin of the entity's reference point
	Sigma  []float64 // m² in each bin, nearest to the radar first
	Spread float64   // sum of the bins for a lone scatterer of 1 m²
}

// echo is a part as seen in one look.
type echo struct {
	p     vec
	near  float64 // metres towards the radar from the reference point
	amp   float64 // √m²
	phase float64 // own phase; that of the place comes on top
}

type workspace struct {
	echoes []echo
	grid   []complex128
	swap   []complex128
}

var work = sync.Pool{New: func() any { return &workspace{} }}

// see lists the parts that are visible in a look.
func (m *Model) see(l Look, w *workspace) {
	s := newScene(l)
	w.echoes = w.echoes[:0]
	view := m.shape.view(l.Az, l.El)
	for i := range m.shape.parts {
		seen := view.of(i)
		if seen == 0 {
			continue
		}
		q := &m.shape.parts[i]
		sigma, sign, at := q.echo(&s)
		if sigma < 1e-9 {
			continue
		}
		e := echo{}
		h := mix(m.seed + uint64(i)*0x9e3779b97f4a7c15 + s.seedShift)
		if q.flat {
			if sign < 0 {
				e.phase = math.Pi
			}
		} else {
			e.phase = 2 * math.Pi * unit(h)
			sigma *= 0.6 + 0.8*float64(h&1023)/1023
		}
		e.amp = seen * math.Sqrt(sigma)
		e.p = vec{at[0] * m.scale[0], at[1] * m.scale[1], at[2] * m.scale[2]}
		e.near = s.u.dot(e.p)
		w.echoes = append(w.echoes, e)
	}
}

// span is how far the entity reaches towards the radar and away from it.
func (m *Model) span(l Look) (near, far float64) {
	x, y, z := l.Unit()
	lo, hi := m.shape.lo, m.shape.hi
	for i, u := range [3]float64{x, y, z} {
		a, b := u*lo[i]*m.scale[i], u*hi[i]*m.scale[i]
		near += max(a, b)
		far += min(a, b)
	}
	return near, far
}

// Extent is the length of the entity along the line of sight, in metres: about
// L|cos az cos el| + W|sin az cos el| + H sin el.
func (m *Model) Extent(l Look) float64 {
	near, far := m.span(l)
	return near - far
}

// RCS is the radar cross-section in m², averaged over the band.
func (m *Model) RCS(l Look) float64 {
	w := work.Get().(*workspace)
	defer work.Put(w)
	rcs, _ := m.measure(l, nil, w)
	return rcs
}

// Profile is the high range resolution profile over the band, for a radar that
// uses the named window (rect, hann, hamming or taylor35).
func (m *Model) Profile(l Look, window string) Profile {
	_, p := m.Measure(l, window)
	return p
}

// Measure gives the RCS and the profile of one look for the price of one.
func (m *Model) Measure(l Look, window string) (float64, Profile) {
	w := work.Get().(*workspace)
	defer work.Put(w)
	return m.measure(l, windowFor(window), w)
}

// Response is the complex field, √m², at n frequencies over the band: at the
// centres of n equal parts. The phase is relative to the reference point.
func (m *Model) Response(l Look, n int) []complex128 {
	w := work.Get().(*workspace)
	defer work.Put(w)
	m.see(l, w)
	o := make([]complex128, n)
	for i := range o {
		f := l.Frequency + l.Bandwidth*((float64(i)+0.5)/float64(n)-0.5)
		for _, e := range w.echoes {
			s, c := math.Sincos(e.phase + 4*math.Pi*f/c0*e.near)
			o[i] += complex(e.amp*c, e.amp*s)
		}
	}
	return o
}

func (m *Model) measure(l Look, win windowFunc, w *workspace) (float64, Profile) {
	m.see(l, w)
	if l.Bandwidth <= 0 {
		var re, im float64
		for _, e := range w.echoes {
			s, c := math.Sincos(e.phase + 4*math.Pi*l.Frequency/c0*e.near)
			re, im = re+e.amp*c, im+e.amp*s
		}
		return re*re + im*im, Profile{}
	}
	bin := c0 / (2 * l.Bandwidth) / oversample
	near, far := m.span(l)
	for _, e := range w.echoes { // a specular point may lie a little outside
		near, far = max(near, e.near), min(far, e.near)
	}
	first := int(math.Floor(-near/bin)) - spare
	last := int(math.Ceil(-far/bin)) + spare
	pl := planFor(last - first + 1)
	n := pl.n
	if cap(w.grid) < n {
		w.grid, w.swap = make([]complex128, n), make([]complex128, n)
	}
	grid, swap := w.grid[:n], w.swap[:n]
	clear(grid)

	// The sum over scatterers at each of the n/oversample frequencies is a
	// Fourier transform of points between the bins. Each point is spread over
	// the nearest bins with a Kaiser-Bessel kernel, whose own spectrum is
	// divided out after the FFT (Fessler and Sutton 2003). This is the direct
	// sum to within about 1e-4 and many times as fast.
	k0 := 4 * math.Pi * l.Frequency / c0
	for i := range w.echoes {
		e := &w.echoes[i]
		s, c := math.Sincos(e.phase + k0*e.near)
		pl.spread(grid, -e.near/bin-float64(first), complex(e.amp*c, e.amp*s))
	}
	// The frequencies are the centres of k equal parts of the band, so half a
	// step off the FFT's own. A turn that grows with the bin makes up for it.
	for i := range grid {
		grid[i] *= pl.half[i]
	}
	pl.fft(grid, swap)
	k := n * 2 / 3
	mean := 0.0
	for j := range k {
		at := j - k/2
		if at < 0 {
			at += n
		}
		grid[at] *= complex(pl.undo[j], 0)
		v := grid[at]
		mean += real(v)*real(v) + imag(v)*imag(v)
	}
	rcs := mean / float64(k)
	if win == nil {
		return rcs, Profile{}
	}
	weights, sum, squares := pl.window(win)
	for j := range k {
		at := j - k/2
		if at < 0 {
			at += n
		}
		// The way back needs the inverse FFT, which is the FFT of the conjugate
		// as far as power goes.
		v := grid[at]
		grid[at] = complex(real(v)*weights[j], -imag(v)*weights[j])
	}
	clear(grid[k/2 : n-k/2])
	pl.fft(grid, swap)
	size := last - first + 1
	p := Profile{Bin: bin, Ref: float64(-first), Sigma: make([]float64, size), Spread: float64(n) * squares / (sum * sum)}
	for i := range p.Sigma {
		v := grid[i]
		p.Sigma[i] = (real(v)*real(v) + imag(v)*imag(v)) / (sum * sum)
	}
	return rcs, p
}
