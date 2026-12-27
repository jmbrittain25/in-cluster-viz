package world

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var made = sync.OnceValues(func() (*World, error) {
	c := Defaults()
	c.Seed, c.Start = 1, time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	return New(c)
})

func world(t testing.TB) *World {
	w, err := made()
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// TestMotion watches everybody for some hours: nobody jumps, leaves its kind of
// surface, or does what its class cannot.
func TestMotion(t *testing.T) {
	c := Defaults()
	c.Seed, c.Start, c.Scale = 7, time.Date(2027, 1, 4, 5, 0, 0, 0, time.UTC), 0.35
	c.Counts = map[string]int{"seaplane": 8, "amphibious_vehicle": 10, "fighter": 14}
	w, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	m, bad := audit(w, 3*3600)
	for k, v := range bad {
		t.Errorf("%s: %d; %s; %s", k, v, m["amphibious_vehicle on land"].where, m["amphibious_vehicle on water"].where)
	}
	// Limits for ships over 100 m, other ships, road vehicles and aircraft.
	kind := func(id string) string {
		switch id {
		case "container_ship", "bulk_carrier", "tanker", "ferry", "frigate":
			return "ship"
		case "fishing_boat", "patrol_boat", "fast_boat":
			return "boat"
		case "fighter":
			return "fighter"
		case "helicopter":
			return "helicopter"
		}
		if class.Get(id).Kind == wire.Ground {
			return "vehicle"
		}
		return "aircraft"
	}
	limits := map[string]map[string]float64{
		"jump m":      {"ship": 0.1, "boat": 0.5, "vehicle": 0.7, "aircraft": 1.5, "fighter": 5, "helicopter": 0.6},
		"jump up m":   {"ship": 0.1, "boat": 1.2, "vehicle": 1.6, "aircraft": 0.6, "fighter": 1, "helicopter": 1.5},
		"accel along": {"ship": 0.1, "boat": 1.05, "vehicle": 2.1, "aircraft": 2.5, "fighter": 4.6, "helicopter": 1.7},
		"side accel":  {"ship": 0.4, "boat": 5, "vehicle": 2.6, "aircraft": 6, "fighter": 5 * gravity, "helicopter": 6},
		"turn deg/s":  {"ship": 2, "boat": 16, "vehicle": 28, "aircraft": 16, "fighter": 20, "helicopter": 21},
		"roll deg":    {"ship": 13, "boat": 13, "vehicle": 13, "aircraft": 30, "fighter": 80, "helicopter": 31},
		"pitch deg":   {"ship": 8, "boat": 8, "vehicle": 22, "aircraft": 17, "fighter": 28, "helicopter": 17},
		"up accel":    {"ship": 1, "boat": 7, "vehicle": 5, "aircraft": 2.6, "fighter": 6, "helicopter": 5},
	}
	for id := range airframes {
		if v := m[id+" speed"].v; v > class.Get(id).Max+55 { // over ground, with the jet stream
			t.Errorf("%s flies at %.0f m/s", id, v)
		}
	}
	for what, by := range limits {
		for i := range class.All {
			id := class.All[i].ID
			if x, ok := m[id+" "+what]; ok && !(x.v <= by[kind(id)]) {
				t.Errorf("%s %s: %.2f, at most %.2f: %s", id, what, x.v, by[kind(id)], x.where)
			}
			if x := m[id+" speed"]; kind(id) != "aircraft" && kind(id) != "fighter" && x.v > class.All[i].Max*1.01 {
				t.Errorf("%s at %.1f m/s: %s", id, x.v, x.where)
			}
		}
	}
}

// TestSame makes two worlds with one seed.
func TestSame(t *testing.T) {
	c := Defaults()
	c.Seed, c.Start, c.Scale = 3, time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC), 0.2
	var sum [2]float64
	for i := range sum {
		w, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		for range 1800 {
			w.Step()
		}
		for k, s := range w.States() {
			if s.Num != k || w.Entities()[k].Num != k {
				t.Fatal("states are out of order")
			}
			sum[i] += s.Pos[0]*1e-3 + s.Pos[1]*1.7e-3 + s.Heading + s.Alt*3.1
		}
	}
	if sum[0] != sum[1] {
		t.Fatalf("not the same: %v", sum)
	}
}

// TestSlots checks that whoever stands at a site stands in a slot of its own and
// that hulls and bodies do not overlap.
func TestSlots(t *testing.T) {
	w := world(t)
	type box struct {
		e, n, h, l, w float64
		who           string
	}
	by := map[int][]box{}
	for i, s := range w.States() {
		if s.Site < 0 || s.Phase != "parked" && s.Phase != "berthed" {
			continue
		}
		p, e := w.geo.Sites[s.Site], w.entities[i]
		x, y := (s.Lon-p.Lon)*p.kx, (s.Lat-p.Lat)*p.ky
		near := 1e9
		for _, q := range w.sites[s.Site].Slots {
			near = min(near, math.Hypot(q.E-x, q.N-y))
		}
		if near > 1 {
			t.Errorf("%s %s stands %.1f m from any slot of %s", e.ID, e.Class.ID, near, p.Name)
		}
		by[s.Site] = append(by[s.Site], box{x, y, s.Heading, e.Length, e.Width, e.ID + " " + e.Class.ID})
	}
	apart := func(a, b box) bool { // separating axes
		for _, h := range []float64{a.h, a.h + math.Pi/2, b.h, b.h + math.Pi/2} {
			s, c := math.Sincos(h)
			reach := func(q box) float64 {
				qs, qc := math.Sincos(q.h)
				return q.l/2*math.Abs(qs*s+qc*c) + q.w/2*math.Abs(qc*s-qs*c)
			}
			if math.Abs((a.e-b.e)*s+(a.n-b.n)*c) > reach(a)+reach(b) {
				return true
			}
		}
		return false
	}
	for k, l := range by {
		for i := range l {
			for j := range i {
				if !apart(l[i], l[j]) {
					t.Errorf("%s: %s and %s overlap", w.sites[k].Name, l[i].who, l[j].who)
				}
			}
		}
	}
}

// TestSites checks the layouts: ships lie in water, stands on aprons, and so on.
func TestSites(t *testing.T) {
	n := map[SiteKind]int{}
	on := map[string]string{"gate": "apron", "stand": "apron", "helipad": "apron", "parking": "yard", "ramp": "yard", "berth": "water"}
	for i, s := range loadPlaces().sites {
		n[s.Kind]++
		if s.Num != i {
			t.Errorf("%s has number %d", s.Name, s.Num)
		}
		for _, q := range s.Slots {
			if q.Kind == "anchorage" {
				continue
			}
			top := ""
			for _, h := range s.Shapes {
				if within(q.E, q.N, h.Poly) {
					top = h.Kind
				}
			}
			if top != on[q.Kind] {
				t.Errorf("%s: %s at %.0f,%.0f is on %q", s.Name, q.Kind, q.E, q.N, top)
			}
		}
	}
	if n[Port] < 25 || n[Airfield] < 25 || n[Ground] < 25 {
		t.Errorf("sites: %v", n)
	}
}

func within(x, y float64, p [][2]float64) bool {
	in := false
	for i, j := 0, len(p)-1; i < len(p); j, i = i, i+1 {
		if (p[i][1] > y) != (p[j][1] > y) && x < (p[j][0]-p[i][0])*(y-p[i][1])/(p[j][1]-p[i][1])+p[i][0] {
			in = !in
		}
	}
	return in
}

// TestCanal checks that a ship can pass from the Mediterranean to the Gulf of
// Suez.
func TestCanal(t *testing.T) {
	p := loadPlaces()
	h := newHelm(class.Get("container_ship"), 300, func() float64 { return 0.5 })
	ports := 0
	for _, s := range p.Sites {
		if s.Kind == "port" {
			ports++
		}
	}
	w := &World{geo: p}
	q := h.sail(w.lane(&h, ports, ports+2), h.speed, h.speed)
	var st State
	slow, ashore := 0.0, 0
	for s := 0.0; s < q.length(); s += 50 {
		q.put(q.find(s), s, &st)
		if !IsWater(st.Lon, st.Lat) {
			ashore++
		}
		if st.Lat > 30.1 && st.Lat < 31.2 && st.Lon > 32.2 {
			slow += 50
		}
	}
	if ashore > 0 || slow < 100e3 {
		t.Errorf("%d places on land; %.0f km in the canal", ashore, slow/1e3)
	}
}

func TestWeather(t *testing.T) {
	w := newWeather(1, time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	var sum, n, wind, clear float64
	for h := 0; h < 72; h += 6 {
		for x := West; x < East; x += 0.5 {
			for y := South; y < North; y += 0.5 {
				at := w.start.Add(time.Duration(h) * time.Hour)
				o := w.at(x, y, at, true)
				p := w.at(x+0.001, y, at.Add(time.Second), true)
				if math.Abs(o.Cloud-p.Cloud) > 0.02 || math.Abs(o.WindE-p.WindE) > 0.1 {
					t.Fatal("the weather jumps")
				}
				sum, n, wind = sum+o.Cloud, n+1, wind+math.Hypot(o.WindE, o.WindN)
				if o.Cloud < 0.1 {
					clear++
				}
			}
		}
	}
	t.Logf("cloud %.2f, clear share %.2f, wind %.1f m/s", sum/n, clear/n, wind/n)
	if c := sum / n; c < 0.4 || c > 0.62 || clear/n < 0.1 || wind/n < 4 || wind/n > 10 {
		t.Errorf("mean cloud %.2f, clear share %.2f, wind %.1f m/s", c, clear/n, wind/n)
	}
}

func BenchmarkStep(b *testing.B) {
	w := world(b)
	for b.Loop() {
		w.Step()
	}
}
