package imagery

import (
	"math"
	"math/bits"
	"math/rand/v2"
	"sync"
)

// texture is a square of noise that repeats in both directions, with mean 0 and
// variance 1. Its side is texSide values.
type texture []float32

const (
	texSide = 1024
	texMask = texSide - 1
)

// synth makes a texture with a given spectrum: power by wave number, in cycles
// a side.
func synth(seed uint64, power func(kx, ky float64) float64) texture {
	r := rand.New(rand.NewPCG(seed, 77))
	f := make([]complex64, texSide*texSide)
	for y := range texSide {
		for x := range texSide {
			kx, ky := float64((x+texSide/2)&texMask-texSide/2), float64((y+texSide/2)&texMask-texSide/2)
			a := math.Sqrt(power(kx, ky))
			f[y*texSide+x] = complex64(complex(a*r.NormFloat64(), a*r.NormFloat64()))
		}
	}
	f[0] = 0
	fft2(f)
	t := make(texture, len(f))
	sum := 0.0
	for i, v := range f {
		t[i] = real(v)
		sum += float64(real(v)) * float64(real(v))
	}
	k := float32(1 / math.Sqrt(sum/float64(len(f))))
	for i := range t {
		t[i] *= k
	}
	return t
}

// fft2 transforms a square in place, rows and then columns.
func fft2(f []complex64) {
	var w [texSide / 2]complex64
	for i := range w {
		s, c := math.Sincos(2 * math.Pi * float64(i) / texSide)
		w[i] = complex(float32(c), float32(s))
	}
	line := func(v []complex64) {
		for i := range v {
			if j := int(bits.Reverse16(uint16(i)) >> (16 - 10)); j > i {
				v[i], v[j] = v[j], v[i]
			}
		}
		for n := 2; n <= texSide; n *= 2 {
			step := texSide / n
			for i := 0; i < texSide; i += n {
				a, b := v[i:i+n/2], v[i+n/2:i+n]
				for j := range a {
					t := b[j] * w[j*step]
					a[j], b[j] = a[j]+t, a[j]-t
				}
			}
		}
	}
	turn := func() {
		for y := range texSide {
			for x := range y {
				f[y*texSide+x], f[x*texSide+y] = f[x*texSide+y], f[y*texSide+x]
			}
		}
	}
	for range 2 {
		for y := range texSide {
			line(f[y*texSide:][:texSide])
		}
		turn()
	}
}

// at reads between the values.
func (t texture) at(x, y float64) float32 {
	fx, fy := math.Floor(x), math.Floor(y)
	i, j := int(fx), int(fy)
	u, v := float32(x-fx), float32(y-fy)
	r0, r1 := t[(j&texMask)*texSide:][:texSide], t[((j+1)&texMask)*texSide:][:texSide]
	a := r0[i&texMask]*(1-u) + r0[(i+1)&texMask]*u
	b := r1[i&texMask]*(1-u) + r1[(i+1)&texMask]*u
	return a*(1-v) + b*v
}

// The textures that every image shares.
type textures struct {
	fractal texture // the same at every scale, as soil and clouds are
	grain   texture // fine
	crowns  texture // height of tree tops, 0 to 1, at 0.25 m
}

var shared = sync.OnceValue(func() *textures {
	t := &textures{}
	t.fractal = synth(1, func(x, y float64) float64 { return math.Pow(x*x+y*y+4, -1.35) })
	t.grain = synth(2, func(x, y float64) float64 { return math.Exp(-(x*x + y*y) / (260 * 260)) })
	t.crowns = crowns()
	return t
})

// crowns places tree tops of 5 to 11 m close together.
func crowns() texture {
	r := rand.New(rand.NewPCG(3, 3))
	t := make(texture, texSide*texSide)
	for range 1500 {
		cx, cy, rad := r.IntN(texSide), r.IntN(texSide), 10+12*r.Float64()
		top := float32(0.6 + 0.4*r.Float64())
		for y := -int(rad); y <= int(rad); y++ {
			for x := -int(rad); x <= int(rad); x++ {
				d := float64(x*x+y*y) / (rad * rad)
				if d < 1 {
					p := &t[((cy+y)&texMask)*texSide+(cx+x)&texMask]
					*p = max(*p, top*float32(math.Sqrt(1-d)))
				}
			}
		}
	}
	return t
}

// quick is a small random source for noise in every pixel, much faster than the
// ones of the standard library.
type quick uint64

func (q *quick) next() uint64 {
	*q += 0x9e3779b97f4a7c15
	z := uint64(*q)
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

// normals is a table of normal deviates; four 16-bit indices come from one draw.
var normals = sync.OnceValue(func() *[1 << 16]float32 {
	var t [1 << 16]float32
	for i := range t {
		t[i] = float32(math.Sqrt2 * math.Erfinv(2*(float64(i)+0.5)/float64(len(t))-1))
	}
	return &t
})
