package server

import (
	"context"
	"math/rand/v2"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// Tiles cut from one shared query must equal tiles queried one at a time.
func TestBatchEqualsSingleTiles(t *testing.T) {
	const z, pad = 2, 3
	world := tileSize << z
	r := rand.New(rand.NewPCG(1, 1))
	dots := map[[2]int]uint8{}
	for i := 0; i < 40000; i++ {
		dots[[2]int{r.IntN(world), r.IntN(world)}] = uint8(i)
	}
	query := func(_ context.Context, v store.View) (*store.Pixels, error) {
		p := &store.Pixels{Width: min(v.W, world)}
		for d, c := range dots {
			x, y := ((d[0]-int(v.X0))%world+world)%world, d[1]-int(v.Y0)
			if x < p.Width && y >= 0 && y < v.H {
				p.P, p.V = append(p.P, uint32(y*p.Width+x)), append(p.V, c)
			}
		}
		return p, nil
	}
	b := &batcher{base: t.Context(), gather: make(gate, 1)}
	ask := func(at ...[2]int) (out []map[uint32]uint8) {
		var ws []want
		for _, a := range at {
			ws = append(ws, want{a[0], a[1], t.Context(), make(chan result, 1)})
		}
		chans := map[[2]int]chan result{}
		for _, w := range ws {
			chans[[2]int{w.x, w.y}] = w.out
		}
		for _, part := range clusters(ws) {
			b.run(part, query, pad)
		}
		for _, a := range at {
			got := <-chans[a]
			m := map[uint32]uint8{}
			for i, p := range got.pix.P {
				if _, twice := m[p]; twice {
					t.Fatal("a pixel came twice")
				}
				m[p] = got.pix.V[i]
			}
			out = append(out, m)
		}
		return
	}
	for name, tiles := range map[string][][2]int{
		"block": {{1, 1}, {2, 1}, {1, 2}, {2, 2}}, "whole world": {{0, 1}, {1, 1}, {2, 1}, {3, 1}},
		"over the date line": {{3, 0}, {0, 0}, {3, 1}}, "corner missing": {{0, 0}, {1, 1}},
	} {
		for i, got := range ask(tiles...) {
			single := ask(tiles[i])[0]
			if len(single) == 0 || len(single) != len(got) {
				t.Fatalf("%s %v: %d pixels, alone %d", name, tiles[i], len(got), len(single))
			}
			for p, v := range single {
				if got[p] != v {
					t.Fatalf("%s %v: pixel %d differs", name, tiles[i], p)
				}
			}
		}
	}
}
