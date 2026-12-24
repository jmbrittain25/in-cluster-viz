package render

import (
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var at = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

const polar = `POLAR
1 00005U 58002B   26002.12500000  .00000000  00000-0  00000-0 0  4757
2 00005  85.0000  10.0000 0010000   0.0000   0.0000 15.20000000413660`

func scene(t *testing.T) *Scene {
	oms, err := orbit.Parse([]byte(polar))
	if err != nil {
		t.Fatal(err)
	}
	e, err := orbit.FromOMM(oms[0], at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sat := &orbit.History{Sat: "POLAR", HalfFOV: 60}
	sat.Add(e)
	s := &Scene{At: at, Back: time.Hour, Ahead: time.Hour, Scale: 2.45, Icons: true, Footprints: true, Paths: true,
		TrackEllipses: true, Projections: true, Satellites: []*orbit.History{sat}}
	for _, p := range [][2]float64{{0, 0}, {179.99, 10}, {-179.99, -10}, {20, 84.9}, {-60, -84.9}, {-122, 37}} {
		s.Tracks = append(s.Tracks, store.Track{Kind: wire.Air, Lon: p[0], Lat: p[1], VE: 200, EE: 1e10, NN: 4e9,
			Projected: []store.Projection{{T: at.Add(time.Hour), Lon: geo.WrapLon(p[0] + 5), Lat: p[1], EE: 1e10, NN: 1e10}}})
	}
	s.Tasks = []Task{{Task: wire.Task{Polygon: [][2]float64{{175, 40}, {-175, 40}, {-175, 50}, {175, 50}}}, Phase: Active}}
	return s
}

func at3(v store.View) store.View { v.Level = 10; return v } // a map 1,024 pixels wide

var empty [4]uint8

func draw(s *Scene, v store.View) *raster.Canvas {
	c := raster.New(v.W, v.H)
	Overlay(c, v, s)
	return c
}

func px(c *raster.Canvas, x, y int) [4]uint8 { return [4]uint8(c.Pix[(y*c.W+x)*4:]) }

// What a place looks like must not depend on which part of the map is asked
// for, or things would shift as the user pans.
func TestSamePictureFromAnyView(t *testing.T) {
	s := scene(t)
	whole := draw(s, at3(store.View{W: 1024, H: 1024}))
	for _, v := range []store.View{
		{X0: 100, Y0: 0, W: 300, H: 200},
		{X0: 1024 + 300, Y0: 400, W: 300, H: 300}, // one world to the east
		{X0: -1024 + 700, Y0: 800, W: 200, H: 224},
	} {
		part := draw(s, at3(v))
		differ, drawn := 0, 0
		// Leave out a few pixels where a line may be cut by the edge.
		for y := 6; y < v.H-6; y++ {
			for x := 6; x < v.W-6; x++ {
				a := px(part, x, y)
				b := px(whole, (x+int(v.X0)+2048)%1024, y+int(v.Y0))
				if a != b {
					differ++
				}
				if a != empty {
					drawn++
				}
			}
		}
		// Dashes start where a line enters the view, so a few may differ.
		if drawn == 0 || differ > drawn/50 {
			t.Errorf("view %+v: %d of %d drawn pixels differ", v, differ, drawn)
		}
	}
}

// A task across the date line shows as one small shape at both edges.
func TestDateLine(t *testing.T) {
	s := &Scene{At: at, Tasks: scene(t).Tasks}
	c := draw(s, at3(store.View{W: 1024, H: 1024}))
	y := int(geo.MercY(45) * 1024)
	for x, want := range map[int]bool{4: true, 1019: true, 512: false, 30: false, 990: false} {
		if got := px(c, x, y) != empty; got != want {
			t.Errorf("x=%d drawn=%v, want %v", x, got, want)
		}
	}
}

// A footprint that holds the pole fills the map to its top edge.
func TestFootprintOverPole(t *testing.T) {
	c := raster.New(1024, 1024)
	f := &frame{c: c, v: at3(store.View{W: 1024, H: 1024}), world: 1024}
	ring := orbit.Circle(30, 86, 0.2, 72)[:72]
	f.area(ring, 1, raster.Stroke{Width: 1, Color: Satellite, Alpha: 1})
	f.c.Tint(Satellite, 1)
	for x := 5; x < 1024; x += 50 {
		if px(c, x, 2) == empty {
			t.Errorf("not filled at the top, x=%d", x)
		}
		if px(c, x, 600) != empty {
			t.Errorf("filled south of the equator, x=%d", x)
		}
	}
}
