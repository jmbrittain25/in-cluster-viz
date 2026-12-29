package lab

import (
	"math"
	"math/rand/v2"
	"os"
	"sort"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// TestLooksAlike asks whether a profile tells one member of a class from
// another, when both are seen from the same side: the true course is used.
func TestLooksAlike(t *testing.T) {
	path := os.Getenv("LAB_RECORDING")
	if path == "" {
		t.Skip("LAB_RECORDING is not set")
	}
	r, err := Load(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	type look struct {
		who string
		at  float64
		l   fusion.Look
	}
	by := map[string][]look{}
	for i := range r.Items {
		it := &r.Items[i]
		d := it.Detection
		if d == nil || len(it.Entities) != 1 || d.SNR < 15 {
			continue
		}
		b := r.Beings[it.Entities[0]]
		s := &b.States[min(len(b.States)-1, int(d.Collected.Sub(r.Start).Minutes()))]
		l := fusion.Prepare(d, math.Atan2(float64(s.VE), float64(s.VN)), 0)
		if len(l.Sigma) > 2 {
			by[b.Class] = append(by[b.Class], look{b.ID, d.Collected.Sub(r.Start).Seconds(), l})
		}
	}
	rnd := rand.New(rand.NewPCG(1, 1))
	var ks []string
	for k := range by {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		ls := by[k]
		var same, diff []float64
		used := map[[2]int]bool{}
		for range 1000000 {
			i, j := rnd.IntN(len(ls)), rnd.IntN(len(ls))
			a, b := &ls[i], &ls[j]
			if i >= j || used[[2]int{i, j}] || math.Abs(a.l.Az-b.l.Az) > 4 || math.Abs(a.l.El-b.l.El) > 8 || a.who == b.who && math.Abs(a.at-b.at) < 900 {
				continue
			}
			used[[2]int{i, j}] = true
			c := fusion.Alike(&a.l, &b.l)
			if a.who == b.who {
				same = append(same, c)
			} else if len(diff) < 20000 {
				diff = append(diff, c)
			}
		}
		if len(same) < 100 {
			continue
		}
		sort.Float64s(same)
		sort.Float64s(diff)
		// The chance that a pair of one looks more alike than a pair of two.
		auc := 0.0
		for _, x := range same {
			auc += float64(sort.SearchFloat64s(diff, x)) / float64(len(diff))
		}
		t.Logf("%-20s same %6d median %.3f   others %6d median %.3f   AUC %.3f", k, len(same), same[len(same)/2], len(diff), diff[len(diff)/2], auc/float64(len(same)))
	}
	_ = geo.Deg
}
