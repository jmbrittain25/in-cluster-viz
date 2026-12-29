package server

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// batchWait is how long the first tile of a view waits for the others.
const batchWait = 6 * time.Millisecond

// batcher answers the tiles of one view with one query. A browser asks for its
// tiles one by one but at the same moment, and much of a small query's cost is
// in starting it.
type batcher struct {
	st     *store.Store
	base   context.Context
	gather gate
	mu     sync.Mutex
	open   map[string]*batch
}

type batch struct {
	want []want
}

type want struct {
	x, y int
	ctx  context.Context
	out  chan result
}

type result struct {
	pix *store.Pixels
	err error
}

// pixels returns the measurements of one tile with pad pixels around it. The
// first pixel of the result lies pad pixels up and left of the tile.
func (b *batcher) pixels(ctx context.Context, set *store.Dataset, z, x, y, pad int, w store.Window, f store.Filter, m store.Mode) (*store.Pixels, error) {
	key := fmt.Sprintf("%s|%d|%d|%d|%d|%v|%s", set.Key(), z, pad, w.From.UnixMilli(), w.To.UnixMilli(), f, m)
	me := want{x, y, ctx, make(chan result, 1)}
	b.mu.Lock()
	if g := b.open[key]; g != nil {
		g.want = append(g.want, me)
	} else {
		g = &batch{want: []want{me}}
		b.open[key] = g
		time.AfterFunc(batchWait, func() {
			b.mu.Lock()
			delete(b.open, key)
			b.mu.Unlock()
			for _, part := range clusters(g.want) {
				go b.run(part, func(ctx context.Context, v store.View) (*store.Pixels, error) {
					v.Level = uint(z + 9)
					return b.st.Pixels(ctx, set.Name, v, w, f, m)
				}, pad)
			}
		})
	}
	b.mu.Unlock()
	select {
	case r := <-me.out:
		return r.pix, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// clusters splits tiles where columns are missing between them, so that a view
// over the date line does not read the whole world between its two edges.
func clusters(ws []want) (out [][]want) {
	slices.SortFunc(ws, func(a, b want) int { return a.x - b.x })
	from := 0
	for i := 1; i <= len(ws); i++ {
		if i == len(ws) || ws[i].x > ws[i-1].x+1 || ws[i].x >= ws[from].x+8 {
			out = append(out, ws[from:i])
			from = i
		}
	}
	return out
}

func (b *batcher) run(ws []want, query func(context.Context, store.View) (*store.Pixels, error), pad int) {
	// Stop only when nobody is waiting any more.
	ctx, cancel := context.WithCancel(b.base)
	defer cancel()
	go func() {
		for _, w := range ws {
			select {
			case <-w.ctx.Done():
			case <-ctx.Done():
				return
			}
		}
		cancel()
	}()
	x0, x1, y0, y1 := ws[0].x, ws[0].x, ws[0].y, ws[0].y
	for _, w := range ws {
		x0, x1, y0, y1 = min(x0, w.x), max(x1, w.x), min(y0, w.y), max(y1, w.y)
	}
	v := store.View{X0: int64(x0*tileSize - pad), Y0: int64(y0*tileSize - pad), W: (x1-x0+1)*tileSize + 2*pad, H: (y1-y0+1)*tileSize + 2*pad}
	p, err := (*store.Pixels)(nil), b.gather.enter(ctx)
	if err == nil {
		defer b.gather.leave()
		p, err = query(ctx, v)
	}
	if err != nil {
		for _, w := range ws {
			w.out <- result{nil, err}
		}
		return
	}
	// Deal the pixels out. Those near an edge belong to more than one tile.
	cols, rows, side := x1-x0+1, y1-y0+1, tileSize+2*pad
	parts := make([]*store.Pixels, cols*rows)
	for _, w := range ws {
		parts[(w.y-y0)*cols+w.x-x0] = &store.Pixels{Width: side}
	}
	for i, at := range p.P {
		px, py := int(at)%p.Width, int(at)/p.Width
		// A view round the whole world shows its first columns again at the end.
		for ; px < v.W; px += p.Width {
			for ty := max(0, (py-2*pad)/tileSize); ty < rows && ty*tileSize <= py; ty++ {
				for tx := max(0, (px-2*pad)/tileSize); tx < cols && tx*tileSize <= px; tx++ {
					lx, ly := px-tx*tileSize, py-ty*tileSize
					if t := parts[ty*cols+tx]; t != nil && lx < side && ly < side {
						t.P = append(t.P, uint32(ly*side+lx))
						t.V = append(t.V, p.V[i])
					}
				}
			}
			if p.Width == v.W {
				break
			}
		}
	}
	for _, w := range ws {
		w.out <- result{parts[(w.y-y0)*cols+w.x-x0], nil}
	}
}
