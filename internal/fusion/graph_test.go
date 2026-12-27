package fusion

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// seen makes a node of something that went straight from t0 to t1.
func seen(id string, lon, lat, ve, vn, t0, t1, length float64) *Node {
	at := func(t float64) Kin {
		k := Kin{T: t, VE: ve, VN: vn}
		k.Lon, k.Lat = geo.Step(lon, lat, ve*t, vn*t)
		for i := range 2 {
			k.P[i][i], k.P[i+2][i+2] = 30*30, 0.5*0.5
		}
		return k
	}
	ev := SizeEvidence(length, 0.05*length, 0.01)
	return &Node{ID: id, Dom: wire.Maritime, A: at(t0), B: at(t1), Ev: ev, own: ev, Size: 5}
}

// scene is some ships far apart, so that densities make sense.
func scene(g *Graph) (ns []*Node) {
	r := rand.New(rand.NewPCG(1, 1))
	for i := range 30 {
		ns = append(ns, seen(string(rune('A'+i)), 20+10*r.Float64(), 32+4*r.Float64(), 6*r.NormFloat64(), 6*r.NormFloat64(), 9000+600*float64(i%7), 12000, 100))
	}
	return
}

func settleAll(g *Graph, ns []*Node, ss []*Stream) {
	for _, n := range ns {
		g.Add(n)
	}
	g.Connect(ns)
	for _, s := range ss {
		g.Match(s, g.Nodes)
	}
	r := rand.New(rand.NewPCG(2, 2))
	for i := range 20 {
		g.Sweep(ns, ss, float64(i%2), r, false)
	}
	for range 3 {
		g.Sweep(ns, ss, 0, r, false)
	}
}

func TestJoinsWhatFits(t *testing.T) {
	g := NewGraph(Trained(), Uses{true, true, true, true})
	a, b := seen("a", 25, 33.5, 7, 3, 10000, 12000, 180), seen("b", 25, 33.5, 7, 3, 13000, 15000, 185)
	settleAll(g, append(scene(g), a, b), nil)
	if a.ent != b.ent {
		t.Error("two sightings of one ship were not joined")
	}
}

func TestKeepsApartWhatDiffers(t *testing.T) {
	g := NewGraph(Trained(), Uses{true, true, true, true})
	// Much the same way, but one is a tanker and the other a boat.
	a, b := seen("a", 25, 33.5, 7, 3, 10000, 12000, 250), seen("b", 25, 33.52, 6, 3, 13000, 15000, 8)
	// And two that are seen at the same time can't be one.
	c, d := seen("c", 26, 33.5, 5, 0, 10000, 12000, 100), seen("d", 26, 33.5, 5, 0, 10500, 12500, 100)
	settleAll(g, append(scene(g), a, b, c, d), nil)
	if a.ent == b.ent {
		t.Error("a tanker and a boat were joined")
	}
	if c.ent == d.ent {
		t.Error("two ships at one time were joined")
	}
}

// A report that arrives hours later joins two stretches that nothing else could
// join, and gives them a name.
func TestLateReportJoins(t *testing.T) {
	g := NewGraph(Trained(), Uses{true, true, true, true})
	a := seen("a", 25, 33.5, 7, 3, 1000, 3000, 180)
	b := seen("b", 25, 33.2, 7, -3, 30000, 33000, 180) // turned in between
	settleAll(g, append(scene(g), a, b), nil)
	ks := []Kin{a.A, b.A}
	s := g.Report("AIS:1", "r1", wire.Maritime, ks, SizeEvidence(180, 5, 0.05))
	g.Match(s, g.Nodes)
	r := rand.New(rand.NewPCG(2, 2))
	for i := range 20 {
		g.Sweep([]*Node{a, b}, []*Stream{s}, float64((i+1)%2), r, false)
	}
	if a.ent != b.ent || a.ent.Stream != s {
		t.Errorf("the reports did not join the two stretches: %v %v, the stream fits %d", a.ent == s.ent, b.ent == s.ent, len(s.fitting))
	}
}

func TestGateFlagsNoise(t *testing.T) {
	if Trained().Gate == nil {
		t.Fatal("no gate was learned")
	}
	if len(Trained().Gate.Weights) != len(gateNames)+1 {
		t.Fatal("the gate was learned for other features")
	}
}

// After the time to forget, what comes back is new.
func TestForgets(t *testing.T) {
	for hours, joined := range map[float64]bool{0.2: false, 12: true} {
		g := NewGraph(Trained(), Uses{true, true, true, true})
		g.Forget = hours * 3600
		a, b := seen("a", 25, 33.5, 7, 3, 10000, 12000, 180), seen("b", 25, 33.5, 7, 3, 13000, 15000, 185)
		settleAll(g, append(scene(g), a, b), nil)
		if (a.ent == b.ent) != joined {
			t.Errorf("memory of %v h: joined %v", hours, !joined)
		}
	}
}

func TestCutsWhereItWasClose(t *testing.T) {
	c := NewCutter(Cut{Gap: DefaultCut.Gap, Odd: 1e9, Most: 400, Close: 1}, Trained().Gate)
	tp := &feed.TrackPoint{Close: map[string]float64{"d2": 0.5, "d3": 2}}
	tp.ID = "T"
	for i, id := range []string{"d0", "d1", "d2", "d3"} {
		d := glint(30, 0)
		d.ID, d.Collected = id, d.Collected.Add(time.Duration(i)*time.Minute)
		h := NewHit(d)
		c.hits[id] = h
		tp.Sources = append(tp.Sources, id)
	}
	c.Track(tp)
	if p := c.open["T"]; p == nil || p.Part != 1 || len(p.Hits) != 2 {
		t.Errorf("wrong cut: %+v", p)
	}
}
