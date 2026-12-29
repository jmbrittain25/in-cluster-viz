package imagery

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery/geotiff"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

func apron(side float64, more ...world.Shape) *world.Site {
	return &world.Site{ID: "T", Name: "Test", Kind: world.Airfield, Shapes: append([]world.Shape{{Kind: "apron", Poly: box(0, 0, side, side)}}, more...)}
}

func sea(side float64) *world.Site {
	return &world.Site{ID: "T", Name: "Test", Kind: world.Port, Shapes: []world.Shape{{Kind: "water", Poly: box(0, 0, side, side)}}}
}

// Where something at a height appears must be where the line of sight through it
// meets the ground (a camera), or where its distance is found on the ground (a radar).
func TestGeometry(t *testing.T) {
	for _, kind := range []string{optical, sar} {
		for _, bearing := range []float64{10, 100, 200, 290} {
			st := apron(100)
			s := tryScene(kind, st, 1000, 0.5, bearing, 32, 30, 150, 0)
			for _, h := range []float64{0, 12, 40} {
				e, n := 180.0, -130.0
				lon, lat := s.lonlat(e, n)
				p := geo.ToECEF(lon, lat, h)
				le, ln := s.lean(h)
				x, y := s.pixel(e+le, n+ln)
				glon, glat := s.toGround(x, y)
				g := geo.ToECEF(glon, glat, 0)
				if kind == optical {
					// Follow the ray down to height 0.
					d := p.Sub(s.look.pos)
					d = d.Scale(1 / d.Norm())
					q := p
					for range 20 {
						_, _, alt := geo.FromECEF(q)
						up := geo.Vec3(geo.ENU(lon, lat)[2])
						q = q.Add(d.Scale(alt / -d.Dot(up)))
					}
					if miss := q.Sub(g).Norm(); miss > 0.1 {
						t.Errorf("camera at %v: a point %v m up is %.2f m off", bearing, h, miss)
					}
				} else if miss := p.Sub(s.look.pos).Norm() - g.Sub(s.look.pos).Norm(); math.Abs(miss) > 0.05 {
					t.Errorf("radar at %v: a point %v m up is %.2f m off in distance", bearing, h, miss)
				}
			}
			// The corners in the description are those of the affine transform, moved by the shift.
			s.shift = [2]float64{3, -2}
			c, a := s.corners(s.shift), s.affine(s.shift)
			lon, lat := a[0]+1000*a[1]+1000*a[2], a[3]+1000*a[4]+1000*a[5]
			tl, tt := s.toGround(1000, 1000)
			de, dn := geo.Offset(tl, tt, c[2][0], c[2][1])
			if math.Hypot(de-3, dn+2) > 0.02 || math.Abs(lon-c[2][0])+math.Abs(lat-c[2][1]) > 1e-12 {
				t.Errorf("corner is moved by %.3f, %.3f", de, dn)
			}
		}
	}
}

// A shadow is as long as the height over the tangent of the sun's elevation.
func TestShadow(t *testing.T) {
	const h, el = 20.0, 35.0
	st := apron(480, world.Shape{Kind: "wall", Poly: box(0, -30, 80, 30), Height: h})
	s := tryScene(optical, st, 900, 0.5, 180, 1, el, 180, 0)
	pix := s.drawOptical()
	// Up the middle column from the wall's north side.
	_, y0 := s.pixel(0, -15)
	dark := 3 // the roof leans a little over the first ones
	for y := int(y0) - 4; y > 0 && pix[y*900+450] < 330; y-- {
		dark++
	}
	if got, want := float64(dark)*0.5, h/math.Tan(el*geo.Deg); math.Abs(got-want) > 1 {
		t.Errorf("shadow of %.1f m, expected %.1f", got, want)
	}
}

// A ship is as long in the image as it is, and where its object says.
func TestShipLength(t *testing.T) {
	st := sea(800)
	s := tryScene(optical, st, 1200, 0.5, 0, 2, 35, 180, 0)
	a := put(s, 5, "tanker", 20, 10, 90, 0)
	pix := s.drawOptical()
	o, _ := s.objects()
	row := pix[int(o[0].Y+5)*1200:][:1200]
	first, last := 0, 0
	for x, v := range row {
		if v > 260 {
			if first == 0 {
				first = x
			}
			last = x
		}
	}
	long, mid := float64(last-first+1)*0.5, float64(first+last+1)/2
	if math.Abs(long-a.Length) > 3 || math.Abs(mid-o[0].X) > 3 {
		t.Errorf("%.1f m long about %.1f, expected %.1f about %.1f", long, mid, a.Length, o[0].X)
	}
}

// A moving target lies off its place by v_r·R/V along the flight path.
func TestDisplacement(t *testing.T) {
	st := sea(1600)
	for _, v := range []float64{4, -4} {
		s := tryScene(sar, st, 2000, 0.5, 90, 35, 35, 180, 0)
		// The radar stands in the east and flies north; the boat goes east or west.
		put(s, 5, "fishing_boat", 0, 0, 90, 0)
		a := &s.things[0]
		a.speed, a.VE = math.Abs(v), v
		pix := s.drawSAR()
		// The bright pixels' centre.
		var sx, sy, sw float64
		for i, p := range pix {
			if w := float64(p); w > 300 {
				sx, sy, sw = sx+float64(i%2000)*w, sy+float64(i/2000)*w, sw+w
			}
		}
		lon, lat := s.toGround(sx/sw, sy/sw)
		_, n := s.local(lon, lat)
		// Coming nearer (east) shifts it forward (north).
		want := v * math.Sin(35*geo.Deg) * 700e3 / 7500
		o, _ := s.objects()
		if math.Abs(n-want) > 4 || math.Hypot(o[0].X-sx/sw, o[0].Y-sy/sw) > 20 {
			t.Errorf("at %v m/s it appears %.0f m north, expected %.0f; object at %.0f, %.0f, seen at %.0f, %.0f", v, n, want, o[0].X, o[0].Y, sx/sw, sy/sw)
		}
	}
}

// Speckle of three looks: the square of mean over spread of the power is 3. And a
// surface is as bright as it should be.
func TestSpeckle(t *testing.T) {
	st := sea(800)
	s := tryScene(sar, st, 900, 0.5, 90, 35, 35, 180, 0)
	pix := s.drawSAR()
	var looks []float64
	total := 0.0
	const w = 30
	for y := 100; y < 800; y += w {
		for x := 100; x < 800; x += w {
			var a, b float64
			for i := range w * w {
				p := float64(pix[(y+i/w)*900+x+i%w])
				a, b = a+p*p, b+p*p*p*p
			}
			a, b = a/(w*w), b/(w*w)
			total += a
			looks = append(looks, a*a/(b-a*a))
		}
	}
	slices.Sort(looks)
	if m := looks[len(looks)/2]; m < 2.5 || m > 3.4 {
		t.Errorf("%.2f looks", m)
	}
	got := 10 * math.Log10(total/float64(len(looks))/sarScale/sarScale)
	want := 10 * math.Log10(fromDB(seaEcho(5, 35))+fromDB(noiseDB))
	if math.Abs(got-want) > 0.6 {
		t.Errorf("sea at %.1f dB, expected %.1f", got, want)
	}
}

// The power in the response to one point is its cross-section.
func TestPointPower(t *testing.T) {
	s := tryScene(sar, sea(800), 512, 0.5, 90, 35, 35, 180, 0)
	p := s.dot(3.1, -7.3, 0, 30, 0.2, 0, 0)
	pix := s.focus(make([]float32, 512*512), []point{p})
	sum, top, at := 0.0, 0.0, 0
	for i, v := range pix {
		q := float64(v) * float64(v) / sarScale / sarScale
		sum += q - fromDB(noiseDB)
		if q > top {
			top, at = q, i
		}
	}
	x, y := s.pixel(3.1, -7.3)
	if got := 10 * math.Log10(sum*0.25); math.Abs(got-30) > 0.3 {
		t.Errorf("%.2f dBsm, expected 30", got)
	}
	if math.Hypot(float64(at%512)+0.5-x, float64(at/512)+0.5-y) > 0.8 {
		t.Errorf("the peak is at %d, %d, not %.1f, %.1f", at%512, at/512, x, y)
	}
	// Width at half power across the peak, by lines between pixels.
	width := func(step int) float64 {
		side := func(d int) float64 {
			for i := 1; ; i++ {
				a, b := float64(pix[at+d*(i-1)]), float64(pix[at+d*i])
				if half := float64(pix[at]) / math.Sqrt2; b < half {
					return float64(i-1) + (a-half)/(a-b)
				}
			}
		}
		return (side(step) + side(-step)) * 0.5
	}
	if w := width(1); math.Abs(w-0.75) > 0.12 {
		t.Errorf("%.2f m wide, expected 0.75", w)
	}
}

func TestFile(t *testing.T) {
	st, fill := demoPort()
	var before []byte
	for range 2 {
		s := tryScene(sar, st, 512, 0.5, 260, 35, 35, 180, 0)
		fill(s)
		im := s.describe(feed.Header{ID: "img-1", Feed: feed.Imagery}, &task{})
		b, err := s.file(im)
		if err != nil {
			t.Fatal(err)
		}
		if before != nil && !bytes.Equal(b, before) {
			t.Error("the same scene gives another file")
		}
		before = b
		v, err := feed.Decode(feed.Imagery, b)
		if err != nil {
			t.Fatal(err)
		}
		x, _ := json.Marshal(v)
		y, _ := json.Marshal(im)
		if !bytes.Equal(x, y) {
			t.Errorf("%s\nis not\n%s", x, y)
		}
		if m, err := geotiff.Decode(b); err != nil || m.Width != 512 {
			t.Error(err)
		}
	}
}

// The same settings give the same tasks and images; an image is ready when due.
func TestSystemRepeats(t *testing.T) {
	run := func() (out []string) {
		env := testEnv(t, 1)
		c := Defaults()
		for _, p := range [][]Plane{c.Optical, c.SAR} {
			for i := range p {
				p[i].Pixels = 256
			}
		}
		s, err := New(env, c, func(h hifi.Shot, _ hifi.Emit) {
			b, _ := json.Marshal([]any{h.Image, h.Objects, h.Clutter})
			out = append(out, string(b))
		})
		if err != nil {
			t.Fatal(err)
		}
		drawn := 0
		// The world stands still here: only the clock of the system moves.
		for now := env.Start; now.Before(env.Start.Add(12 * time.Hour)); now = now.Add(time.Second) {
			for _, k := range s.plan.step(now) {
				b, _ := taskItem(k, now).Data()
				out = append(out, string(b))
			}
			for _, k := range s.plan.due(now) {
				s.take(k, func(it hifi.Item) {
					if it.Header.Available.Before(it.Header.Collected.Add(10 * time.Minute)) {
						t.Errorf("%s comes %v after its image", it.Header.ID, it.Header.Available.Sub(it.Header.Collected))
					}
					if drawn++; drawn < 4 {
						b, err := it.Data()
						if err != nil {
							t.Error(err)
						}
						out = append(out, string(b))
					}
				})
			}
		}
		if drawn < 10 {
			t.Errorf("only %d images", drawn)
		}
		return out
	}
	if a, b := run(), run(); !slices.Equal(a, b) {
		t.Error("two runs differ")
	}
}
