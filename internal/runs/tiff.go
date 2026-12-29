package runs

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// ranger reads part of an object, as objstore.Store does.
type ranger interface {
	GetRange(ctx context.Context, key string, from, n int64) ([]byte, int64, error)
}

// ReadImage reads the description of a raw image without its pixels. An image is
// many megabytes, and its directory and description may lie before or after them.
func ReadImage(ctx context.Context, s ranger, key string) (*feed.Image, error) {
	const first = 16 << 10
	head, size, err := s.GetRange(ctx, key, 0, first)
	if err != nil {
		return nil, err
	}
	bad := errors.New("not a TIFF with a description")
	// part gives n bytes from an offset, from what was read if they are there.
	part := func(at, n int64) ([]byte, error) {
		if at < 0 || n <= 0 || at >= size {
			return nil, bad
		}
		n = min(n, size-at)
		if at+n <= int64(len(head)) {
			return head[at : at+n], nil
		}
		b, _, err := s.GetRange(ctx, key, at, n)
		return b, err
	}
	if len(head) < 8 {
		return nil, bad
	}
	var o binary.ByteOrder = binary.LittleEndian
	if string(head[:2]) == "MM" {
		o = binary.BigEndian
	}
	if o.Uint16(head[2:]) != 42 {
		return nil, bad
	}
	dir := int64(o.Uint32(head[4:]))
	d, err := part(dir, 4<<10) // over 300 entries
	if err != nil {
		return nil, err
	}
	if len(d) < 2 {
		return nil, bad
	}
	for i := range int(o.Uint16(d)) {
		e := 2 + 12*i
		if e+12 > len(d) {
			break
		}
		if o.Uint16(d[e:]) != 270 {
			continue
		}
		n, at := int64(o.Uint32(d[e+4:])), int64(o.Uint32(d[e+8:]))
		if n <= 4 || n > 1<<20 {
			return nil, bad
		}
		text, err := part(at, n)
		if err != nil {
			return nil, err
		}
		m := &feed.Image{}
		return m, json.Unmarshal(text[:len(text)-1], m) // without the closing zero
	}
	return nil, bad
}
