package store

import (
	"regexp"
	"slices"
	"testing"
)

// A table of totals that Clear forgets would count a recording twice once it is
// loaded again.
func TestClearKnowsEveryTotal(t *testing.T) {
	table := regexp.MustCompile(`CREATE TABLE IF NOT EXISTS (cells_\w+)`)
	n := 0
	for _, q := range schema(3) {
		for _, m := range table.FindAllStringSubmatch(q, -1) {
			n++
			if !slices.Contains(dataTables, m[1]) {
				t.Errorf("dataTables lacks %s", m[1])
			}
		}
	}
	if n < 6 {
		t.Errorf("found only %d tables of totals", n)
	}
}
