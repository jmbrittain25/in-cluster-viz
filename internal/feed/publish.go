package feed

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Publisher writes files so that a Watcher can find them in little time and
// miss none. It keeps one promise: when a file appears in some minute's folder,
// all files of earlier minutes, of every feed, are there already.
type Publisher struct {
	store  *objstore.Store
	prefix string
	g      *errgroup.Group
	ctx    context.Context
	minute time.Time
	mu     sync.Mutex
	counts map[string]int
	bytes  int64
}

func NewPublisher(s *objstore.Store, prefix string) *Publisher {
	return &Publisher{store: s, prefix: prefix, counts: map[string]int{}}
}

const uploads = 32 // at the same time

// Put sends one file. Call it in order of Available, from one goroutine; data
// runs on another. An error may be that of an earlier file.
func (p *Publisher) Put(ctx context.Context, h Header, ext string, data func() ([]byte, error)) error {
	if m := h.Available.UTC().Truncate(time.Minute); !m.Equal(p.minute) {
		if err := p.Flush(); err != nil {
			return err
		}
		p.minute = m
	}
	if p.g == nil {
		p.g, p.ctx = errgroup.WithContext(ctx)
		p.g.SetLimit(uploads)
	}
	gctx, key := p.ctx, p.prefix+"/"+Key(h.Feed, h.Available, h.ID, ext)
	p.g.Go(func() error {
		b, err := data()
		if err != nil {
			return err
		}
		for wait := 200 * time.Millisecond; ; wait *= 2 { // S3 may be away for a moment
			if err = p.store.Put(gctx, key, b); err == nil || wait > 30*time.Second || gctx.Err() != nil {
				break
			}
			select {
			case <-time.After(wait):
			case <-gctx.Done():
			}
		}
		if err == nil {
			p.mu.Lock()
			p.counts[h.Feed]++
			p.bytes += int64(len(b))
			p.mu.Unlock()
		}
		return err
	})
	return nil
}

// Flush waits until everything is stored.
func (p *Publisher) Flush() error {
	if p.g == nil {
		return nil
	}
	err := p.g.Wait()
	p.g = nil
	return err
}

// Counts gives the files written by feed, and all their bytes.
func (p *Publisher) Counts() (map[string]int, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := map[string]int{}
	for k, v := range p.counts {
		o[k] = v
	}
	return o, p.bytes
}
