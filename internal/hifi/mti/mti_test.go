package mti

import (
	"context"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

var start = time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)

func newSystem(t testing.TB, scale float64, change func(*Config)) (*System, *world.World) {
	t.Helper()
	wc := world.Defaults()
	wc.Seed, wc.Start, wc.Scale = 1, start, scale
	w, err := world.New(wc)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	if change != nil {
		change(&cfg)
	}
	s, err := New(hifi.Env{Seed: 1, Start: start, End: start.Add(72 * time.Hour), World: w}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

func TestRates(t *testing.T) {
	s, w := newSystem(t, 1, nil)
	n, by, dw, ents := 0, map[string]int{}, map[int]int{}, map[string]bool{}
	size := 0
	s.OnDwell = func(d *Dwell) { dw[d.Mode]++ }
	seen, idle := 0, 0
	var cost, wc time.Duration
	const T = 7200
	for range T {
		a := time.Now()
		k := 0
		s.Step(context.Background(), func(it hifi.Item) {
			n++
			m := "body"
			if it.Note != "" {
				m = it.Note
			} else if len(it.Entities) > 1 {
				m = "merged"
			}
			by[m]++
			for _, e := range it.Entities {
				ents[e] = true
			}
			if n%50 == 0 {
				b, err := it.Data()
				if err != nil {
					t.Fatal(err)
				}
				size += len(b)
				if n == 50 {
					t.Log(string(b))
				}
			}
		})
		cost += time.Since(a)
		for i := range s.free {
			if s.free[i] != w.Now().Sub(start).Seconds()+1 {
				k++
			}
		}
		if k == 0 {
			idle++
		}
		seen += k
		a = time.Now()
		w.Step()
		wc += time.Since(a)
	}
	t.Logf("%.2f/s, busy sats %.2f, idle %.3f, cost %v/s, world %v, bytes %d, dwells/s %.2f %v, kinds %v entities %d cells %d looks %v limits %v", float64(n)/T, float64(seen)/T, float64(idle)/T, cost/T, wc/T, size/(n/50), float64(dw[0]+dw[1]+dw[2])/T, dw, by, len(ents), len(s.cells), s.looks, s.limits)
}
