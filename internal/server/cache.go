package server

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// cache is a byte-limited LRU with an optional expiry per entry.
type cache struct {
	mu    sync.Mutex
	limit int
	size  int
	order *list.List
	items map[string]*list.Element
	busy  singleflight.Group
}

type entry struct {
	key     string
	val     any
	size    int
	expires time.Time
}

func newCache(limit int) *cache {
	return &cache{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

func (c *cache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	v := e.Value.(*entry)
	if !v.expires.IsZero() && time.Now().After(v.expires) {
		c.remove(e)
		return nil, false
	}
	c.order.MoveToFront(e)
	return v.val, true
}

func (c *cache) put(key string, val any, size int, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.remove(e)
	}
	v := &entry{key: key, val: val, size: size + len(key) + 100}
	if ttl > 0 {
		v.expires = time.Now().Add(ttl)
	}
	c.items[key] = c.order.PushFront(v)
	c.size += v.size
	for c.size > c.limit && c.order.Len() > 1 {
		c.remove(c.order.Back())
	}
}

func (c *cache) remove(e *list.Element) {
	v := c.order.Remove(e).(*entry)
	delete(c.items, v.key)
	c.size -= v.size
}

// fetch returns a cached value, or makes it. Callers who want the same missing
// value at the same time wait for one of them to make it. If that one gives up,
// another takes over.
func fetch[T any](ctx context.Context, c *cache, key string, make func() (val T, size int, ttl time.Duration, err error)) (T, error) {
	for {
		if v, ok := c.get(key); ok {
			return v.(T), nil
		}
		v, err, _ := c.busy.Do(key, func() (any, error) {
			if v, ok := c.get(key); ok {
				return v, nil
			}
			v, size, ttl, err := make()
			if err == nil {
				c.put(key, v, size, ttl)
			}
			return v, err
		})
		if err == nil {
			return v.(T), nil
		}
		if ctx.Err() != nil || !errors.Is(err, context.Canceled) {
			var none T
			return none, err
		}
	}
}

// each runs f for every number below n, some at a time, and stops at an error.
func each(ctx context.Context, n, wide int, f func(ctx context.Context, i int) error) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(wide)
	for i := range n {
		g.Go(func() error { return f(ctx, i) })
	}
	return g.Wait()
}
