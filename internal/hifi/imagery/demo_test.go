package imagery

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery/geotiff"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// put makes an actor of a class at a place.
func put(s *scene, num int, id string, e, n, headingDeg, speed float64) *actor {
	c := class.Get(id)
	h := headingDeg * geo.Deg
	a := actor{Entity: &world.Entity{Num: num, ID: id, Class: c, Length: c.Length, Width: c.Width, Height: c.Height}, e: e, n: n, speed: speed}
	a.Heading, a.VE, a.VN = h, speed*math.Sin(h), speed*math.Cos(h)
	a.Lon, a.Lat = s.lonlat(e, n)
	a.State.Pos = geo.ToECEF(a.Lon, a.Lat, 0)
	s.things = append(s.things, a)
	return &s.things[len(s.things)-1]
}

// box is a rectangle about a middle.
func box(e, n, w, h float64) [][2]float64 {
	return [][2]float64{{e - w/2, n - h/2}, {e + w/2, n - h/2}, {e + w/2, n + h/2}, {e - w/2, n + h/2}}
}

// tryScene is a scene without a planner: the sensor stands at a bearing and an
// incidence from the site's middle.
func tryScene(kind string, st *world.Site, pixels int, gsd, bearing, incidence, sunEl, sunAz, cloud float64) *scene {
	st.Lon, st.Lat = 33.3, 35.0
	p := Plane{GSD: gsd, Pixels: pixels, Resolution: gsd * 1.5, GeoSigma: 1, AltitudeKm: 550}
	s := &scene{kind: kind, sat: &sat{Satellite: &space.Satellite{Name: "TEST-01"}, Plane: p, kind: kind}, site: st, seed: 9,
		frame: newFrame(st.Lon, st.Lat, 0, 0, pixels, gsd), sunEl: sunEl * geo.Deg, sunAz: sunAz * geo.Deg}
	s.weather = world.Weather{Cloud: cloud, WindE: 4, WindN: -3}
	s.look = look{bearing: bearing * geo.Deg, elevation: (90 - incidence) * geo.Deg, offNadir: incidence * 0.9, dist: 700e3}
	// A place at that distance along the line of sight.
	t := geo.ToECEF(st.Lon, st.Lat, 0)
	r := geo.Transpose(geo.ENU(st.Lon, st.Lat))
	sb, cb := math.Sincos(s.look.bearing)
	si, ci := math.Sincos(incidence * geo.Deg)
	s.look.pos = t.Add(geo.Vec3{sb * si, cb * si, ci}.Mul(&r).Scale(700e3))
	s.look.vel = geo.Vec3{-cb, sb, 0}.Mul(&r).Scale(7500)
	if kind == sar {
		s.turn(s.look.bearing + math.Pi)
	} else {
		s.clouds = newClouds(s)
	}
	return s
}

// gallery has one of every class in rows, on concrete, and ships on water.
func gallery(s *scene) {
	x, y := -210.0, 190.0
	for _, c := range class.All {
		if c.ID == "container_ship" {
			break
		}
		put(s, len(s.things), c.ID, x, y, 60, 0)
		put(s, len(s.things)+40, c.ID, x+22, y, 90, 0)
		x += 60
	}
	x, y = -190, 120
	for _, c := range class.All {
		switch c.ID {
		case "airliner", "widebody", "turboprop", "business_jet", "light_aircraft", "helicopter", "fighter", "transport", "drone", "seaplane", "amphibious_vehicle":
			put(s, len(s.things), c.ID, x, y, 20, 0)
			if x += 80; x > 200 {
				x, y = -190, y-80
			}
		}
	}
	y = -120
	for i, id := range []string{"container_ship", "tanker", "bulk_carrier"} {
		put(s, len(s.things), id, -100+float64(i%2)*10, y-float64(i)*55, 90, 0)
	}
	put(s, 200, "ferry", 150, -120, 90, 0)
	put(s, 201, "frigate", 130, -170, 90, 0)
	put(s, 202, "patrol_boat", 100, -200, 80, 9)
	put(s, 203, "fishing_boat", 180, -200, 80, 3)
	put(s, 204, "fast_boat", 180, -235, 80, 15)
}

var gallerySite = world.Site{ID: "T", Name: "Test", Kind: world.Airfield, Radius: 300, Shapes: []world.Shape{
	{Kind: "apron", Poly: box(0, 65, 520, 340)}, {Kind: "water", Poly: box(0, -190, 520, 170)}}}

// TestDump draws scenes to look at: IMAGERY_OUT=/tmp/x go test -run Dump
func TestDump(t *testing.T) {
	dir := os.Getenv("IMAGERY_OUT")
	if dir == "" {
		t.Skip("only when asked for")
	}
	save := func(name string, s *scene) {
		start := time.Now()
		b, err := s.file(s.describe(feed.Header{ID: name}, &task{}))
		if err != nil {
			t.Fatal(err)
		}
		t.Log(name, time.Since(start), len(b)>>10, "kB")
		os.WriteFile(filepath.Join(dir, name+".tif"), b, 0o644)
		m, err := geotiff.Preview(b, 1600, nil)
		if err != nil {
			t.Fatal(err)
		}
		f, _ := os.Create(filepath.Join(dir, name+".png"))
		defer f.Close()
		png.Encode(f, m)
	}
	for _, kind := range []string{optical, sar} {
		st := gallerySite
		s := tryScene(kind, &st, 1100, 0.5, 100, 25, 32, 160, 0)
		gallery(s)
		save("gallery-"+kind, s)
	}
}
