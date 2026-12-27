package lab

import (
	"os"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
)

// TestGate learns the gate on one recording and tries it on another.
func TestGate(t *testing.T) {
	a, b := os.Getenv("LAB_TRAIN"), os.Getenv("LAB_RECORDING")
	if a == "" || b == "" {
		t.Skip("LAB_TRAIN and LAB_RECORDING are not set")
	}
	x, err := Load(a)
	if err != nil {
		t.Fatal(err)
	}
	x.Cut(8 * time.Hour)
	l := fusion.Untrained()
	l.Gate = x.LearnGate()
	for i, n := range l.Gate.Names {
		t.Logf("%-30s %.2f", n, l.Gate.Weights[i])
	}
	y, err := Load(b)
	if err != nil {
		t.Fatal(err)
	}
	s := y.ScoreGate(l)
	t.Logf("%d false, %d true, AUC %.4f, by flag %v", s.False, s.True, s.AUC, s.ByFlag)
	for _, c := range s.Curve {
		t.Logf("%.2f caught %.3f hit wrongly %.4f", c[0], c[1], c[2])
	}
}
