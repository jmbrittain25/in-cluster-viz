package world

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// The scenario must start and run for any seed, not only the usual one. SEEDS and
// SEED_HOURS make it try more: SEEDS=12 SEED_HOURS=72.
func TestSeeds(t *testing.T) {
	number := func(name string, d int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return d
	}
	for seed := 2; seed < 2+number("SEEDS", 2); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w, err := New(Config{Seed: uint64(seed), Start: time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC), Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			for range max(300, 3600*number("SEED_HOURS", 0)) {
				w.Step()
			}
		})
	}
}

// What a self report says must not tell the entity's number.
func TestIdentities(t *testing.T) {
	seen := map[string]bool{}
	up, n, last := 0, 0, map[string]string{}
	for _, e := range world(t).Entities() {
		if seen[e.Address] {
			t.Errorf("%s: address %s is taken", e.ID, e.Address)
		}
		seen[e.Address] = true
		if l := last[e.Class.ID]; l != "" && len(l) == len(e.Address) {
			n++
			if e.Address > l {
				up++
			}
		}
		last[e.Class.ID] = e.Address
	}
	if share := float64(up) / float64(n); share < 0.4 || share > 0.6 {
		t.Errorf("addresses rise with the entity number in %.2f of %d pairs", share, n)
	}
}

// Whoever begins the run outside the region says so from the first second.
func TestAwayFromTheStart(t *testing.T) {
	w := world(t)
	for i, s := range w.States() {
		if (s.Lon == -30) != s.Away() {
			t.Errorf("%s at %.1f, %.1f is %s", w.Entities()[i].ID, s.Lon, s.Lat, s.Phase)
		}
	}
}
