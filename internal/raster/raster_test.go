package raster

import (
	"bytes"
	"image"
	"image/png"
	"math/rand"
	"testing"
)

func alphaAt(c *Canvas, x, y int) uint8 { return c.Pix[(y*c.W+x)*4+3] }

func TestLineDoesNotBlendOverItself(t *testing.T) {
	c := New(40, 40)
	c.Line([]Point{{5, 20}, {20, 20}, {35, 20}}, Stroke{Width: 4, Color: Hex(0xffffff), Alpha: 0.5})
	if a, b := alphaAt(c, 10, 20), alphaAt(c, 20, 20); a != b || a < 120 || a > 130 {
		t.Errorf("joint %d, middle %d", b, a)
	}
	if alphaAt(c, 20, 30) != 0 {
		t.Error("ink far from the line")
	}
}

func TestPolygonClipping(t *testing.T) {
	c := New(20, 20)
	c.Polygon([][]Point{{{-1e6, -1e6}, {1e6, -1e6}, {1e6, 10}, {-1e6, 10}}}, Hex(0xff0000), 1)
	if alphaAt(c, 10, 5) != 255 || alphaAt(c, 10, 15) != 0 {
		t.Errorf("half plane: %d %d", alphaAt(c, 10, 5), alphaAt(c, 10, 15))
	}
}

func TestDashLeavesGaps(t *testing.T) {
	c := New(100, 10)
	c.Line([]Point{{0, 5}, {100, 5}}, Stroke{Width: 2, Color: Hex(0xffffff), Alpha: 1, Dash: []float64{10, 10}})
	if alphaAt(c, 5, 5) != 255 || alphaAt(c, 15, 5) != 0 || alphaAt(c, 25, 5) != 255 {
		t.Error("dash pattern wrong")
	}
}

func TestPNGRoundTrip(t *testing.T) {
	check := func(name string, c *Canvas, small bool, near int) {
		rect := image.Rect(0, 0, c.W, c.H)
		src := &image.RGBA{Pix: bytes.Clone(c.Pix), Stride: c.W * 4, Rect: rect}
		img, err := png.Decode(bytes.NewReader(c.PNG(small)))
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < c.H; y++ {
			for x := 0; x < c.W; x++ {
				r, g, b, a := img.At(x, y).RGBA()
				p := src.RGBAAt(x, y)
				for i, d := range [4]int{int(r>>8) - int(p.R), int(g>>8) - int(p.G), int(b>>8) - int(p.B), int(a>>8) - int(p.A)} {
					if d < -near || d > near {
						t.Fatalf("%s: pixel %d,%d channel %d is off by %d", name, x, y, i, d)
					}
				}
			}
		}
	}
	draw := func(c *Canvas) *Canvas {
		c.Disc(20, 20, 8, Hex(0xe76624), 1)
		c.Line([]Point{{0, 0}, {63, 39}}, Stroke{Width: 2, Color: Hex(0x338ced), Alpha: 0.5})
		return c
	}
	filled := New(64, 40)
	filled.Fill(Hex(0x212a33))
	check("few colours", draw(New(64, 40)), false, 1)
	check("few colours, opaque", draw(filled), false, 1)
	many := New(256, 20)
	for i := 0; i < 256*20; i++ {
		many.blend(i, RGB{uint8(i), uint8(i / 256 * 10), 90}, 255)
	}
	check("many colours", many, false, 0)
	many = New(256, 20)
	for i := 0; i < 256*20; i++ {
		many.blend(i, RGB{uint8(i), uint8(i / 256 * 10), 90}, uint32(55+i/26))
	}
	check("many colours, clear", many, false, 1)
	check("many colours, small", draw(many), true, 40)
}

func BenchmarkEllipses10k(b *testing.B) {
	c := New(1920, 1080)
	r := rand.New(rand.NewSource(1))
	for b.Loop() {
		for i := 0; i < 10000; i++ {
			pts := EllipsePoints(r.Float64()*1920, r.Float64()*1080, 12, 6, r.Float64()*3, 24)
			c.Line(pts, Stroke{Width: 1, Color: Hex(0x3388ff), Alpha: 0.7})
		}
	}
}

func BenchmarkPNG1080(b *testing.B) {
	c := New(1920, 1080)
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 5000; i++ {
		c.Disc(r.Float64()*1920, r.Float64()*1080, 3, Hex(0x3388ff), 0.7)
	}
	for b.Loop() {
		c.PNG(true)
	}
}
