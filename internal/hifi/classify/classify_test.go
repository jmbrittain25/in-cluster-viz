package classify

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

var start = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

// shot is a made-up image of one of the sites, with objects as common as the
// classifier takes them to be.
func shot(r *rand.Rand, w *world.World, i int) hifi.Shot {
	site := w.Sites()[i%len(w.Sites())]
	im := feed.Image{Header: feed.Header{ID: fmt.Sprintf("img-%d", i), Collected: start, Available: start.Add(5 * time.Hour), Sensor: "X"},
		Kind: "optical", Target: site.Name, Width: 4000, Height: 4000, GSD: 0.4 + 0.8*r.Float64(), Grazing: 60, LookBearing: r.Float64() * 360, GeoSigma: 4}
	if i%3 == 0 {
		im.Kind, im.Grazing = "sar", 45
	}
	im.Resolution = im.GSD * 1.2
	s := hifi.Shot{Image: im, Key: "k", Shift: [2]float64{4 * r.NormFloat64(), 4 * r.NormFloat64()}}
	turn := r.Float64()
	s.ToGround = func(x, y float64) (float64, float64) {
		sh, ch := math.Sincos(turn)
		e, n := (x-2000)*im.GSD, (2000-y)*im.GSD
		return geo.Step(site.Lon, site.Lat, e*ch+n*sh, n*ch-e*sh)
	}
	total := 0.0
	for j := range class.All {
		total += prior(site.Kind, &class.All[j])
	}
	for j := range 40 {
		u, k := r.Float64()*total, 0
		for u -= prior(site.Kind, &class.All[0]); u > 0; u -= prior(site.Kind, &class.All[k]) {
			k++
		}
		c := &class.All[k]
		o := hifi.Object{Entity: fmt.Sprintf("E-%d-%d", i, j), Class: c.ID, X: r.Float64() * 4000, Y: r.Float64() * 4000, Heading: r.Float64() * 180,
			Length: c.Length * (1 + sizeSpread*r.NormFloat64()), Width: c.Width * (1 + sizeSpread*r.NormFloat64()), Visible: 1, Contrast: 3 + 5*r.Float64()}
		// What is seen lies off the true place by the height of its middle.
		lean := middle(c) * (1 + 0.15*r.NormFloat64()) / math.Tan(im.Grazing*geo.Deg)
		if im.Kind == "sar" {
			lean = -lean * math.Pow(math.Tan(im.Grazing*geo.Deg), 2)
		}
		o.Lon, o.Lat = s.ToGround(o.X, o.Y)
		o.Lon, o.Lat = geo.Step(o.Lon, o.Lat, lean*math.Sin(im.LookBearing*geo.Deg), lean*math.Cos(im.LookBearing*geo.Deg))
		s.Objects = append(s.Objects, o)
	}
	return s
}

func TestHonestProbabilities(t *testing.T) {
	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, err := world.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(hifi.Env{Seed: 1, Start: start, End: start.Add(72 * time.Hour), World: w}, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 1))
	var bins [10][3]float64 // of the probability of the first guess: number, sum, right
	found, objects, east, north, turned := 0.0, 0.0, 0.0, 0.0, 0.0
	for i := range 600 {
		s := shot(r, w, i)
		truth := map[string]*hifi.Object{}
		for j := range s.Objects {
			truth[s.Objects[j].Entity] = &s.Objects[j]
		}
		objects += float64(len(s.Objects))
		c.Image(s, func(it hifi.Item) {
			b, err := it.Data()
			var f feed.Classified
			if err != nil || json.Unmarshal(b, &f) != nil {
				t.Fatal("content", err)
			}
			if d := f.Available.Sub(s.Image.Available); d < 2*time.Minute || d > 30*time.Minute {
				t.Errorf("available %s after the image", d)
			}
			sum := 0.0
			for _, g := range f.Classes {
				sum += g.Prob
			}
			if len(f.Classes) != 26 || math.Abs(sum-1) > 1e-9 || f.Heading < 0 || f.Heading > 180 {
				t.Fatalf("%d classes that add up to %v, heading %v", len(f.Classes), sum, f.Heading)
			}
			if it.Note != "" {
				return
			}
			o := truth[it.Entities[0]]
			found++
			k := min(9, int(f.Classes[0].Prob*10))
			bins[k][0]++
			bins[k][1] += f.Classes[0].Prob
			if f.Classes[0].Name == o.Class {
				bins[k][2]++
			}
			e, n := geo.Offset(o.Lon, o.Lat, f.Position.Lon, f.Position.Lat)
			cov := f.Position.ENU()
			east, north = east+e*e/cov[0], north+n*n/cov[3]
			if d := math.Abs(math.Remainder(f.Heading-o.Heading, 180)); d > 45 {
				turned++
			}
		})
	}
	t.Logf("found %.2f, squared errors %.2f %.2f of the stated, wrong axis %.3f", found/objects, east/found, north/found, turned/found)
	if f := found / objects; f < 0.7 || f > 0.99 {
		t.Errorf("found %.2f of all", f)
	}
	if e, n := east/found, north/found; e < 0.8 || e > 1.2 || n < 0.8 || n > 1.2 {
		t.Errorf("squared position errors are %.2f and %.2f times what is stated", e, n)
	}
	for _, b := range bins {
		if b[0] < 100 {
			continue
		}
		said, was := b[1]/b[0], b[2]/b[0]
		t.Logf("said %.2f, right %.2f, of %.0f", said, was, b[0])
		if math.Abs(said-was) > 0.03+3*math.Sqrt(said*(1-said)/b[0]) {
			t.Errorf("said %.2f and was right in %.2f of %.0f", said, was, b[0])
		}
	}
}

// Larger things on finer images are found more often, and SAR finds fewer.
func TestDetectionGrowsWithPixels(t *testing.T) {
	p := func(sar bool, res float64) float64 {
		l := &look{sar: sar, res: res}
		return l.detectable(&hifi.Object{Length: 4.6, Width: 1.8, Contrast: 6, Visible: 1}, 0)
	}
	if a, b, c := p(false, 0.3), p(false, 1), p(false, 3); a < 0.95 || a < b || b < 0.5 || c > 0.3 {
		t.Errorf("a car at 0.3, 1 and 3 m: %.2f %.2f %.2f", a, b, c)
	}
	if p(true, 1) >= p(false, 1) {
		t.Error("SAR finds more than an optical image")
	}
}

// Boats do not lie in fields, nor lorries on the open sea.
func TestMisplaced(t *testing.T) {
	at := func(lon, lat float64) *look {
		return &look{Shot: hifi.Shot{ToGround: func(x, y float64) (float64, float64) { return lon, lat }}}
	}
	sea, land := at(28, 34), at(32.8, 39.9) // south of Crete, Ankara
	o := &hifi.Object{}
	if !sea.misplaced(o, "ground") || sea.misplaced(o, "maritime") || sea.misplaced(o, "air") {
		t.Error("wrong at sea")
	}
	if land.misplaced(o, "ground") || !land.misplaced(o, "maritime") {
		t.Error("wrong on land")
	}
}
