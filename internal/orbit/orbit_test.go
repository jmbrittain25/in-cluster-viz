package orbit

import (
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Catalogue number 00005, the first case in the SGP4 verification set of
// Vallado et al., "Revisiting Spacetrack Report #3".
const vanguard = `VANGUARD 1
1 00005U 58002B   00179.78495062  .00000023  00000-0  28098-4 0  4753
2 00005  34.2682 348.7242 1859667 331.7664  19.3264 10.82419157413667`

func TestAgainstVerificationSet(t *testing.T) {
	oms, err := Parse([]byte(vanguard))
	if err != nil || len(oms) != 1 {
		t.Fatalf("parse: %v %d", err, len(oms))
	}
	e, err := FromOMM(oms[0], time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ min, x, y, z float64 }{
		{0, 7022.46529266, -1400.08296755, 0.03995155},
		{360, -7154.03120202, -3783.17682504, -3536.19412294},
		{4320, -9060.47373569, 4658.70952502, 813.68673153},
	} {
		p, err := e.tle.FindPosition(c.min)
		if err != nil {
			t.Fatal(err)
		}
		d := math.Sqrt(sq(p.Position.X-c.x) + sq(p.Position.Y-c.y) + sq(p.Position.Z-c.z))
		if d > 0.05 {
			t.Errorf("at %v min: off by %.3f km", c.min, d)
		}
	}
}

func sq(x float64) float64 { return x * x }

func TestGMST(t *testing.T) {
	// Vallado example 3-5: 1992-08-20 12:14 UT1 is 152.578787810 degrees.
	g := GMST(time.Date(1992, 8, 20, 12, 14, 0, 0, time.UTC)) / geo.Deg
	if math.Abs(g-152.578787810) > 1e-5 {
		t.Errorf("gmst %v", g)
	}
}

func TestKnownAt(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(h float64) time.Time { return t0.Add(time.Duration(h * float64(time.Hour))) }
	h := History{}
	for _, e := range [][2]float64{{6, 5}, {0, -1}, {12, 11}, {14, 5}} { // the last is an old one sent again
		h.Add(&Elements{Received: at(e[0]), Epoch: at(e[1])})
	}
	for _, c := range []struct{ at, epoch float64 }{{-1, -1}, {0, -1}, {7, 5}, {13, 11}, {15, 11}} {
		if e := h.KnownAt(at(c.at)); e == nil || !e.Epoch.Equal(at(c.epoch)) {
			t.Errorf("at %v h: got %v, want the set of %v h", c.at, e, c.epoch)
		}
	}
	if h.KnownAt(at(-24*4)) != nil {
		t.Error("followed the first set too far back")
	}
}

func TestCircleOverPole(t *testing.T) {
	c := Circle(20, 85, 9*geo.Deg, 72)
	if d := math.Abs(c[len(c)-1][0] - c[0][0]); math.Abs(d-360) > 1e-6 {
		t.Errorf("a circle holding the pole should wind once, got %v", d)
	}
}
