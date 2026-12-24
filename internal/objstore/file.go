package objstore

import (
	"bytes"
	"context"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

// File builds one Parquet object in memory, compressing rows as they come.
// Nothing is stored until Save.
type File[T any] struct {
	buf  bytes.Buffer
	w    *parquet.GenericWriter[T]
	rows int64
}

func NewFile[T any]() *File[T] {
	f := &File[T]{}
	f.w = parquet.NewGenericWriter[T](&f.buf, parquet.MaxRowsPerRowGroup(200_000),
		parquet.Compression(&zstd.Codec{Level: zstd.SpeedFastest}))
	return f
}

func (f *File[T]) Write(rows []T) error {
	f.rows += int64(len(rows))
	_, err := f.w.Write(rows)
	return err
}

func (f *File[T]) Rows() int64 { return f.rows }

// Save finishes the file and stores it, unless it is empty.
func (f *File[T]) Save(ctx context.Context, s *Store, key string) error {
	if f.rows == 0 {
		return nil
	}
	if err := f.w.Close(); err != nil {
		return err
	}
	return s.Put(ctx, key, f.buf.Bytes())
}
