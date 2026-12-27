package imagery

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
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

// demoPort and demoField are sites with one of everything.
func demoPort() (*world.Site, func(*scene)) {
	st := &world.Site{ID: "P", Name: "Demo port", Kind: world.Port, Radius: 900}
	add := func(kind string, h float64, p [][2]float64) {
		st.Shapes = append(st.Shapes, world.Shape{Kind: kind, Poly: p, Height: h})
	}
	add("land", 0, box(0, 600, 3000, 1200))
	add("water", 0, box(0, -700, 3000, 1400))
	add("quay", 3, box(0, 30, 1100, 80))
	add("breakwater", 4, [][2]float64{{-650, -500}, {300, -560}, {300, -545}, {-650, -485}})
	add("containers", 13, box(-250, 180, 560, 190))
	add("yard", 0, box(230, 170, 340, 190))
	add("road", 0, box(0, 300, 1500, 14))
	add("building", 9, box(200, 380, 90, 45))
	add("building", 14, box(330, 390, 60, 30))
	add("hangar", 14, box(80, 380, 100, 50))
	for i := range 8 {
		c := [2]float64{450 + float64(i%4)*60, 180 + float64(i/4)*60}
		add("tank", 15, box(c[0], c[1], 44, 44))
	}
	for i := range 4 {
		add("crane", 55, box(-400+float64(i)*90, 5, 26, 100))
	}
	add("trees", 9, box(-500, 400, 200, 120))
	return st, func(s *scene) {
		put(s, 1, "container_ship", -300, -33, 90, 0)
		put(s, 2, "bulk_carrier", 60, -30, 270, 0)
		put(s, 3, "tanker", 330, -35, 90, 0)
		put(s, 4, "ferry", 100, -300, 60, 5)
		put(s, 5, "fishing_boat", -200, -330, 130, 4)
		put(s, 6, "tanker", -450, -260, 20, 0)
		put(s, 7, "patrol_boat", 450, -350, 200, 11)
		for i := range 60 {
			put(s, 10+i, []string{"car", "tractor_trailer", "box_truck", "pickup"}[i%4], 80+float64(i%12)*24, 100+float64(i/12)*30, 90, 0)
		}
		for i := range 20 {
			put(s, 100+i, []string{"car", "tractor_trailer"}[i%2], -700+float64(i)*70, 297, 90, 14)
		}
	}
}

func demoField() (*world.Site, func(*scene)) {
	st := &world.Site{ID: "A", Name: "Demo airfield", Kind: world.Airfield, Radius: 1200}
	add := func(kind string, h float64, p [][2]float64) {
		st.Shapes = append(st.Shapes, world.Shape{Kind: kind, Poly: p, Height: h})
	}
	add("land", 0, box(0, 0, 4000, 4000))
	add("runway", 0, box(-100, -300, 2600, 45))
	add("taxiway", 0, box(0, -120, 2400, 23))
	add("taxiway", 0, box(-300, -210, 23, 180))
	add("apron", 0, box(50, 30, 900, 270))
	add("building", 18, box(50, 210, 500, 50))
	add("hangar", 18, box(560, 100, 80, 70))
	add("hangar", 18, box(560, 0, 80, 70))
	add("road", 0, box(50, 270, 1500, 12))
	add("yard", 0, box(50, 330, 300, 90))
	return st, func(s *scene) {
		for i, id := range []string{"airliner", "airliner", "widebody", "airliner", "turboprop", "business_jet", "airliner", "transport"} {
			put(s, i, id, -330+float64(i)*88, 140, 0, 0)
		}
		for i, id := range []string{"fighter", "fighter", "helicopter", "drone", "light_aircraft", "seaplane", "fighter"} {
			put(s, 20+i, id, -330+float64(i)*50, -40, 20, 0)
		}
		put(s, 40, "airliner", -500, -300, 90, 60)
		for i := range 40 {
			put(s, 50+i, "car", -80+float64(i%20)*6, 310+float64(i/20)*30, 0, 0)
		}
		f := put(s, 41, "airliner", 500, -300, 90, 75)
		f.above = 90
	}
}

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
		for name, f := range map[string]func() (*world.Site, func(*scene)){"port": demoPort, "field": demoField} {
			st, fill := f()
			s := tryScene(kind, st, 3072, 0.5, 100, 28, 30, 155, map[string]float64{"port": 0, "field": 0.35}[name])
			fill(s)
			save(name+"-"+kind, s)
		}
	}
}

// TestDumpSites draws real sites with something in every slot:
// IMAGERY_SITES=P-01,A-05 IMAGERY_OUT=/tmp/x go test -run DumpSites
func TestDumpSites(t *testing.T) {
	dir, ids := os.Getenv("IMAGERY_OUT"), os.Getenv("IMAGERY_SITES")
	if dir == "" || ids == "" {
		t.Skip("only when asked for")
	}
	env := testEnv(t, 1)
	sats := []*sat{{Plane: Defaults().SAR[0]}}
	for _, st := range env.World.Sites() {
		if !strings.Contains(ids, st.ID) {
			continue
		}
		for _, kind := range []string{optical, sar} {
			at := st
			lon, lat := st.Lon, st.Lat
			s := tryScene(kind, &at, 3072, 0.5, 98, 28, 30, 155, 0)
			at.Lon, at.Lat = lon, lat
			aim := aims(&at, sats)[0]
			s.frame = newFrame(lon, lat, aim[0], aim[1], 3072, 0.5)
			if kind == sar {
				s.turn(s.look.bearing + math.Pi)
			}
			pos := s.look.pos
			for i, sl := range st.Slots {
				pool := map[string][]string{"berth": {"container_ship", "bulk_carrier", "tanker", "ferry", "fishing_boat"}, "gate": {"airliner"}, "stand": {"fighter", "business_jet", "turboprop"},
					"helipad": {"helicopter"}, "parking": {"car", "box_truck", "tractor_trailer", "pickup"}, "ramp": {"amphibious_vehicle"}, "anchorage": {"tanker"}}[sl.Kind]
				for k := range pool {
					if id := pool[(k+i)%len(pool)]; class.Get(id).Length <= sl.MaxLength {
						a := put(s, i, id, sl.E, sl.N, sl.Heading/geo.Deg, 0)
						// The test's sensor stands over another place.
						a.State.Pos, a.Lon, a.Lat = geo.ToECEF(33.3, 35, 0), 33.3, 35
						break
					}
				}
			}
			s.look.pos = pos
			start := time.Now()
			l := newLayout(s.site, &s.frame)
			took := time.Since(start)
			b, err := s.file(s.describe(feed.Header{ID: st.ID}, &task{}))
			if err != nil {
				t.Fatal(err)
			}
			t.Log(st.ID, st.Name, kind, "layout", took, len(l.parts), "parts, in all", time.Since(start), len(b)>>10, "kB")
			os.WriteFile(filepath.Join(dir, st.ID+"-"+kind+".tif"), b, 0o644)
			m, _ := geotiff.Preview(b, 1600, nil)
			f, _ := os.Create(filepath.Join(dir, st.ID+"-"+kind+".png"))
			png.Encode(f, m)
			f.Close()
		}
	}
}
