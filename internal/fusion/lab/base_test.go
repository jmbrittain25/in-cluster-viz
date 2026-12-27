package lab

import (
	"os"
	"testing"
	"time"
)

// TestBaseline prints how a recording and the tracker alone look. It runs only
// with LAB_RECORDING set.
func TestBaseline(t *testing.T) {
	path := os.Getenv("LAB_RECORDING")
	if path == "" {
		t.Skip("LAB_RECORDING is not set")
	}
	a := time.Now()
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded %d in %v", len(r.Items), time.Since(a))
	n, notes, lens := map[string]int{}, map[string]int{}, map[string]int{}
	multi := 0
	for i := range r.Items {
		it := &r.Items[i]
		k := it.Header().Feed
		if d := it.Detection; d != nil {
			k += " " + d.Mode
			lens[d.Mode] += len(d.HRR.Profile)
			if len(it.Entities) > 1 {
				multi++
			}
		}
		if s := it.Signal; s != nil {
			k += " " + s.Level
		}
		if s := it.Report; s != nil {
			k += " " + s.System
		}
		n[k]++
		notes[it.Header().Feed+" "+it.Note]++
	}
	t.Log(n, notes, lens, "multi", multi)
	a = time.Now()
	p := r.Kinematic(nil)
	t.Logf("tracked in %v, %d points", time.Since(a), len(p))
	t.Log("kinematic   ", ScoreIdentity(r.Pairs(Sources(p))))
	tr := r.featured()
	t.Log("own features", ScoreIdentity(r.Pairs(Sources(tr))))
}
