package geotiff

import (
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// The image is 600 by 600, bright in its left half. The encoder of multi-int-sim made it.
func sample(t testing.TB) []byte {
	b, err := os.ReadFile("testdata/half-bright.tif")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPreview(t *testing.T) {
	b := sample(t)
	if d, err := feed.Description(b); err != nil || string(d) != `{"id":"img-1","width":600}` {
		t.Errorf("description %q, %v", d, err)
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
	b := sample(t)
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
	f := sample(b)
	for b.Loop() {
		if _, err := Preview(f, 300, nil); err != nil {
			b.Fatal(err)
		}
	}
}
