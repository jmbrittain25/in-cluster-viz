package server

import (
	"container/list"
	"sync"
	"time"
)

// cache is a byte-limited LRU with an optional expiry per entry.
type cache struct {
	mu    sync.Mutex
	limit int
	size  int
	order *list.List
	items map[string]*list.Element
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
