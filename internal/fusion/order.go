package fusion

import (
	"cmp"
	"slices"
	"strings"
)

func sortPieces(p []*Piece) {
	slices.SortFunc(p, func(a, b *Piece) int {
		return cmp.Or(cmp.Compare(a.Hits[0].Obs.T, b.Hits[0].Obs.T), strings.Compare(a.ID, b.ID))
	})
}

func sortedKeys[V any](m map[string]V) []string {
	o := make([]string, 0, len(m))
	for k := range m {
		o = append(o, k)
	}
	slices.Sort(o)
	return o
}
