package fusion

import (
	"math"
	"math/rand/v2"
	"testing"
)

func randomEvidence(r *rand.Rand, scale float64) Evidence {
	e := NewEvidence()
	for i := range e {
		e[i] = scale * r.NormFloat64()
	}
	return e
}

func TestLogSum(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		e, p := randomEvidence(r, 8), Prior()
		want := 0.0
		for i := range e {
			want += math.Exp(e[i] + p[i])
		}
		if got := logSum(e, p); math.Abs(got-math.Log(want)) > 1e-3 {
			t.Fatalf("got %v, want %v", got, math.Log(want))
		}
	}
}

// Taking evidence back leaves no trace, whatever came in between.
func TestEvidenceCanBeTakenBack(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	a, b, c := randomEvidence(r, 5), randomEvidence(r, 5), randomEvidence(r, 5)
	e := NewEvidence()
	e.Add(a, 1)
	e.Add(b, 1)
	e.Add(c, 1)
	e.Add(b, -1)
	for i := range e {
		if math.Abs(e[i]-a[i]-c[i]) > 1e-9 {
			t.Fatal("something of b is left")
		}
	}
}

func TestSame(t *testing.T) {
	ship, ship2, truck := SizeEvidence(180, 5, 0.01), SizeEvidence(184, 5, 0.01), SizeEvidence(12, 1, 0.01)
	if s := Same(ship, ship2, Prior()); s < 0.5 {
		t.Errorf("two like lengths: %.2f", s)
	}
	if s := Same(ship, truck, Prior()); s > -2 {
		t.Errorf("two unlike lengths: %.2f", s)
	}
	if s := Same(ship, NewEvidence(), Prior()); math.Abs(s) > 1e-3 {
		t.Errorf("no evidence must say nothing, not %.4f", s)
	}
}
