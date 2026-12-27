package world

import (
	"sync"
	"testing"
	"time"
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

func TestCensus(t *testing.T) {
	t0 := time.Now()
	w := world(t)
	t.Log("made in", time.Since(t0), "entities", len(w.entities))
	for k := range 5 {
		n := map[string]map[string]int{}
		for i, s := range w.States() {
			c := w.entities[i].Class.ID
			if n[c] == nil {
				n[c] = map[string]int{}
			}
			n[c][s.Phase]++
		}
		t.Log(w.Now(), n)
		t0 = time.Now()
		if k == 4 {
			break
		}
		for range 3600 * 3 {
			w.Step()
		}
		t.Log("3 h in", time.Since(t0))
	}
}
