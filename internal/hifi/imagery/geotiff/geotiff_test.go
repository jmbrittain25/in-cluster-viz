package geotiff

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

func noise(w, h, bits int) *Image {
	r := rand.New(rand.NewPCG(1, 2))
	m := &Image{Width: w, Height: h, Bits: bits, Pix: make([]uint16, w*h), Affine: [6]float64{33, 1e-5, 0, 35, 0, -1e-5}, Description: []byte(`{"id":"img-1","width":7}`)}
	for i := range m.Pix {
		m.Pix[i] = uint16(r.IntN(1 << bits))
	}
	return m
}

func TestRoundTrip(t *testing.T) {
	for _, bits := range []int{11, 16} {
		m := noise(700, 515, bits)
		if bits == 16 {
			m.Affine = [6]float64{33, 1e-5, 2e-6, 35, 3e-6, -1e-5}
		}
		b, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		o, err := Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(o.Pix, m.Pix) || o.Affine != m.Affine || o.Bits != bits || string(o.Description) != string(m.Description) {
			t.Errorf("%d bits: not the same after reading", bits)
		}
		if d, err := feed.Description(b); err != nil || string(d) != string(m.Description) {
			t.Errorf("description %q, %v", d, err)
		}
	}
}

func TestPreview(t *testing.T) {
	m := noise(600, 600, 11)
	for i := range m.Pix { // the left half is bright
		m.Pix[i] = m.Pix[i]/8 + 100
		if i%600 < 300 {
			m.Pix[i] += 900
		}
	}
	b, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		box  *[4]int
		max  int
		side int
	}{{nil, 200, 200}, {nil, 1000, 600}, {&[4]int{250, 100, 350, 200}, 400, 100}, {&[4]int{-50, -50, 100, 100}, 50, 50}} {
		p, err := Preview(b, c.max, c.box)
		if err != nil {
			t.Fatal(err)
		}
		if r := p.Bounds(); r.Dx() != c.side || r.Dy() != c.side {
			t.Errorf("preview of %v is %v", c.box, r)
		}
	}
	p, _ := Preview(b, 100, &[4]int{250, 100, 350, 200})
	l, _, _, _ := p.At(10, 50).RGBA()
	r, _, _, _ := p.At(90, 50).RGBA()
	if l < 2*r {
		t.Error("the bright side is not bright", l, r)
	}
	if _, err := Preview(b, 100, &[4]int{700, 0, 800, 100}); err == nil {
		t.Error("made a preview of nothing")
	}
}

// Files come from a store that others can write to.
func TestBrokenFiles(t *testing.T) {
	b, err := Encode(noise(300, 300, 11))
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(5, 5))
	for range 3000 {
		c := slices.Clone(b)
		for range 1 + r.IntN(4) {
			c[r.IntN(500)] = byte(r.IntN(256))
		}
		Preview(c[:len(c)-r.IntN(2)*r.IntN(len(c))], 100, nil) // must not panic
	}
}

func BenchmarkPreview(b *testing.B) {
	f, err := Encode(noise(3072, 3072, 10))
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := Preview(f, 1024, nil); err != nil {
			b.Fatal(err)
		}
	}
}
