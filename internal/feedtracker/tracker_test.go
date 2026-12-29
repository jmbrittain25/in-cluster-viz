package feedtracker

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var t0 = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

// thing is a small truth of its own: straight legs with random turns.
type thing struct {
	name          string
	mode          string
	lon, lat, alt float64
	speed, course float64 // m/s, radians
	length, width float64
	turns         float64 // mean seconds between turns, 0 for never
	address       string
	seen          func(t float64) bool
}

func (x *thing) step(r *rand.Rand, dt float64) {
	x.lon, x.lat = geo.Step(x.lon, x.lat, x.speed*math.Sin(x.course)*dt, x.speed*math.Cos(x.course)*dt)
	if x.turns > 0 && r.Float64() < dt/x.turns {
		x.course += r.NormFloat64() * 0.6
	}
}

type scene struct {
	r     *rand.Rand
	n     int
	items []any
	truth map[string]string // file to thing
	where map[string]map[int]thing
}

func newScene(seed uint64) *scene {
	return &scene{r: rand.New(rand.NewPCG(seed, 1)), truth: map[string]string{}, where: map[string]map[int]thing{}}
}

func at(s float64) time.Time { return t0.Add(time.Duration(s*1e3) * time.Millisecond) }

func (s *scene) header(name string, collected, delay float64, x string) feed.Header {
	s.n++
	h := feed.Header{ID: fmt.Sprintf("%s-%06d", name, s.n), Feed: name, Collected: at(collected), Available: at(collected + delay), Sensor: "TEST"}
	s.truth[h.ID] = x
	return h
}

func (s *scene) detect(x *thing, t float64, dwell string) {
	d := &feed.Detection{Header: s.header("mti", t, 3+s.r.Float64(), x.name), Mode: x.mode, Dwell: dwell, RateSigma: 0.3, RCS: 15, RCSSigma: 1, Grazing: 40}
	if x.length > 100 {
		d.RCS = 47
	}
	lon, lat := geo.Step(x.lon, x.lat, -3e5, 4e5)
	d.Platform.Pos = geo.ToECEF(lon, lat, 5e5)
	cov := geo.Cov3{60 * 60, 15 * 60, 0, 40 * 40, 0, 9}
	if x.mode == "air" {
		cov[5] = 300 * 300
	}
	a := s.r.NormFloat64()
	e, n := 60*a, 40*(0.375*a+math.Sqrt(1-0.375*0.375)*s.r.NormFloat64())
	lon, lat = geo.Step(x.lon, x.lat, e, n)
	d.Position = feed.FromENU(lon, lat, x.alt+s.r.NormFloat64()*math.Sqrt(cov[5]), cov)
	rot := geo.ENU(x.lon, x.lat)
	los := geo.ToECEF(x.lon, x.lat, x.alt).Sub(d.Platform.Pos)
	u := los.Scale(1 / los.Norm()).Mul(&rot)
	d.RangeRate = x.speed*(u[0]*math.Sin(x.course)+u[1]*math.Cos(x.course)) + s.r.NormFloat64()*0.3
	d.LookBearing = geo.Bearing(x.lon, x.lat, lon, lat) / geo.Deg
	s.items = append(s.items, d)
}

func (s *scene) report(x *thing, t, delay float64) {
	h := s.header("self", t, delay, x.name)
	h.Feed = feed.SelfReports
	lon, lat := geo.Step(x.lon, x.lat, s.r.NormFloat64()*8, s.r.NormFloat64()*8)
	s.items = append(s.items, &feed.Report{Header: h, System: "AIS", Address: x.address, Name: "SHIP " + x.address, Type: "Cargo", Domain: x.mode,
		Position: feed.FromENU(lon, lat, x.alt, geo.Cov3{64, 0, 0, 64, 0, 100}), Speed: x.speed, Course: x.course / geo.Deg, Length: x.length})
}

// play moves things in steps of 10 s and looks at all of them every revisit.
func (s *scene) play(things []*thing, from, until, revisit float64) {
	for t := from; t < until; t += 10 {
		for _, x := range things {
			if s.where[x.name] == nil {
				s.where[x.name] = map[int]thing{}
			}
			s.where[x.name][int(t)] = *x
			if math.Mod(t, revisit) == 0 && (x.seen == nil || x.seen(t)) {
				s.detect(x, t, fmt.Sprint("d", t))
			}
			x.step(s.r, 10)
		}
	}
}

func headerOf(v any) *feed.Header {
	switch v := v.(type) {
	case *feed.Detection:
		return &v.Header
	case *feed.Report:
		return &v.Header
	case *feed.Signal:
		return &v.Header
	case *feed.Classified:
		return &v.Header
	}
	return nil
}

func order(items []any) {
	slices.SortFunc(items, func(a, b any) int {
		x, y := headerOf(a), headerOf(b)
		return cmp.Or(x.Available.Compare(y.Available), cmp.Compare(x.ID, y.ID))
	})
}

func (s *scene) track() ([]Point, *Tracker) {
	order(s.items)
	tr := NewTracker()
	var out []Point
	for _, v := range s.items {
		out = append(out, tr.Add(v)...)
	}
	return append(out, tr.Finish()...), tr
}

// score follows which thing each track is made of.
func (s *scene) score(t *testing.T, ps []Point) (tracksOf map[string][]string, mixed int) {
	tracksOf = map[string][]string{}
	of := map[string]string{}
	for _, p := range ps {
		for _, id := range p.Sources {
			x := s.truth[id]
			if of[p.ID] == "" {
				of[p.ID] = x
			} else if of[p.ID] != x {
				mixed++
			}
			if !slices.Contains(tracksOf[x], p.ID) {
				tracksOf[x] = append(tracksOf[x], p.ID)
			}
		}
	}
	return
}

func ships(n int, r *rand.Rand) (o []*thing) {
	for i := range n {
		o = append(o, &thing{name: fmt.Sprint("s", i), mode: "maritime", lon: 27 + r.Float64(), lat: 32.5 + r.Float64(), speed: 5 + 5*r.Float64(), course: r.Float64() * 6.28, length: 200, width: 30, turns: 3600})
	}
	return
}

// The true error of points must be what their covariance says.
func TestErrorsMatchCovariance(t *testing.T) {
	for _, mode := range []string{"maritime", "ground", "air"} {
		s := newScene(3)
		var xs []*thing
		for i := range 40 {
			x := &thing{name: fmt.Sprint("x", i), mode: mode, lon: 24.5 + 0.1*float64(i), lat: 32.5 + s.r.Float64(), speed: 5 + 4*s.r.Float64(), course: s.r.Float64() * 6.28, turns: 3600}
			switch mode {
			case "ground": // in the desert
				x.lon, x.lat = 25+0.1*float64(i), 30+0.6*s.r.Float64()
				x.speed, x.turns = 15, 600
			case "air":
				x.speed, x.alt, x.turns = 200, 9000, 1200
			}
			xs = append(xs, x)
		}
		revisit := map[string]float64{"maritime": 300, "ground": 60, "air": 60}[mode]
		s.play(xs, 0, 2*3600, revisit)
		ps, _ := s.track()
		of, mixed := s.score(t, ps)
		var nees []float64
		var errs []float64
		for x, ids := range of {
			for _, p := range ps {
				if p.ID != ids[0] || p.Status != "confirmed" {
					continue
				}
				w, ok := s.where[x][int((p.T-t0.UnixMilli())/1000)]
				if !ok {
					continue
				}
				e, n := geo.Offset(w.lon, w.lat, p.Lon, p.Lat)
				c := geo.Cov3{float64(p.Cov[0]), float64(p.Cov[1]), float64(p.Cov[2]), float64(p.Cov[6]), float64(p.Cov[7]), float64(p.Cov[11])}
				rot := geo.ENU(p.Lon, p.Lat)
				l := c.Rotate(&rot)
				nees = append(nees, (e*e*l[3]-2*e*n*l[1]+n*n*l[0])/(l[0]*l[3]-l[1]*l[1]))
				errs = append(errs, math.Hypot(e, n))
			}
		}
		mean := 0.0
		for _, x := range nees {
			mean += x / float64(len(nees))
		}
		slices.Sort(errs)
		t.Logf("%s: %d points, NEES %.2f (2 is right), median error %.0f m, 95%% %.0f m, %d tracks of %d things, %d mixed", mode, len(nees), mean, errs[len(errs)/2], errs[len(errs)*95/100], len(of), len(xs), mixed)
		if len(nees) < 200 || mean < 1 || mean > 3 {
			t.Errorf("%s: NEES %.2f", mode, mean)
		}
		if len(of) < 38 || mixed > 0 {
			t.Errorf("%s: %d things have tracks, %d mixed files", mode, len(of), mixed)
		}
	}
}

// Two ships whose ways cross keep their tracks.
func TestCrossing(t *testing.T) {
	s := newScene(5)
	a := &thing{name: "a", mode: "maritime", lon: 28, lat: 33, speed: 8, course: math.Pi / 4}
	b := &thing{name: "b", mode: "maritime", lon: 28.35, lat: 33, speed: 8, course: -math.Pi / 4}
	s.play([]*thing{a, b}, 0, 2*3600, 300)
	ps, _ := s.track()
	of, mixed := s.score(t, ps)
	if len(of["a"]) != 1 || len(of["b"]) != 1 || mixed != 0 {
		t.Errorf("%v, %d mixed", of, mixed)
	}
}

func TestLateReportNamesTrack(t *testing.T) {
	s := newScene(6)
	xs := ships(6, s.r)
	xs[2].address = "237000002"
	s.play(xs, 0, 1800, 300)
	s.report(xs[2], 1800, 5400) // an hour and a half late
	s.play(xs, 1800, 3*3600, 300)
	ps, _ := s.track()
	of, mixed := s.score(t, ps)
	if len(of["s2"]) != 1 || mixed != 0 {
		t.Fatalf("%v, %d mixed", of, mixed)
	}
	named := 0
	for _, p := range ps {
		late := p.Issued >= t0.UnixMilli()+7200e3
		if p.ID == of["s2"][0] && late != (p.Name == "SHIP 237000002") {
			t.Fatalf("name %q at %v", p.Name, time.UnixMilli(p.Issued).UTC())
		}
		if p.Name != "" {
			named++
		}
	}
	if named == 0 {
		t.Error("no name")
	}
}

// A ship that lies in port and says so keeps its name to itself when another
// one sets out from the same port.
func TestHarbour(t *testing.T) {
	s := newScene(7)
	a := &thing{name: "a", mode: "maritime", lon: 28, lat: 33, address: "237000001"}
	b := &thing{name: "b", mode: "maritime", lon: 28.003, lat: 33, speed: 5, course: 1}
	for i := range 12 {
		s.report(a, float64(600*i), 120)
	}
	s.play([]*thing{b}, 3600, 7200, 300)
	ps, _ := s.track()
	of, mixed := s.score(t, ps)
	if len(of["b"]) != 1 || mixed != 0 {
		t.Errorf("%v, %d mixed", of, mixed)
	}
	for _, p := range ps {
		if len(of["b"]) == 1 && p.ID == of["b"][0] && p.Name != "" {
			t.Fatalf("it is named %s", p.Name)
		}
	}
}

// A track named after one ship gets the name of another if the first has long
// been silent and several reports of the other fit.
func TestSilentName(t *testing.T) {
	s := newScene(12)
	x := &thing{name: "x", mode: "maritime", lon: 28, lat: 33, speed: 7, course: 1, address: "237000001"}
	s.play([]*thing{x}, 0, 1200, 300)
	s.report(x, 1200, 60)
	s.play([]*thing{x}, 1200, 4800, 300)
	x.address = "237000002"
	for i := range 5 {
		s.report(x, float64(4800+900*i), 60)
		s.play([]*thing{x}, float64(4800+900*i), float64(5700+900*i), 300)
	}
	ps, _ := s.track()
	names := map[string]bool{}
	for _, p := range ps {
		if p.Issued < t0.UnixMilli()+4800e3 {
			names[p.Name] = true
		}
	}
	if last := ps[len(ps)-1]; !names["SHIP 237000001"] || last.Name != "SHIP 237000002" || last.ID[0] != 'T' {
		t.Errorf("%v, at the end %s is %q", names, last.ID, last.Name)
	}
}

// Filtering again with a late file gives what files in time would have given.
func TestLateEqualsInTime(t *testing.T) {
	s := newScene(8)
	x := &thing{name: "a", mode: "maritime", lon: 28, lat: 33, speed: 8, course: 1, turns: 1200}
	s.play([]*thing{x}, 0, 7200, 300)
	order(s.items)
	mk := func(skip int) *track {
		a := &track{belief: newBelief()}
		for i, v := range s.items {
			if i != skip {
				a.insert(fromDetection(v.(*feed.Detection), &radarLook{}))
			}
		}
		if skip >= 0 {
			a.insert(fromDetection(s.items[skip].(*feed.Detection), &radarLook{}))
		}
		return a
	}
	want := mk(-1).now()
	for _, i := range []int{0, 7, 20} {
		got := mk(i).now()
		g, w := got.merged(), want.merged()
		if e, n := geo.Offset(w.lon, w.lat, g.lon, g.lat); math.Hypot(e, n) > 0.01 || math.Abs(g.p[0][0]/w.p[0][0]-1) > 1e-6 {
			t.Errorf("late file %d moves the end by %g, %g m", i, e, n)
		}
	}
}

func TestDropped(t *testing.T) {
	s := newScene(9)
	xs := ships(2, s.r)
	xs[1].seen = func(t float64) bool { return t < 3600 }
	s.play(xs, 0, 6*3600, 300)
	ps, tr := s.track()
	of, _ := s.score(t, ps)
	status := map[string]string{}
	for _, p := range ps {
		status[p.ID] = p.Status
	}
	if status[of["s0"][0]] != "confirmed" || status[of["s1"][0]] != "dropped" || len(tr.live) != 1 {
		t.Errorf("%v %v", status, of)
	}
}

// A seaplane that lands, and an amphibian that leaves the water, stay one track.
func TestCrossDomain(t *testing.T) {
	s := newScene(11)
	x := &thing{name: "plane", mode: "air", lon: 28, lat: 33, alt: 800, speed: 70, course: 1}
	s.play([]*thing{x}, 0, 1200, 60)
	for i := range 6 { // the approach
		x.speed, x.alt = 65-5*float64(i), 700-130*float64(i)
		s.play([]*thing{x}, float64(1200+60*i), float64(1260+60*i), 60)
	}
	x.speed, x.alt, x.mode = 12, 0, "maritime"
	s.play([]*thing{x}, 1560, 3600, 60)
	coast := 34.5 // of Cyprus, going north
	for world.IsWater(33.2, coast) {
		coast += 0.001
	}
	y := &thing{name: "amphibian", mode: "maritime", lon: 33.2, lat: coast - 0.045, speed: 2.8, course: 0}
	s.play([]*thing{y}, 0, 1800, 120)
	y.speed, y.mode = 9, "ground"
	s.play([]*thing{y}, 1800, 3600, 120)
	ps, _ := s.track()
	of, _ := s.score(t, ps)
	last := map[string]wire.Kind{}
	for _, p := range ps {
		last[p.ID] = p.Kind
	}
	if len(of["plane"]) != 1 || len(of["amphibian"]) != 1 || last[of["plane"][0]] != wire.Maritime || last[of["amphibian"][0]] != wire.Ground {
		t.Errorf("%v %v", of, last)
	}
}

func TestAssign(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		n := 1 + r.IntN(5)
		m := n + r.IntN(3)
		cost := make([][]float64, n)
		for i := range cost {
			for range m {
				cost[i] = append(cost[i], float64(r.IntN(100)-50))
			}
		}
		best := math.Inf(1)
		var try func(i int, used int, sum float64)
		try = func(i, used int, sum float64) {
			if i == n {
				best = min(best, sum)
				return
			}
			for j := range m {
				if used>>j&1 == 0 {
					try(i+1, used|1<<j, sum+cost[i][j])
				}
			}
		}
		try(0, 0, 0)
		got, used := 0.0, map[int]bool{}
		for i, j := range assign(cost) {
			got += cost[i][j]
			used[j] = true
		}
		if got != best || len(used) != n {
			t.Fatalf("%v: %v, best %v", cost, got, best)
		}
	}
}

// The same files give the same points, whatever the order in which the files of
// a moment are handed over.
func TestSameAgain(t *testing.T) {
	run := func(shuffle bool) string {
		s := newScene(12)
		xs := ships(30, s.r)
		for i := range xs {
			xs[i].address = fmt.Sprint(i)
		}
		s.play(xs, 0, 3600, 300)
		for _, x := range xs[:10] {
			s.report(x, 3600, 1800)
		}
		s.play(xs, 3600, 7200, 300)
		if shuffle {
			s.r.Shuffle(len(s.items), func(i, j int) { s.items[i], s.items[j] = s.items[j], s.items[i] })
		}
		ps, _ := s.track()
		b, err := json.Marshal(ps)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if a, b := run(false), run(true); a != b || len(a) < 10000 {
		t.Error("the points differ")
	}
}

// An image tells the class of a ship under way, a signal supports it, and what
// stands still at a berth becomes a track of its own at the second image.
func TestImagesAndSignals(t *testing.T) {
	s := newScene(14)
	x := &thing{name: "a", mode: "maritime", lon: 28, lat: 33, speed: 7, course: 1, length: 200}
	s.play([]*thing{x}, 0, 3600, 300)
	cov := geo.Cov3{100, 0, 0, 100, 0, 100}
	found := func(name string, lon, lat, at, delay, sure float64) {
		h := s.header("cls", at, delay, name)
		h.Feed = feed.Classification
		s.items = append(s.items, &feed.Classified{Header: h, Position: feed.FromENU(lon, lat, 0, cov), Domain: "maritime", Length: 180, Width: 30,
			Classes: []feed.Guess{{Name: "tanker", Prob: 0.8}, {Name: "bulk_carrier", Prob: 0.2}}, Confidence: sure})
	}
	found("a", x.lon, x.lat, 3600, 3000, 0.9)
	found("berth", 28.5, 33.2, 3600, 3000, 0.6)
	found("berth", 28.5001, 33.2, 9000, 600, 0.7)
	h := s.header("sig", 3600, 2000, "a")
	h.Feed = feed.Signals
	p := feed.FromENU(x.lon+0.01, x.lat, 0, geo.Cov3{1e6, 0, 0, 1e6, 0, 1e4})
	s.items = append(s.items, &feed.Signal{Header: h, Level: "geolocation", Position: &p, Emitters: []feed.Guess{{Name: "marine_navigation_radar_x", Prob: 0.9}}})
	s.play([]*thing{x}, 3600, 9600, 300)
	ps, tr := s.track()
	last := map[string]Point{}
	for _, p := range ps {
		last[p.ID] = p
	}
	of, mixed := s.score(t, ps)
	if len(of["a"]) != 1 || len(of["berth"]) != 1 || mixed > 0 {
		t.Fatal(of, mixed)
	}
	a, b := last[of["a"][0]], last[of["berth"][0]]
	if a.Classes[0].Name != "tanker" || a.Classes[0].Prob < 0.7 {
		t.Error("ship under way:", a.Classes)
	}
	if b.Hits != 2 || b.Classes[0].Name != "tanker" || b.Kind != wire.Maritime {
		t.Errorf("ship at berth: %+v", b)
	}
	if _, _, still := tr.Count(); still != 1 {
		t.Error(still, "still objects")
	}
}
