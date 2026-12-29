package objstore

import (
	"bytes"
	"context"
	"fmt"
	"sync"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

// Parquet writes rows to numbered files under a prefix, encoding and uploading
// in the background.
type Parquet[T any] struct {
	store  *Store
	ctx    context.Context
	prefix string
	max    int
	buf    []T
	n      int
	sem    chan struct{}
	wg     sync.WaitGroup
	mu     sync.Mutex
	err    error
	rows   int64
}

// NewParquet starts a writer that begins a new file every max rows.
func NewParquet[T any](ctx context.Context, s *Store, prefix string, max, workers int) *Parquet[T] {
	return &Parquet[T]{store: s, ctx: ctx, prefix: prefix, max: max, sem: make(chan struct{}, workers)}
}

func (p *Parquet[T]) Write(rows ...T) error {
	for len(rows) > 0 {
		if p.buf == nil {
			p.buf = make([]T, 0, min(p.max, max(len(rows), 1024)))
		}
		n := min(len(rows), p.max-len(p.buf))
		p.buf = append(p.buf, rows[:n]...)
		rows = rows[n:]
		if len(p.buf) >= p.max {
			p.Flush()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Flush sends the rows held so far as one file.
func (p *Parquet[T]) Flush() {
	if len(p.buf) == 0 {
		return
	}
	rows := p.buf
	p.buf = nil
	p.n++
	p.rows += int64(len(rows))
	key := fmt.Sprintf("%s/part-%06d.parquet", p.prefix, p.n)
	p.sem <- struct{}{}
	p.wg.Add(1)
	go func() {
		defer func() { <-p.sem; p.wg.Done() }()
		var b bytes.Buffer
		w := parquet.NewGenericWriter[T](&b, parquet.Compression(&zstd.Codec{Level: zstd.SpeedFastest}))
		_, err := w.Write(rows)
		if err == nil {
			err = w.Close()
		}
		if err == nil {
			err = p.store.Put(p.ctx, key, b.Bytes())
		}
		if err != nil {
			p.mu.Lock()
			if p.err == nil {
				p.err = fmt.Errorf("%s: %w", key, err)
			}
			p.mu.Unlock()
		}
	}()
}

// Close uploads what is left and waits for every file.
func (p *Parquet[T]) Close() error {
	p.Flush()
	p.wg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Rows is how many rows have been sent for writing.
func (p *Parquet[T]) Rows() int64 { return p.rows }
