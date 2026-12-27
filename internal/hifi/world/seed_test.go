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
