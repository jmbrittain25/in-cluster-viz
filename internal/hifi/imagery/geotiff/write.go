// Package geotiff writes and reads the 16-bit greyscale GeoTIFFs of the imagery
// feed: tiled, compressed, placed on the ground by an affine transform. It only
// reads files that it wrote itself, apart from small freedoms such as byte order.
package geotiff

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sync"

	"github.com/klauspost/compress/zlib"
)

// Image is a grey image with its place on the ground.
type Image struct {
	Width, Height int
	Pix           []uint16 // by rows
	Bits          int      // that are used of the 16
	// Affine gives lon = A[0] + A[1]·x + A[2]·y and lat = A[3] + A[4]·x + A[5]·y,
	// where x, y count from the outer corner of the first pixel, as GDAL has it.
	Affine      [6]float64
	Description []byte // tag 270
}

const tile = 256

type tag struct {
	id, kind uint16
	count    uint32
	data     []byte
}

// Kinds of TIFF values.
const (
	ascii  = 2
	short  = 3
	long   = 4
	double = 12
)

func shorts(id uint16, v ...uint16) tag {
	b := make([]byte, 0, 2*len(v))
	for _, x := range v {
		b = binary.LittleEndian.AppendUint16(b, x)
	}
	return tag{id, short, uint32(len(v)), b}
}

func longs(id uint16, v ...uint32) tag {
	b := make([]byte, 0, 4*len(v))
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return tag{id, long, uint32(len(v)), b}
}

func doubles(id uint16, v ...float64) tag {
	b := make([]byte, 0, 8*len(v))
	for _, x := range v {
		b = binary.LittleEndian.AppendUint64(b, math.Float64bits(x))
	}
	return tag{id, double, uint32(len(v)), b}
}

// Encode makes the file: tiles of 256 pixels, packed with deflate.
func Encode(m *Image) ([]byte, error) {
	if len(m.Pix) != m.Width*m.Height || m.Width < 1 || m.Height < 1 {
		return nil, fmt.Errorf("geotiff: %d pixels for %d by %d", len(m.Pix), m.Width, m.Height)
	}
	nx, ny := (m.Width+tile-1)/tile, (m.Height+tile-1)/tile
	parts := make([][]byte, nx*ny)
	raw := make([]byte, tile*tile*2)
	z, err := zlib.NewWriterLevel(nil, zlib.HuffmanOnly)
	if err != nil {
		return nil, err
	}
	// Differences between neighbours pack better, unless it is speckle: then most
	// values fit in one byte while half of the differences are negative.
	predictor := uint16(2)
	if m.Bits > 12 {
		predictor = 1
	}
	total := 0
	for i := range parts {
		x0, y0 := i%nx*tile, i/nx*tile
		for y := range tile {
			// Tiles that reach over the edge repeat the last pixels.
			row := m.Pix[min(y0+y, m.Height-1)*m.Width:][:m.Width]
			var last uint16
			for x := range tile {
				v := row[min(x0+x, m.Width-1)]
				d := v - last
				if predictor == 2 {
					last = v
				}
				o := (y*tile + x) * 2
				raw[o], raw[o+1] = byte(d), byte(d>>8)
			}
		}
		var b bytes.Buffer
		b.Grow(tile * tile)
		z.Reset(&b)
		if _, err := z.Write(raw); err != nil {
			return nil, err
		}
		if err := z.Close(); err != nil {
			return nil, err
		}
		parts[i] = b.Bytes()
		total += b.Len()
	}

	a := m.Affine
	tags := []tag{
		longs(256, uint32(m.Width)), longs(257, uint32(m.Height)), shorts(258, 16), shorts(259, 8), shorts(262, 1),
		{270, ascii, uint32(len(m.Description) + 1), append(append([]byte{}, m.Description...), 0)},
		shorts(277, 1), shorts(281, uint16(1<<m.Bits-1)), shorts(284, 1), shorts(317, predictor),
		longs(322, tile), longs(323, tile),
		longs(324, make([]uint32, len(parts))...), longs(325, make([]uint32, len(parts))...),
		shorts(339, 1),
	}
	const offsets, counts = 12, 13 // where those tags are in the list
	if a[2] == 0 && a[4] == 0 {
		tags = append(tags, doubles(33550, a[1], -a[5], 0), doubles(33922, 0, 0, 0, a[0], a[3], 0))
	} else {
		tags = append(tags, doubles(34264, a[1], a[2], 0, a[0], a[4], a[5], 0, a[3], 0, 0, 0, 0, 0, 0, 0, 1))
	}
	// Geographic coordinates, a pixel is an area, WGS84, degrees.
	tags = append(tags, shorts(34735, 1, 1, 0, 4, 1024, 0, 1, 2, 1025, 0, 1, 1, 2048, 0, 1, 4326, 2054, 0, 1, 9102))

	// Header, directory, values too long for it, tiles.
	at := 8 + 2 + 12*len(tags) + 4
	extra := at
	for _, t := range tags {
		if len(t.data) > 4 {
			extra += (len(t.data) + 1) &^ 1
		}
	}
	pos := extra
	for i, p := range parts {
		binary.LittleEndian.PutUint32(tags[offsets].data[4*i:], uint32(pos))
		binary.LittleEndian.PutUint32(tags[counts].data[4*i:], uint32(len(p)))
		pos += (len(p) + 1) &^ 1
	}
	out := make([]byte, 0, pos)
	out = append(out, 'I', 'I', 42, 0, 8, 0, 0, 0)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(tags)))
	for _, t := range tags {
		out = binary.LittleEndian.AppendUint16(out, t.id)
		out = binary.LittleEndian.AppendUint16(out, t.kind)
		out = binary.LittleEndian.AppendUint32(out, t.count)
		if len(t.data) <= 4 {
			out = append(append(out, t.data...), make([]byte, 4-len(t.data))...)
			continue
		}
		out = binary.LittleEndian.AppendUint32(out, uint32(at))
		at += (len(t.data) + 1) &^ 1
	}
	out = append(out, 0, 0, 0, 0)
	even := func(b []byte) {
		out = append(out, b...)
		if len(b)%2 == 1 {
			out = append(out, 0)
		}
	}
	for _, t := range tags {
		if len(t.data) > 4 {
			even(t.data)
		}
	}
	for _, p := range parts {
		even(p)
	}
	return out, nil
}

// each runs f for 0..n-1 on a few goroutines and returns the first error.
func each(n int, f func(i int) error) error {
	var wg sync.WaitGroup
	next := make(chan int)
	errs := make(chan error, n)
	for range min(n, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for i := range next {
				if err := f(i); err != nil {
					errs <- err
				}
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}
