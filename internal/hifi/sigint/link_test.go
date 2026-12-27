package sigint

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

func near1(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s: %.2f, want %.2f", what, got, want)
	}
}

func TestLinkBudget(t *testing.T) {
	// 32.45 + 20 log km + 20 log MHz.
	near1(t, "path loss", pathLoss(1000e3, 9410), 32.45+60+79.47, 0.05)
	near1(t, "noise", noise(9410, 1), -174+60+3.5, 0.01)
	e := marineX(rand.New(rand.NewPCG(1, 2)), "")
	main, side := e.ERP(0)
	near1(t, "ERP in the beam", main, e.Power+30, 0.01)
	near1(t, "ERP beside it", side, e.Power-6, 0.01)
	main, _ = e.ERP(11) // half the 22 degree fan
	near1(t, "at the edge of the beam", main, e.Power+27, 0.01)
	csc := Pattern{Gain: 35, Az: 1.6, El: 5, Cosec: true, Sidelobes: 42}
	near1(t, "cosecant squared", csc.Main(30)-csc.Main(15), 20*math.Log10(math.Sin(15*math.Pi/180)/math.Sin(30*math.Pi/180)), 0.01)
}

// A turning beam passes as often as it should, and a scan is never counted
// for a satellite outside a sector.
func TestPasses(t *testing.T) {
	u := &unit{Emitter: Emitter{Scan: "circular", Period: 2.5, Phase: 0.3}}
	n := 0
	for i := range 1000 {
		n += passes(u, &world.State{}, 77, float64(i)*10, 10)
	}
	if n != 4000 {
		t.Errorf("%d passes, want 4000", n)
	}
	u = &unit{Emitter: Emitter{Scan: "sector", Sector: 60, Period: 4}}
	n = 0
	for i := range 1000 {
		n += passes(u, &world.State{Heading: math.Pi}, 200, float64(i)*10, 10)
		if passes(u, &world.State{Heading: math.Pi}, 270, float64(i)*10, 10) > 0 {
			t.Fatal("seen outside the sector")
		}
	}
	if n < 4990 || n > 5010 {
		t.Errorf("%d passes, want 5000", n)
	}
}

func TestAbove(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	n, sum := 0.0, 0.0
	for range 200000 {
		if x := 7 + 5*r.NormFloat64(); x > threshold {
			n, sum = n+1, sum+x
		}
	}
	share, lift := above(7, 5)
	near1(t, "share", share, n/200000, 0.005)
	near1(t, "mean of those above", 7+lift, sum/n, 0.05)
}
